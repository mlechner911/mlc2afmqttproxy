// Package broker initialisiert und verwaltet den lokalen, eingebetteten Mochi-MQTT-Broker
// sowie dessen StoreHook zur persistenten Zwischenspeicherung eingehender Nachrichten.
package broker

import (
	"bytes"
	"encoding/json"
	"log"
	"net"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mlc2afmqttproxy/pkg/config"
	"mlc2afmqttproxy/pkg/metrics"
	"mlc2afmqttproxy/pkg/storage"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/listeners"
	"github.com/mochi-mqtt/server/v2/packets"
)

// PayloadWrapper umschließt das MQTT-Topic und die eigentlichen Nutzdaten (Payload),
// um sie gemeinsam als ein JSON-Dokument in der BadgerDB speichern zu können.
type PayloadWrapper struct {
	// Das ursprüngliche MQTT-Topic
	Topic   string `json:"topic"`
	// Die rohen Payload-Bytes der Nachricht
	Payload []byte `json:"payload"`
	// Time ist der Empfangszeitpunkt (UTC, RFC3339Nano) — die Messzeit, mit der die Nachricht
	// weitergeleitet wird. Seit 07.11.2026 im Eintrag statt im Schlüssel (storage.Append).
	Time string `json:"time,omitempty"`
}

// lastMsg speichert den Zeitpunkt und den Payload der zuletzt gesehenen Nachricht für ein Topic
type lastMsg struct {
	payload   []byte
	timestamp time.Time
}

// StoreHook implementiert einen Mochi-MQTT Hook (HookBase), welcher alle
// eingehenden Publish-Pakete abfängt und sie serialisiert in der BadgerDB ablegt.
type StoreHook struct {
	mqtt.HookBase
	// main ist der Puffer des Haupt-Upstreams, outlets sind die der Routen (gleiche Reihenfolge)
	main    *outlet
	outlets []*outlet
	// networks sind die Zigbee-Netze; ihre Kennung kommt beim Ablegen ins Topic (networks.go)
	networks []config.NetworkConf
	// filter enthält die optionalen Präfix-Regeln für das Speichern und Weiterleiten
	filter *config.FilterConf
	// dedupInterval gibt an, wie viele Millisekunden identische Payloads ignoriert werden
	dedupInterval int
	// dedupIgnoreKeys definiert JSON-Keys, die beim intelligenten Vergleich ignoriert werden
	dedupIgnoreKeys []string
	// routes sind zusätzliche Upstreams mit eigenem Puffer (config.Routes)
	routes []Route
	
	mu       sync.Mutex
	lastSeen map[string]lastMsg

	// diskFull wird auf true gesetzt, wenn die BadgerDB das Limit erreicht hat
	diskFull atomic.Bool
}

// ID liefert den eindeutigen Bezeichner des Hooks zurück.
func (h *StoreHook) ID() string {
	return "store-hook"
}

// Provides prüft, welche Event-Typen dieser Hook verarbeitet.
// OnPublish für alles, was ein Client publiziert; OnWillSent, weil der letzte Wille eines Clients
// (zigbee2mqtt: bridge/state „offline“) nicht über OnPublish läuft.
func (h *StoreHook) Provides(b byte) bool {
	return bytes.Contains([]byte{
		mqtt.OnPublish,
		mqtt.OnWillSent,
		mqtt.OnStopped,
	}, []byte{b})
}

// OnWillSent: Der Broker hat den letzten Willen eines Clients verschickt. Uns interessiert nur
// der Zustand der zigbee2mqtt-Bridge (bridge.go); gepuffert oder weitergeleitet wird nichts.
func (h *StoreHook) OnWillSent(_ *mqtt.Client, pk packets.Packet) {
	noteBridgeState(pk.TopicName, pk.Payload, time.Now())
}

// OnStopped: Was noch auf eine Geräteliste wartet, kommt vor dem Ende in den Puffer.
func (h *StoreHook) OnStopped() {
	for _, o := range append([]*outlet{h.main}, h.outlets...) {
		o.releaseAll("Proxy endet")
	}
}

