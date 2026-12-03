package forwarder

import (
	"fmt"
	"sync"
	"testing"

	"github.com/eclipse/paho.golang/paho"
)

func send(t *topicAliases, topic string) *paho.Publish {
	p := &paho.Publish{Topic: topic}
	t.publishHook(p)
	return p
}

func alias(p *paho.Publish) uint16 {
	if p.Properties == nil || p.Properties.TopicAlias == nil {
		return 0
	}
	return *p.Properties.TopicAlias
}

// Mehr Topics als Aliase: kein Absturz (paho-TAHandler: panic beim 65. Topic), überzählige
// Topics gehen ausgeschrieben ohne Alias hinaus.
func TestTopicAliasesMoreTopicsThanAliases(t *testing.T) {
	ta := newTopicAliases(64)
	ta.reset(64)
	for i := range 200 {
		topic := fmt.Sprintf("zigbee2mqtt/dev%d", i)
		p := send(ta, topic)
		switch {
		case i < 64 && alias(p) != uint16(i+1):
			t.Fatalf("%s: Alias %d, erwartet %d", topic, alias(p), i+1)
		case i >= 64 && alias(p) != 0:
			t.Fatalf("%s: Alias %d, erwartet keinen", topic, alias(p))
		}
		if p.Topic != topic {
			t.Fatalf("erste Sendung muss das Topic tragen, war %q", p.Topic)
		}
	}
	// Bekanntes Topic: nur noch der Alias.
	if p := send(ta, "zigbee2mqtt/dev3"); alias(p) != 4 || p.Topic != "" {
		t.Fatalf("bekanntes Topic: Alias %d, Topic %q", alias(p), p.Topic)
	}
	// Ohne Alias bleibt es ausgeschrieben.
	if p := send(ta, "zigbee2mqtt/dev100"); alias(p) != 0 || p.Topic != "zigbee2mqtt/dev100" {
		t.Fatalf("Topic ohne Alias: Alias %d, Topic %q", alias(p), p.Topic)
	}
}

// Der Broker bestimmt die Obergrenze; ohne TopicAliasMaximum keine Aliase.
func TestTopicAliasesBrokerLimit(t *testing.T) {
	ta := newTopicAliases(64)
	ta.reset(10)
	for i := range 20 {
		if a := alias(send(ta, fmt.Sprintf("t/%d", i))); a > 10 {
			t.Fatalf("Alias %d über der Grenze des Brokers (10)", a)
		}
	}
	ta.reset(0)
	if p := send(ta, "t/1"); alias(p) != 0 || p.Topic != "t/1" {
		t.Fatalf("Broker ohne Aliase: Alias %d, Topic %q", alias(p), p.Topic)
	}
}

// Neue Verbindung: alte Zuordnungen gelten nicht mehr, das Topic geht wieder ausgeschrieben.
func TestTopicAliasesResetOnReconnect(t *testing.T) {
	ta := newTopicAliases(64)
	ta.reset(64)
	send(ta, "a")
	ta.reset(64)
	if p := send(ta, "a"); p.Topic != "a" || alias(p) != 1 {
		t.Fatalf("nach reset: Alias %d, Topic %q", alias(p), p.Topic)
	}
}

// Gleichzeitige Sendungen (Worker und Routen): jeder Alias genau einem Topic (go test -race).
func TestTopicAliasesConcurrent(t *testing.T) {
	ta := newTopicAliases(64)
	ta.reset(64)
	var wg sync.WaitGroup
	var mu sync.Mutex
	seen := map[uint16]string{}
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 100 {
				topic := fmt.Sprintf("t/%d", (g*37+i)%150)
				p := &paho.Publish{Topic: topic}
				ta.publishHook(p)
				if a := alias(p); a != 0 {
					mu.Lock()
					if prev, ok := seen[a]; ok && prev != topic {
						t.Errorf("Alias %d für %q und %q", a, prev, topic)
					}
					seen[a] = topic
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
}
