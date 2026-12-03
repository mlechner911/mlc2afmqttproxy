package forwarder

import (
	"sync"

	"github.com/eclipse/paho.golang/paho"
)

// topicAliases vergibt MQTT-5-Topic-Aliase für den Upstream. Ersetzt den TAHandler aus
// paho.golang (extensions/topicaliases, v0.24.0): Der greift beim (max+1)-ten Topic hinter das
// Ende seiner Tabelle und bringt den Proxy zum Absturz (panic: index out of range [65] with
// length 65, 03.12.2026). Außerdem richtet sich die Zahl hier nach dem, was der Broker im
// CONNACK erlaubt (TopicAliasMaximum), statt fest 64 zu senden.
//
// Sind alle Aliase vergeben, geht das Topic ausgeschrieben hinaus — kein Austausch, damit eine
// Nachricht nie unter einem umgewidmeten Alias landet.
type topicAliases struct {
	mu     sync.Mutex
	limit  uint16            // höchster erlaubter Alias dieser Verbindung; 0 = keine Aliase
	want   uint16            // höchstens so viele, auch wenn der Broker mehr erlaubt
	byName map[string]uint16 // Topic → Alias
}

func newTopicAliases(want uint16) *topicAliases {
	return &topicAliases{want: want, byName: map[string]uint16{}}
}

// reset gilt für eine neue Verbindung: Aliase überleben keine Verbindung (MQTT 5, 3.3.2.3.4).
// brokerMax ist TopicAliasMaximum aus dem CONNACK; fehlt es, sind keine Aliase erlaubt.
func (t *topicAliases) reset(brokerMax uint16) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.limit = min(t.want, brokerMax)
	clear(t.byName)
}

// publishHook setzt vor dem Senden den Alias. Ein bekanntes Topic geht nur als Alias hinaus,
// ein neues mit Topic und neuem Alias; ohne freien Alias unverändert.
func (t *topicAliases) publishHook(p *paho.Publish) {
	if p.Properties != nil && p.Properties.TopicAlias != nil {
		return // vom Aufrufer gesetzt
	}
	t.mu.Lock()
	a, known := t.byName[p.Topic]
	if !known && t.limit > 0 && len(t.byName) < int(t.limit) {
		a = uint16(len(t.byName) + 1)
		t.byName[p.Topic] = a
	}
	t.mu.Unlock()
	if a == 0 {
		return
	}
	if p.Properties == nil {
		p.Properties = &paho.PublishProperties{}
	}
	p.Properties.TopicAlias = paho.Uint16(a)
	if known {
		p.Topic = ""
	}
}