// OnPublish wird aufgerufen, wenn ein Client eine Nachricht auf dem Broker publiziert.
// Die Nachricht wird abgefangen, in einen PayloadWrapper gepackt und mit dem
// aktuellen Zeitstempel (für die FIFO-Abarbeitung) in der BadgerDB gespeichert.
func (h *StoreHook) OnPublish(cl *mqtt.Client, pk packets.Packet) (packets.Packet, error) {
	if isCommand(cl, pk.TopicName) {
		metrics.IncCommandSkipped()
		return pk, nil // Befehl, kein Messwert: nicht puffern, nicht weiterleiten
	}
	metrics.IncReceived()
	observe(pk.TopicName, pk.Payload)
	// Zustand der Bridge merken — vor Filter und Puffer: Er gehört ins Lebenszeichen, auch wenn
	// bridge/… nicht weitergeleitet wird.
	noteBridgeState(pk.TopicName, pk.Payload, time.Now())

	// "Tail Drop": Wenn die Festplatte (DB) voll ist, verwerfen wir sofort alle neuen Nachrichten.
	if h.diskFull.Load() {
		// Verwerfen, ohne zu speichern oder weiterzuleiten — gezählt, denn diese Werte fehlen im
		// Nachweis (/stats: messages_dropped_buffer_full_total).
		metrics.IncDroppedFull()
		return pk, nil
	}

	topic := pk.TopicName

	// 1. Filter: IgnoredPrefixes (Blacklist) — vor der Positivliste, damit ein Treffer der Regel
	// zugeschrieben wird, die ihn ausdrücklich nennt (z. B. „homeassistant/“). Bis 25.11.2026 kam
	// die Positivliste zuerst; was sie nicht erlaubte, zählte nur pauschal als „allow“. Verworfen
	// wird in beiden Reihenfolgen dasselbe.
	if h.filter != nil && len(h.filter.IgnoredPrefixes) > 0 {
		for _, prefix := range h.filter.IgnoredPrefixes {
			if strings.HasPrefix(topic, prefix) {
				// Topic in der Blacklist -> Verwerfen (nicht speichern)
				metrics.IncFiltered("ignore:" + prefix)
				return pk, nil
			}
		}
	}

	// 2. Filter: AllowedPrefixes (Whitelist)
	if h.filter != nil && len(h.filter.AllowedPrefixes) > 0 {
		allowed := false
		for _, prefix := range h.filter.AllowedPrefixes {
			if strings.HasPrefix(topic, prefix) {
				allowed = true
				break
			}
		}
		if !allowed {
			// Topic nicht in der Whitelist -> Verwerfen (nicht speichern)
			metrics.IncFiltered("allow")
			return pk, nil
		}
	}

	// 3. Filter: Deduplizierung (Debouncing) für schnelle Spam-Bursts
	if h.dedupInterval > 0 {
		h.mu.Lock()
		last, exists := h.lastSeen[topic]
		now := time.Now()
		
		if exists && time.Since(last.timestamp).Milliseconds() < int64(h.dedupInterval) {
			if isPayloadEffectivelyEqual(last.payload, pk.Payload, h.dedupIgnoreKeys) {
				h.mu.Unlock()
				// Zähle die weggeworfene Nachricht
				metrics.IncDeduplicated()
				// Ignoriere identische Nachricht im selben Zeitfenster
				return pk, nil
			}
		}
		
		// Map updaten
		h.lastSeen[topic] = lastMsg{
			payload:   append([]byte(nil), pk.Payload...), // Kopie erstellen, da pk.Payload überschrieben werden könnte
			timestamp: now,
		}
		h.mu.Unlock()
	}

	// Empfangszeit in den Eintrag; der Schlüssel ist eine laufende Nummer (storage.Append) — eindeutig
	// und in Ankunftsreihenfolge, auch wenn die Uhr springt.
	empfangen := time.Now().UTC().Format(time.RFC3339Nano)

	h.main.put(h.networks, PayloadWrapper{Topic: topic, Payload: pk.Payload, Time: empfangen})

	// Zusätzliche Routen: eigener Puffer je Route, eigene Regeln (Filter, Geräteliste).
	for i, rt := range h.routes {
		if p, ok := rt.Accept(topic, pk.Payload); ok {
			h.outlets[i].put(h.networks, PayloadWrapper{Topic: topic, Payload: p, Time: empfangen})
		}
	}

	return pk, nil
}

