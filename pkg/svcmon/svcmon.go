// Package svcmon bindet den Edge-Proxy OPTIONAL (standardmäßig aktiv) an den
// MLC Sensor Monitor an — als „Dienst" mit Heartbeat + Fernsteuerung, ohne den
// Proxy fest an die Monitor-Software zu koppeln.
//
//   - Heartbeat (raus): periodischer HTTP-POST an den Ingest-Endpunkt des Monitors
//     (`service_up`/`service_state`/`svc_uptime_s`). Der Monitor legt daraus
//     automatisch das Gerät `svc-edgeproxy` an; bleibt der Heartbeat aus, feuert der
//     Monitor selbst ein Ereignis (NO_DATA) — der Proxy ist damit mitüberwacht.
//   - Steuerung (rein, optional): abonniert auf dem (ohnehin genutzten) Upstream-
//     MQTT-Broker das Topic `cmd/svc/<name>` und beantwortet `pause/resume/drain/
//     restart/stop`, mit Ack auf `cmd/svc/<name>/ack`.
//
// Bewusst KEIN Import interner Monitor-Pakete — nur HTTP + paho-MQTT. Ohne
// erreichbaren Monitor läuft der Proxy normal weiter (Heartbeat/Steuerung
// scheitern still und werden wiederholt).
package svcmon

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// Dienst-Zustände (Spalte service_state im Monitor): 1 läuft · 2 pausiert · 3 leert.
const (
	StateRunning  int32 = 1
	StatePaused   int32 = 2
	StateDraining int32 = 3
)

// Options bündelt die Laufzeit-Parameter des Reporters.
type Options struct {
	Device         string        // Gerätename im Monitor, z. B. "svc-edgeproxy"
	FormerDevice   string        // früherer Gerätename (meta.svc_formerly); leer = nie umbenannt
	ClientID       string        // Client-ID der Steuer-Verbindung (je Box eindeutig); leer = Device + "-ctl"
	IngestURL      string        // HTTP-Ingest-Endpunkt (Heartbeat). Leer ⇒ Heartbeat aus.
	Token          string        // X-Ingest-Token. Leer ⇒ Heartbeat aus.
	Interval       time.Duration // Heartbeat-Intervall (Default 30 s)
	ControlEnabled bool          // Fernsteuerung via cmd/svc/<name> bzw. cmd/svc/<kundennr>/<name>
	// Customer: Kundennummer des Mandanten im Monitor. Gesetzt → Steuer-Zweig
	// cmd/svc/<kundennr>/<name>; leer → cmd/svc/<name> (nur Eigenbetrieb). Seit 12.11.2026 lässt
	// der Monitor eine Kunden-Verbindung nur noch ihren eigenen Zweig lesen (T-SENS-20261107-02.1).
	Customer string
	Broker   string // Upstream-MQTT (tcp://host:port) für die Steuerung
	Username string // Upstream-MQTT-Benutzer (= Proxy-Upstream-Creds)
	Password string // Upstream-MQTT-Passwort / Token
	Version  string // Proxy-Version (Log und Heartbeat-Feld meta.svc_version)
	// Readings liefert zusätzliche Zahlen für den Heartbeat (Puffer, Verbindungen, Zähler);
	// nil = nur service_up/service_state/svc_uptime_s. Muss schnell sein und darf nicht blockieren.
	Readings func() map[string]float64
	// Networks liefert den Zustand der eingetragenen Zigbee-Netze (meta.networks); nil = keine.
	Networks  func() []NetworkState
	MaxPause  time.Duration // Höchstdauer von „pause"/„drain" (Default 60 min), danach läuft der Versand wieder
	OnStop    func()        // „stop"  → Proxy geordnet beenden
	OnRestart func()        // „restart" → Proxy beenden (Supervisor startet neu)
}

// NetworkState ist der Zustand eines Zigbee-Netzes im Heartbeat.
type NetworkState struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Online: was zigbee2mqtt zuletzt gemeldet hat; StateAgeS: vor wie vielen Sekunden. Beide
	// fehlen, solange es seit dem Start nichts gemeldet hat.
	Online    *bool  `json:"online,omitempty"`
	StateAgeS *int64 `json:"state_age_s,omitempty"`
}

// Reporter hält Heartbeat- und Steuer-Verbindung.
type Reporter struct {
	o     Options
	name  string // logischer Name (Device ohne "svc-") → cmd/svc/<name>
	state atomic.Int32
	// pauseUntil: Ende der laufenden Pause (UnixNano); 0 = keine
	pauseUntil atomic.Int64
	start      time.Time
	httpc      *http.Client
	client     mqtt.Client
}

// New erzeugt einen Reporter (Zustand „läuft").
func New(o Options) *Reporter {
	if o.Interval <= 0 {
		o.Interval = 30 * time.Second
	}
	if o.MaxPause <= 0 {
		o.MaxPause = time.Hour
	}
	r := &Reporter{
		o:     o,
		name:  strings.TrimPrefix(o.Device, "svc-"),
		start: time.Now(),
		httpc: &http.Client{Timeout: 10 * time.Second},
	}
	r.state.Store(StateRunning)
	return r
}

