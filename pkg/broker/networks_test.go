package broker

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mochi-mqtt/server/v2/packets"
	"mlc2afmqttproxy/pkg/config"
	"mlc2afmqttproxy/pkg/storage"
)

var testNets = []config.NetworkConf{{BaseTopic: "zigbee2mqtt", ID: "k7f3q2"}, {BaseTopic: "zigbee2mqtt-2", ID: "m4x9a1"}}

func testStore(t *testing.T) *storage.Store {
	t.Helper()
	st, err := storage.InitBadger(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

// drain liest den Puffer leer: „Topic Nutzlast“ in der Reihenfolge des Ablegens.
func drain(t *testing.T, st *storage.Store) []string {
	t.Helper()
	out := []string{}
	for n, _ := st.GetSize(); n > 0; n-- {
		key, val, err := st.PeekFirst()
		if err != nil {
			t.Fatal(err)
		}
		var m PayloadWrapper
		if err := json.Unmarshal(val, &m); err != nil || m.Time == "" {
			t.Fatalf("Eintrag %s: %v", val, err)
		}
		out = append(out, m.Topic+" "+string(m.Payload))
		if err := st.Delete(key); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func publish(t *testing.T, h *StoreHook, topic, payload string) {
	t.Helper()
	if _, err := h.OnPublish(nil, packets.Packet{TopicName: topic, Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
}

func netHook(st *storage.Store, nets []config.NetworkConf) *StoreHook {
	return &StoreHook{main: &outlet{name: "test", store: st}, networks: nets, lastSeen: map[string]lastMsg{}}
}

func expect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("Puffer\n got %q\nwant %q", got, want)
	}
}

// Werte warten je Netz auf dessen Geräteliste; Topics ohne Netz gehen sofort und unverändert.
func TestNetworksListFirst(t *testing.T) {
	st := testStore(t)
	h := netHook(st, testNets)
	publish(t, h, "zigbee2mqtt/0x01", "1")
	publish(t, h, "zigbee2mqtt-2/0x02", "2")
	publish(t, h, "zigbee2mqtt/0x01", "3")
	publish(t, h, "anderes/topic", "x")
	publish(t, h, "zigbee2mqtt/bridge/devices", "") // löscht nur die gespeicherte Liste
	expect(t, drain(t, st), "anderes/topic x")

	publish(t, h, "zigbee2mqtt/bridge/devices", "[]")
	publish(t, h, "zigbee2mqtt/0x01/availability", "online")
	expect(t, drain(t, st), "zigbee2mqtt@k7f3q2/bridge/devices []", "zigbee2mqtt@k7f3q2/0x01 1",
		"zigbee2mqtt@k7f3q2/0x01 3", "zigbee2mqtt@k7f3q2/bridge/devices ", "zigbee2mqtt@k7f3q2/0x01/availability online")

	h.OnStopped() // Netz 2 hat nie eine Liste gesendet
	expect(t, drain(t, st), "zigbee2mqtt@m4x9a1/0x02 2")
}

// Ein Netz ohne Kennung verhält sich wie vor der Einführung.
func TestNetworkWithoutID(t *testing.T) {
	st := testStore(t)
	h := netHook(st, []config.NetworkConf{{BaseTopic: "zigbee2mqtt"}})
	publish(t, h, "zigbee2mqtt/0x01", "1")
	expect(t, drain(t, st), "zigbee2mqtt/0x01 1")
}

func TestNetworksGiveUp(t *testing.T) {
	old := holdTime
	holdTime = 50 * time.Millisecond
	t.Cleanup(func() { holdTime = old })
	st := testStore(t)
	h := netHook(st, testNets)
	publish(t, h, "zigbee2mqtt/0x01", "1")
	deadline := time.Now().Add(3 * time.Second)
	for n := 0; n == 0 && time.Now().Before(deadline); n, _ = st.GetSize() {
		time.Sleep(10 * time.Millisecond)
	}
	expect(t, drain(t, st), "zigbee2mqtt@k7f3q2/0x01 1")
}

func TestNetworksHoldLimit(t *testing.T) {
	st := testStore(t)
	h := netHook(st, testNets)
	for i := range maxHeld + 5 {
		publish(t, h, "zigbee2mqtt/0x01", fmt.Sprint(i))
	}
	got := drain(t, st)
	if len(got) != maxHeld+5 || got[0] != "zigbee2mqtt@k7f3q2/0x01 0" || got[maxHeld+4] != fmt.Sprintf("zigbee2mqtt@k7f3q2/0x01 %d", maxHeld+4) {
		t.Errorf("%d Nachrichten statt %d, oder falsche Reihenfolge", len(got), maxHeld+5)
	}
}

// Jede Route hat ihre eigene Schranke, gleiche Namen in zwei Netzen bleiben getrennt.
func TestRouteNetworks(t *testing.T) {
	list := func(ieee string) string { return `[{"ieee_address":"` + ieee + `","friendly_name":"flur"}]` }
	st, all, second := testStore(t), testStore(t), testStore(t)
	h := netHook(st, testNets)
	h.routes = []Route{
		NewRoute(config.RouteConf{Name: "alle", Devices: []string{"0x02"}}, all, testNets...),
		NewRoute(config.RouteConf{Name: "zwei", BaseTopic: "zigbee2mqtt-2"}, second, testNets...),
	}
	h.outlets = []*outlet{{store: all}, {store: second}}
	publish(t, h, "zigbee2mqtt/bridge/devices", list("0x01"))
	publish(t, h, "zigbee2mqtt-2/bridge/devices", list("0x02"))
	publish(t, h, "zigbee2mqtt/flur", "1")
	publish(t, h, "zigbee2mqtt-2/flur", "2")
	expect(t, drain(t, all), "zigbee2mqtt@k7f3q2/bridge/devices []",
		"zigbee2mqtt@m4x9a1/bridge/devices "+list("0x02"), "zigbee2mqtt@m4x9a1/flur 2")
	expect(t, drain(t, second), "zigbee2mqtt@m4x9a1/bridge/devices "+list("0x02"), "zigbee2mqtt@m4x9a1/flur 2")
}

func TestBridgeStatePerNetwork(t *testing.T) {
	resetBridgeState()
	t.Cleanup(resetBridgeState)
	now := time.Now()
	noteBridgeState("zigbee2mqtt/bridge/state", []byte("online"), now)
	noteBridgeState("fremd/bridge/state", []byte("offline"), now)
	if on, known, _ := BridgeState("zigbee2mqtt", "zigbee2mqtt-2"); !on || !known {
		t.Error("eine nicht eingetragene Bridge zählt nicht mit")
	}
	if on, known, _ := BridgeState("zigbee2mqtt-2"); on || known {
		t.Error("Netz ohne Meldung ist unbekannt")
	}
}

func TestCommandsInEveryNetwork(t *testing.T) {
	SetCommandBase("zigbee2mqtt", "zigbee2mqtt-2")
	t.Cleanup(func() { SetCommandBase("zigbee2mqtt") })
	for topic, want := range map[string]bool{"zigbee2mqtt/a/set": true, "zigbee2mqtt-2/a/set": true,
		"zigbee2mqtt-2/bridge/request/permit_join": true, "zigbee2mqtt-2/a": false, "zigbee2mqtt-3/a/set": false} {
		if got := isCommand(nil, topic); got != want {
			t.Errorf("%s: %v", topic, got)
		}
	}
}
