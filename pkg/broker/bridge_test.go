package broker

import (
	"testing"
	"time"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

// TestBridgeState: beide Formen der Zustandsmeldung; unbekannt bis zur ersten Meldung;
// offline, sobald eine von mehreren Bridges offline ist; anderes wird nicht als Zustand gelesen.
func TestBridgeState(t *testing.T) {
	resetBridgeState()
	t.Cleanup(resetBridgeState)
	if _, known, _ := BridgeState(); known {
		t.Fatal("ohne Meldung muss der Zustand unbekannt sein — sonst meldet ein Standort ohne zigbee2mqtt einen Ausfall")
	}
	now := time.Now()
	noteBridgeState("zigbee2mqtt/sensor1", []byte(`{"temperature":4}`), now)
	noteBridgeState("zigbee2mqtt/bridge/info", []byte(`{"state":"offline"}`), now)
	noteBridgeState("zigbee2mqtt/bridge/state", []byte(`{"foo":1}`), now)
	noteBridgeState("/bridge/state", []byte(`offline`), now)
	if _, known, _ := BridgeState(); known {
		t.Fatal("Gerätemeldung, bridge/info, fremde Nutzlast oder leeres Basis-Topic sind kein Zustand")
	}
	noteBridgeState("zigbee2mqtt/bridge/state", []byte(`{"state":"online"}`), now)
	if on, known, at := BridgeState(); !on || !known || !at.Equal(now) {
		t.Fatalf("JSON online: online=%v known=%v", on, known)
	}
	noteBridgeState("zigbee2mqtt/bridge/state", []byte("offline\n"), now.Add(time.Second))
	if on, known, at := BridgeState(); on || !known || !at.Equal(now.Add(time.Second)) {
		t.Fatalf("Text offline: online=%v known=%v", on, known)
	}
	noteBridgeState("zigbee2mqtt/bridge/state", []byte(`online`), now.Add(2*time.Second))
	noteBridgeState("halle2/z2m/bridge/state", []byte(`{"state":"offline"}`), now.Add(3*time.Second))
	if on, _, _ := BridgeState(); on {
		t.Fatal("zwei Bridges, eine offline: muss offline melden")
	}
	noteBridgeState("halle2/z2m/bridge/state", []byte(`{"state":"online"}`), now.Add(4*time.Second))
	if on, _, _ := BridgeState(); !on {
		t.Fatal("beide wieder online")
	}
}

// TestBridgeStateFromHook: Der Zustand kommt über beide Wege an — als gewöhnliche Meldung
// (retained „online“, oder „offline“ über eine Bridge von einem anderen Broker) und als letzter
// Wille eines direkt verbundenen zigbee2mqtt (der läuft nicht über OnPublish). Der Filter für
// die Weiterleitung ändert daran nichts.
func TestBridgeStateFromHook(t *testing.T) {
	resetBridgeState()
	t.Cleanup(resetBridgeState)
	h := &StoreHook{}
	h.diskFull.Store(true) // nichts speichern: es geht nur um den Merker
	if !h.Provides(mqtt.OnWillSent) {
		t.Fatal("der Hook muss den letzten Willen sehen")
	}
	if _, err := h.OnPublish(nil, packets.Packet{TopicName: "zigbee2mqtt/bridge/state", Payload: []byte(`{"state":"online"}`)}); err != nil {
		t.Fatal(err)
	}
	if on, known, _ := BridgeState(); !on || !known {
		t.Fatal("online über OnPublish nicht gemerkt")
	}
	h.OnWillSent(nil, packets.Packet{TopicName: "zigbee2mqtt/bridge/state", Payload: []byte(`{"state":"offline"}`)})
	if on, known, _ := BridgeState(); on || !known {
		t.Fatal("offline über den letzten Willen nicht gemerkt")
	}
}