// Paused meldet, ob die Weiterleitung aktuell ruhen soll (pausiert ODER leert) —
// der Worker konsultiert das, um das Upstream-Senden zu pausieren (Daten bleiben
// derweil im Store&Forward-Puffer, kein Verlust).
func (r *Reporter) Paused() bool {
	s := r.state.Load()
	if s != StatePaused && s != StateDraining {
		return false
	}
	if until := r.pauseUntil.Load(); until > 0 && time.Now().UnixNano() >= until {
		if r.state.CompareAndSwap(s, StateRunning) {
			r.pauseUntil.Store(0)
			log.Printf("[svcmon] Pause nach %v beendet — Versand läuft wieder (Höchstdauer)", r.o.MaxPause)
		}
		return false
	}
	return true
}

func (r *Reporter) pause(state int32) {
	r.pauseUntil.Store(time.Now().Add(r.o.MaxPause).UnixNano())
	r.state.Store(state)
}

// Start fährt Heartbeat (und optional die Steuerung) hoch; läuft bis ctx endet.
func (r *Reporter) Start(ctx context.Context) {
	if r.o.ControlEnabled && r.o.Broker != "" {
		r.connectControl(ctx)
	}
	if r.o.IngestURL != "" && r.o.Token != "" {
		go r.heartbeatLoop(ctx)
		log.Printf("[svcmon] Heartbeat aktiv → %s als '%s' (alle %s)", r.o.IngestURL, r.o.Device, r.o.Interval)
	} else {
		log.Printf("[svcmon] Heartbeat aus (kein ingest_url/token) — Proxy läuft normal weiter")
	}
}

func (r *Reporter) heartbeatLoop(ctx context.Context) {
	r.sendHeartbeat() // sofort melden → Gerät früh anlegen
	t := time.NewTicker(r.o.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.sendHeartbeat()
		}
	}
}