// isPayloadEffectivelyEqual vergleicht zwei Payloads. Zuerst via einfachem Byte-Vergleich.
// Wenn dedupIgnoreKeys gesetzt sind und beide Payloads gültiges JSON sind, werden die ignorierten
// Keys aus dem Vergleich herausgenommen.
func isPayloadEffectivelyEqual(a, b []byte, ignoreKeys []string) bool {
	if bytes.Equal(a, b) {
		return true
	}

	if len(ignoreKeys) == 0 {
		return false
	}

	// Falls beides potentielle JSON-Objekte sind, Smart-Vergleich machen
	if len(a) > 0 && a[0] == '{' && len(b) > 0 && b[0] == '{' {
		var mapA, mapB map[string]interface{}
		if err := json.Unmarshal(a, &mapA); err == nil {
			if err := json.Unmarshal(b, &mapB); err == nil {
				// Flüchtige Keys entfernen
				for _, k := range ignoreKeys {
					delete(mapA, k)
					delete(mapB, k)
				}
				// DeepEqual führt einen korrekten und typsicheren rekursiven Vergleich durch
				return reflect.DeepEqual(mapA, mapB)
			}
		}
	}

	return false
}

// StartLocalBroker initialisiert und startet den eingebetteten Mochi MQTT Server.
// Er stellt zwei Schnittstellen bereit:
// 1. TCP Listener: Auf diesem Port (standardmäßig 1883) lauschen wir auf lokale Geräte wie Zigbee2MQTT.
// 2. WebSocket Listener: Auf diesem Port (standardmäßig 1885) verbinden sich Web-Clients wie das Svelte Dashboard.
// Der Registrierte StoreHook stellt sicher, dass alle Publish-Nachrichten persistent gespeichert werden.
func StartLocalBroker(bind string, users []config.LocalUser, port int, wsPort int, store *storage.Store, filter *config.FilterConf, dedupInterval int, dedupIgnoreKeys []string, maxDbSizeMB int, networks []config.NetworkConf, routes ...Route) (*mqtt.Server, error) {
	// Größte Nachricht: z2m-Zustände sind < 4 KiB, bridge/devices mit vielen Geräten einige 100 KiB.
	// Bis 07.11.2026 unbegrenzt — eine 100-MB-Nachricht wurde angenommen, kostete fast 1 GB Speicher
	// und ging danach still verloren, weil die Datenbank sie ablehnte (Sicherheitsprüfung P3-08).
	server := mqtt.New(&mqtt.Options{Capabilities: localCapabilities(), InlineClient: inlineEnabled.Load()})

	// Anmeldung: von Loopback frei, von außen nur mit Konto (auth.go). Vorher auth.AllowHook.
	if err := server.AddHook(NewLocalAuthHook(users), nil); err != nil {
		return nil, err
	}

	hook := &StoreHook{
		main:            &outlet{name: "Haupt-Upstream", store: store, stored: metrics.IncStored},
		networks:        networks,
		filter:          filter,
		dedupInterval:   dedupInterval,
		dedupIgnoreKeys: dedupIgnoreKeys,
		lastSeen:        make(map[string]lastMsg),
		routes:          routes,
	}
	
	for _, rt := range routes {
		hook.outlets = append(hook.outlets, &outlet{name: "Route " + rt.Name, store: rt.Store})
	}

	// Hook für die BadgerDB-Pufferung registrieren
	_ = server.AddHook(hook, nil)

	// Goroutine für Disk Full Überwachung (Tail Drop)
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			hook.pruneLastSeen(time.Now())
			// GEPUFFERTE (noch nicht weitergeleitete) Menge messen — nicht die rohe
			// BadgerDB-Dateigröße (die durch Value-Log-Churn der Realität nachhinkt und
			// fälschlich Tail-Drop auslöst, obwohl real fast nichts gepuffert ist).
			sizeMB := store.GetPendingSizeMB()
			metrics.SetPendingMB(sizeMB)
			if sizeMB >= int64(maxDbSizeMB) {
				if !hook.diskFull.Load() {
					log.Printf("WARNUNG: Puffer-Limit erreicht (%d MB gepuffert / %d MB). Gehe in Read-Only Tail-Drop Modus!", sizeMB, maxDbSizeMB)
					hook.diskFull.Store(true)
					metrics.SetBufferFull(true)
				}
			} else {
				if hook.diskFull.Load() {
					log.Printf("INFO: Puffer wieder unter Limit (%d MB gepuffert / %d MB). Tail-Drop beendet.", sizeMB, maxDbSizeMB)
					hook.diskFull.Store(false)
					metrics.SetBufferFull(false)
				}
			}
		}
	}()

	// Lokaler TCP Listener einrichten
	address := net.JoinHostPort(bind, strconv.Itoa(port))
	err := server.AddListener(listeners.NewTCP(listeners.Config{
		ID:      tcpListenerID,
		Address: address,
	}))
	if err != nil {
		return nil, err
	}

	// Lokaler WebSocket Listener für das Live Dashboard einrichten
	wsAddress := net.JoinHostPort(bind, strconv.Itoa(wsPort))
	err = server.AddListener(listeners.NewWebsocket(listeners.Config{
		ID:      "ws-local",
		Address: wsAddress,
	}))
	if err != nil {
		return nil, err
	}

	// Server asynchron starten
	go func() {
		log.Printf("Starte lokalen Mochi Broker auf %s", address)
		err := server.Serve()
		if err != nil {
			log.Fatalf("Mochi broker beendet mit Fehler: %v", err)
		}
	}()

	return server, nil
}

