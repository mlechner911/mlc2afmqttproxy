package config

import (
	"strings"
	"testing"
)

const twoNets = "  zigbee_networks:\n    - {base_topic: zigbee2mqtt, id: k7f3q2, name: Halle}\n    - {base_topic: zigbee2mqtt-2/, id: m4x9a1, name: Büro}\n"

func TestNetworksDefault(t *testing.T) {
	for yaml, want := range map[string]string{
		"mode: mqtt\n": "zigbee2mqtt",
		"mqtt:\n  zigbee_base_topic: haus/z2m/\n": "haus/z2m",
	} {
		cfg, err := load(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		n := cfg.Networks()
		if len(n) != 1 || n[0].BaseTopic != want || n[0].UpstreamBase() != want || cfg.NetworksConfigured() {
			t.Errorf("%q: %+v", yaml, n)
		}
	}
}

func TestNetworksConfigured(t *testing.T) {
	cfg, err := load(t, "mqtt:\n"+twoNets+"routes:\n  - name: alle\n  - {name: eins, base_topic: zigbee2mqtt-2}\n")
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Networks()
	if len(n) != 2 || n[1].BaseTopic != "zigbee2mqtt-2" || n[1].UpstreamBase() != "zigbee2mqtt@m4x9a1" {
		t.Errorf("Netze %+v", n)
	}
	if cfg.Routes[0].BaseTopic != "" || cfg.Routes[1].BaseTopic != "zigbee2mqtt-2" {
		t.Errorf("Routen %q, %q", cfg.Routes[0].BaseTopic, cfg.Routes[1].BaseTopic)
	}
}

func TestValidateNetworks(t *testing.T) {
	nets := func(list string) string { return "mqtt:\n  zigbee_networks: [" + list + "]\n" }
	tests := []struct{ name, yaml, wantErr string }{
		{"erstes ohne Kennung", nets("{base_topic: a}, {base_topic: b, id: abcd}"), ""},
		{"ein Netz über HTTP", "mode: http\n" + nets("{base_topic: a, id: abcd}"), ""},
		{"zweites ohne Kennung", nets("{base_topic: a, id: abcd}, {base_topic: b}"), "id fehlt"},
		{"Kennung mit Schrägstrich", nets("{base_topic: a, id: ab/cd}"), "4 bis 16"},
		{"Kennung doppelt", nets("{base_topic: a, id: abcd}, {base_topic: b, id: abcd}"), "gibt es schon"},
		{"Topic doppelt", nets("{base_topic: a, id: abcd}, {base_topic: a, id: abce}"), "überschneidet"},
		{"Topic verschachtelt", nets("{base_topic: a, id: abcd}, {base_topic: a/b, id: abce}"), "überschneidet"},
		{"Topic leer", nets("{id: abcd}"), "ist leer"},
		{"Topic mit Platzhalter", nets("{base_topic: 'a/+', id: abcd}"), "ist leer oder"},
		{"Name zu lang", nets("{base_topic: a, id: abcd, name: " + strings.Repeat("ä", 61) + "}"), "länger"},
		{"zwei über HTTP", "mode: http\nmqtt:\n" + twoNets, "mode mqtt"},
		{"Route über HTTP", "mqtt:\n" + twoNets + "routes: [{name: r, mode: http}]\n", "routes[r]: mode http"},
		{"Route mit fremdem Topic", "mqtt:\n" + twoNets + "routes: [{name: r, base_topic: z}]\n", "steht nicht in"},
		{"beide Einstellungen", "mqtt:\n  zigbee_base_topic: a\n" + twoNets, "schließen sich aus"},
		{"mit Umschreiben", "mqtt:\n  topic_rewrite: {match_prefix: a, replace_with: b}\n" + twoNets, "schließen sich aus"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := load(t, tt.yaml)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("Fehler = %v, soll %q enthalten", err, tt.wantErr)
			}
		})
	}
}
