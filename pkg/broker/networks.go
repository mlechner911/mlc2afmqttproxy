package broker

import (
	"bytes"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"mlc2afmqttproxy/pkg/config"
	"mlc2afmqttproxy/pkg/storage"
)

// Netze mit Kennung (I-AFMQ-20270101-01): Beim Ablegen in den Puffer wird aus <base>/… das Topic
// zigbee2mqtt@<id>/…. Umgeschrieben wird hier und nicht beim Senden, damit Nachrichten, die vor
// einer Umstellung im Puffer lagen, ihr altes Topic behalten.
//
// Der Upstream kennt ein Gerät erst aus der Geräteliste seines Netzes. Deshalb warten Werte eines
// Netzes nach jedem Start, bis die Liste im Puffer steht. zigbee2mqtt sendet sie beim Verbinden;
// bleibt sie aus, gehen die Werte trotzdem weiter — verloren geht nichts.

// Grenzen des Wartens: danach geht es ohne Geräteliste weiter.
const (
	maxHeld      = 1000
	maxHeldBytes = 4 << 20
)

// holdTime ist die längste Wartezeit (in Tests kürzer).
var holdTime = 2 * time.Minute

// outlet ist ein Ausgang: der Puffer des Haupt-Upstreams oder einer Route.
type outlet struct {
	name   string
	store  *storage.Store
	stored func() // zählt eine abgelegte Nachricht; nil = nicht zählen

	mu    sync.Mutex
	gates map[string]*gate // Netzkennung → Schranke
}

// gate hält die Werte eines Netzes zurück, bis seine Geräteliste abgelegt ist.
type gate struct {
	open  bool
	held  []PayloadWrapper
	bytes int
	timer *time.Timer
}

// put legt eine Nachricht ab. Gehört sie zu einem Netz mit Kennung, bekommt sie dessen Topic und
// wartet, wenn die Geräteliste noch fehlt.
func (o *outlet) put(networks []config.NetworkConf, m PayloadWrapper) {
	for _, n := range networks {
		if rest, ok := strings.CutPrefix(m.Topic, n.BaseTopic+"/"); ok && n.ID != "" {
			m.Topic = n.UpstreamBase() + "/" + rest
			o.putNetwork(n.ID, rest == "bridge/devices" && isList(m.Payload), m)
			return
		}
	}
	o.append(m)
}

func (o *outlet) putNetwork(id string, list bool, m PayloadWrapper) {
	o.mu.Lock()
	defer o.mu.Unlock()
	g := o.gate(id)
	switch {
	case g.open:
		o.append(m)
	case list:
		o.append(m)
		o.release(g)
	default:
		o.hold(id, g, m)
	}
}

// gate liefert die Schranke des Netzes; o.mu ist gehalten.
func (o *outlet) gate(id string) *gate {
	if o.gates == nil {
		o.gates = map[string]*gate{}
	}
	if o.gates[id] == nil {
		o.gates[id] = &gate{}
	}
	return o.gates[id]
}

func (o *outlet) hold(id string, g *gate, m PayloadWrapper) {
	m.Payload = bytes.Clone(m.Payload) // der Broker verwendet seinen Speicher wieder
	g.held = append(g.held, m)
	g.bytes += len(m.Payload)
	if g.timer == nil {
		g.timer = time.AfterFunc(holdTime, func() {
			o.mu.Lock()
			defer o.mu.Unlock()
			o.giveUp(id, g, "keine Geräteliste in "+holdTime.String())
		})
	}
	if len(g.held) >= maxHeld || g.bytes >= maxHeldBytes {
		o.giveUp(id, g, "zu viele Nachrichten ohne Geräteliste")
	}
}

// giveUp gibt die Werte ohne Geräteliste frei.
func (o *outlet) giveUp(id string, g *gate, why string) {
	if g.open {
		return
	}
	log.Printf("[%s] Netz %s: %s — %d Nachricht(en) gehen ohne sie weiter", o.name, id, why, len(g.held))
	o.release(g)
}

// release öffnet die Schranke und legt das Zurückgehaltene in der Reihenfolge des Eingangs ab.
func (o *outlet) release(g *gate) {
	g.open = true
	if g.timer != nil {
		g.timer.Stop()
	}
	for _, m := range g.held {
		o.append(m)
	}
	g.held, g.bytes = nil, 0
}

// releaseAll gibt alles Zurückgehaltene frei.
func (o *outlet) releaseAll(why string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for id, g := range o.gates {
		o.giveUp(id, g, why)
	}
}

func (o *outlet) append(m PayloadWrapper) {
	val, err := json.Marshal(m)
	if err == nil {
		_, err = o.store.Append(val)
	}
	if err != nil {
		log.Printf("[%s] Nachricht nicht gespeichert: %v", o.name, err)
		return
	}
	if o.stored != nil {
		o.stored()
	}
}

// isList: Eine leere Nachricht löscht nur die gespeicherte Liste.
func isList(payload []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(payload), []byte("["))
}

// Forwarded meldet, ob Werte des Basis-Topics den Filter passieren (Hinweis beim Start).
func Forwarded(f *config.FilterConf, base string) bool { return prefixAllowed(f, base+"/x") }
