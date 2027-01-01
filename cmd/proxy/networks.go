package main

import (
	"log"

	"mlc2afmqttproxy/pkg/broker"
	"mlc2afmqttproxy/pkg/config"
	"mlc2afmqttproxy/pkg/svcmon"
)

// zigbeeBases sind die Basis-Topics der Zigbee-Netze, mindestens eines.
func zigbeeBases(cfg *config.Config) []string {
	nets := cfg.Networks()
	bases := make([]string, 0, len(nets))
	for _, n := range nets {
		bases = append(bases, n.BaseTopic)
	}
	return bases
}

// logNetworks nennt beim Start die eingetragenen Netze und ob der Filter ihre Werte durchlässt: Ein
// Netz, das in allowed_prefixes fehlt, bleibt auf dem Gerät.
func logNetworks(cfg *config.Config) {
	if !cfg.NetworksConfigured() {
		return
	}
	for _, n := range cfg.Networks() {
		target := "am Upstream " + n.UpstreamBase() + "/…"
		if !broker.Forwarded(cfg.MQTT.Filter, n.BaseTopic) {
			target = "nur lokal, mqtt.filter lässt es nicht durch"
		}
		log.Printf("[Netz %s] %q: %s/… (%s)", n.ID, n.Name, n.BaseTopic, target)
	}
}

// networkStates liefert den Zustand je Netz für den Heartbeat; nil, wenn keine eingetragen sind.
func networkStates(cfg *config.Config) func() []svcmon.NetworkState {
	if !cfg.NetworksConfigured() {
		return nil
	}
	return func() []svcmon.NetworkState {
		out := make([]svcmon.NetworkState, 0, len(cfg.Networks()))
		for _, n := range cfg.Networks() {
			st := svcmon.NetworkState{ID: n.ID, Name: n.Name}
			if online, known, at := broker.BridgeState(n.BaseTopic); known {
				age := int64(ageSeconds(at))
				st.Online, st.StateAgeS = &online, &age
			}
			out = append(out, st)
		}
		return out
	}
}