// MaxLocalPacketSize ist die größte Nachricht, die der lokale Broker annimmt (1 MiB).
const MaxLocalPacketSize = 1 << 20

// retainedSeconds: Gespeicherte (retained) Nachrichten bleiben, bis sie ersetzt oder gelöscht werden.
// Mochi verwirft sie sonst nach 24 h; zigbee2mqtt sendet Geräteliste und Zustand aber nur beim
// Verbinden. 0 („unbegrenzt“) geht nicht: Damit liefen Quittungen für QoS 2 sofort ab. 100 Jahre
// passen noch in das Feld des Protokolls (uint32).
const retainedSeconds = 100 * 365 * 24 * 60 * 60

func localCapabilities() *mqtt.Capabilities {
	c := mqtt.NewDefaultServerCapabilities()
	c.MaximumPacketSize = MaxLocalPacketSize
	c.MaximumMessageExpiryInterval = retainedSeconds
	return c
}

// pruneLastSeen entfernt Dedup-Einträge, die älter als das Intervall sind — danach vergleicht
// OnPublish ohnehin nicht mehr mit ihnen. Bis 07.11.2026 wuchs die Map mit jedem neuen Topic
// unbegrenzt: 200 000 erfundene Topics kosteten 1,4 GB Speicher (Sicherheitsprüfung P3-08).
func (h *StoreHook) pruneLastSeen(now time.Time) int {
	if h.dedupInterval <= 0 {
		return 0
	}
	maxAge := time.Duration(h.dedupInterval) * time.Millisecond
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for k, v := range h.lastSeen {
		if now.Sub(v.timestamp) >= maxAge {
			delete(h.lastSeen, k)
			n++
		}
	}
	return n
}