func (r *Reporter) sendHeartbeat() {
	body, _ := json.Marshal(map[string]any{
		"device":   r.o.Device,
		"readings": r.readings(),
		"meta":     r.meta(),
	})
	req, err := http.NewRequest(http.MethodPost, r.o.IngestURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ingest-Token", r.o.Token)
	resp, err := r.httpc.Do(req)
	if err != nil {
		log.Printf("[svcmon] Heartbeat fehlgeschlagen: %v", err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 {
		log.Printf("[svcmon] Heartbeat abgelehnt: HTTP %d", resp.StatusCode)
	}
}

// Product: Produktname im Heartbeat (meta.svc_product). mlcmonit vergleicht Dienst-Versionen
// ohne Produktangabe mit der eigenen Server-Version — der Proxy hat eigene Nummern und wäre
// dort sonst immer „veraltet“.
const Product = "mlc2afmqttproxy"

// meta: Version und Produkt, wie mlcmonit sie liest (svc_version, svc_product). Ohne Version
// nur das Produkt.
func (r *Reporter) meta() map[string]any {
	m := map[string]any{"svc_product": Product}
	if r.o.Version != "" {
		m["svc_version"] = r.o.Version
	}
	if r.o.FormerDevice != "" {
		m["svc_formerly"] = r.o.FormerDevice
	}
	if r.o.Networks != nil {
		m["networks"] = r.o.Networks()
	}
	return m
}

// readings: Grundwerte, dann die zusätzlichen aus Options.Readings in fester Reihenfolge
// (Schlüssel sortiert); ein Grundwert wird nicht überschrieben.
func (r *Reporter) readings() []map[string]any {
	out := []map[string]any{
		{"key": "service_up", "value": 1},
		{"key": "service_state", "value": r.state.Load()},
		{"key": "svc_uptime_s", "value": int(time.Since(r.start).Seconds())},
	}
	if r.o.Readings == nil {
		return out
	}
	extra := r.o.Readings()
	keys := make([]string, 0, len(extra))
	for k := range extra {
		if k != "service_up" && k != "service_state" && k != "svc_uptime_s" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, map[string]any{"key": k, "value": extra[k]})
	}
	return out
}

// subscribeGranted: Hat der Broker das Abo angenommen? Rückgabecode ab 0x80 = abgelehnt. Ein Token
// ohne Ergebnis (anderer Typ) gilt als angenommen — paho meldet Fehler dann selbst.
func subscribeGranted(t mqtt.Token, topic string) bool {
	st, ok := t.(*mqtt.SubscribeToken)
	if !ok {
		return true
	}
	rc, found := st.Result()[topic]
	return !found || rc < 0x80
}

// cmdTopic: Steuer-Topic dieser Box — mit Kundennummer im Zweig des Mandanten, ohne im
// Eigenbetrieb (gleiche Form wie ingest.ServiceCommandTopic im Monitor).
func (r *Reporter) cmdTopic() string {
	if r.o.Customer == "" {
		return "cmd/svc/" + r.name
	}
	return "cmd/svc/" + r.o.Customer + "/" + r.name
}

// connectControl verbindet (best-effort, Auto-Reconnect) mit dem Upstream-Broker
// und abonniert cmd/svc/<name>. Scheitert die Verbindung, läuft der Proxy normal
// weiter; paho versucht im Hintergrund weiter zu verbinden.
func (r *Reporter) connectControl(ctx context.Context) {
	cmdTopic := r.cmdTopic()
	opts := mqtt.NewClientOptions().
		AddBroker(r.o.Broker).
		SetClientID(r.ctlClientID()).
		SetUsername(r.o.Username).
		SetPassword(r.o.Password).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectTimeout(10 * time.Second).
		SetOnConnectHandler(func(c mqtt.Client) {
			t := c.Subscribe(cmdTopic, 1, r.onCommand)
			if !t.WaitTimeout(10 * time.Second) {
				log.Printf("[svcmon] Subscribe %s: keine Antwort des Brokers", cmdTopic)
				return
			}
			if t.Error() != nil {
				log.Printf("[svcmon] Subscribe %s fehlgeschlagen: %v", cmdTopic, t.Error())
				return
			}
			// Der Broker kann ein Abo ablehnen, ohne dass paho einen Fehler meldet (SUBACK 0x80).
			// Bis 12.11.2026 stand dann trotzdem „Fernsteuerung aktiv“ im Log — etwa bei einer Box eines
			// Kunden-Mandanten ohne monitor.customer_number, deren Abo der Monitor nicht mehr erlaubt.
			if !subscribeGranted(t, cmdTopic) {
				log.Printf("[svcmon] Fernsteuerung abgelehnt: %s — der Monitor erlaubt dieses Topic nicht (Kundennummer in monitor.customer_number?)", cmdTopic)
				return
			}
			log.Printf("[svcmon] Fernsteuerung aktiv: %s", cmdTopic)
		})
	r.client = mqtt.NewClient(opts)
	if t := r.client.Connect(); t.WaitTimeout(10*time.Second) && t.Error() != nil {
		log.Printf("[svcmon] Control-Verbindung (vorerst) fehlgeschlagen: %v — Reconnect läuft", t.Error())
	}
	go func() { <-ctx.Done(); r.client.Disconnect(250) }()
}

// onCommand führt die Aktion aus und ackt auf cmd/svc/<name>/ack (Format wie der
// serviceagent des Monitors: service/action/command_id/status/error/state).
func (r *Reporter) onCommand(_ mqtt.Client, m mqtt.Message) {
	var cmd struct {
		Action    string `json:"action"`
		CommandID string `json:"command_id"`
	}
	// Ein gespeicherter (retained) Befehl ist kein Befehl, sondern ein Rest: Er käme bei jedem
	// Verbinden erneut. Ein retained „stop" beendete den Proxy bis 07.11.2026 nach jedem
	// Neustart sofort wieder (Sicherheitsprüfung P3-03). Befehle gelten nur, wenn sie jetzt kommen.
	if m.Retained() {
		log.Printf("[svcmon] gespeicherten Befehl auf %s verworfen (retained)", m.Topic())
		return
	}
	_ = json.Unmarshal(m.Payload(), &cmd)
	action := strings.TrimSpace(cmd.Action)
	if action == "" {
		return
	}

	status, errMsg := "ok", ""
	var post func()
	switch action {
	case "pause":
		r.pause(StatePaused)
	case "resume":
		r.pauseUntil.Store(0)
		r.state.Store(StateRunning)
	case "drain":
		r.pause(StateDraining)
	case "stop":
		post = r.o.OnStop
	case "restart":
		post = r.o.OnRestart
	default:
		status = "unknown"
	}

	r.ack(action, cmd.CommandID, status, errMsg)
	log.Printf("[svcmon] Befehl '%s' → %s", action, status)

	// stop/restart erst NACH dem Ack auslösen (sonst beendet sich der Prozess, bevor
	// das Ack rausging). Kurze Verzögerung, damit das Ack sicher gesendet ist.
	if post != nil {
		go func() {
			time.Sleep(500 * time.Millisecond)
			post()
		}()
	}
}

func (r *Reporter) ack(action, commandID, status, errMsg string) {
	if r.client == nil {
		return
	}
	ack, _ := json.Marshal(map[string]any{
		"service": r.name, "action": action, "command_id": commandID,
		"status": status, "error": errMsg, "state": r.state.Load(),
	})
	r.client.Publish(r.cmdTopic()+"/ack", 1, false, ack)
}

// ctlClientID: je Box eindeutig (Options.ClientID). Bis 07.11.2026 fest Device+"-ctl" — zwei
// Boxen warfen sich am Upstream gegenseitig hinaus (Sicherheitsprüfung P3-04).
func (r *Reporter) ctlClientID() string {
	if r.o.ClientID != "" {
		return r.o.ClientID
	}
	return r.o.Device + "-ctl"
}
