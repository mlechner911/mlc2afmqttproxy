package devices

import (
	"testing"
	"time"
)

const oneDevice = `[{"ieee_address":"0x01","friendly_name":"flur","type":"EndDevice"}]`

func twoNetworks() *Networks {
	return NewNetworks(Network{Base: "zigbee2mqtt", ID: "k7f3q2", Name: "Halle"}, Network{Base: "zigbee2mqtt-2", ID: "m4x9a1", Name: "Büro"})
}

// Ein umgezogenes Gerät steht in beiden Listen: Es zählt das Netz, das es erreicht.
func TestByIEEEChoosesNetwork(t *testing.T) {
	now := time.Now()
	n := twoNetworks()
	see := func(topic, payload string, after time.Duration) { n.Observe(topic, []byte(payload), now.Add(after)) }
	want := func(step, base string) {
		t.Helper()
		if d, ok := n.ByIEEE("0x01"); !ok || d.Base != base {
			t.Errorf("%s: %q (%v), want %q", step, d.Base, ok, base)
		}
	}
	if _, ok := n.ByIEEE("0x01"); ok {
		t.Fatal("unbekanntes Gerät gefunden")
	}
	see("zigbee2mqtt/bridge/devices", oneDevice, 0)
	want("nur in einem", "zigbee2mqtt")
	see("zigbee2mqtt-2/bridge/devices", oneDevice, 0)
	see("zigbee2mqtt/flur", `{}`, time.Minute)
	want("zuletzt in 1 gehört", "zigbee2mqtt")
	see("zigbee2mqtt-2/flur", `{}`, 2*time.Minute)
	want("zuletzt in 2 gehört", "zigbee2mqtt-2")
	see("zigbee2mqtt-2/flur/availability", `{"state":"offline"}`, 3*time.Minute)
	want("in 2 nicht erreichbar", "zigbee2mqtt")
	see("zigbee2mqtt-2/flur/availability", `{"state":"online"}`, 3*time.Minute)
	see("zigbee2mqtt-2/bridge/state", `{"state":"offline"}`, 4*time.Minute)
	want("Netz 2 ausgefallen", "zigbee2mqtt")
	if d, ok := n.In("zigbee2mqtt-2")("0x01"); !ok || d.Base != "zigbee2mqtt-2" {
		t.Errorf("auf ein Netz beschränkt: %+v", d)
	}
}

// Gleiche Namen in zwei Netzen zählen getrennt; das erste Netz führt den alten Verlauf fort.
func TestNetworksKeepDevicesApart(t *testing.T) {
	now, dir := time.Now(), t.TempDir()
	n := twoNetworks()
	for _, base := range []string{"zigbee2mqtt", "zigbee2mqtt-2"} {
		n.Observe(base+"/bridge/devices", []byte(oneDevice), now)
		n.Observe(base+"/flur", []byte(`{}`), now)
	}
	n.Observe("zigbee2mqtt-2/flur", []byte(`{}`), now)
	if c := n.Drain(); len(c) != 2 || c["flur"] != 1 || c["flur@m4x9a1"] != 2 {
		t.Errorf("Zähler %v", c)
	}
	if err := n.Save(dir, now); err != nil {
		t.Fatal(err)
	}
	old := New("") // Dateien einer Version mit nur einem Netz
	if err := old.Load(dir + "/devices.json"); err != nil || len(old.List()) != 1 {
		t.Errorf("erstes Netz nicht in devices.json: %v", err)
	}
	again := twoNetworks()
	if err := again.Load(dir, now); err != nil {
		t.Fatal(err)
	}
	l := again.List()
	if len(l) != 2 || l[0].HistoryKey() != "flur" || l[1].HistoryKey() != "flur@m4x9a1" || l[1].NetworkName != "Büro" {
		t.Errorf("nach dem Laden %+v", l)
	}
}
