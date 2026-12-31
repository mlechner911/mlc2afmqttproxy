package broker

import (
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
)

// zigbee2mqtt sendet Geräteliste und Zustand nur beim Verbinden. Wer sich Tage später am lokalen
// Broker anmeldet, muss sie trotzdem bekommen.
func TestRetainedMessagesDoNotExpire(t *testing.T) {
	s := mqtt.New(&mqtt.Options{Capabilities: localCapabilities(), InlineClient: true})
	if err := s.Serve(); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const topic = "zigbee2mqtt/bridge/devices"
	if err := s.Publish(topic, []byte("[]"), true, 0); err != nil {
		t.Fatal(err)
	}
	pk, ok := s.Topics.Retained.Get(topic)
	if !ok {
		t.Fatal("nicht gespeichert")
	}
	const age = int64(90 * 24 * time.Hour / time.Second)
	pk.Created -= age
	pk.Expiry -= age
	s.Topics.Retained.Add(topic, pk)
	time.Sleep(2500 * time.Millisecond) // der Broker räumt jede Sekunde auf
	if _, ok := s.Topics.Retained.Get(topic); !ok {
		t.Error("nach 90 Tagen gelöscht")
	}
}
