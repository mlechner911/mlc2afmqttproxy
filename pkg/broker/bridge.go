package broker

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"time"
)

// Zustand der zigbee2mqtt-Bridge (T-AFMQ-20261202-02): zigbee2mqtt hält <base>/bridge/state
// retained auf „online“ und hinterlegt „offline“ als letzten Willen — endet der Prozess oder
// hängt der Funk-Stick, sagt der Broker es sofort. Der Proxy leitet bridge/… nicht als
// Messwert weiter (es gehört zum Standort, nicht zu einem Gerät); er merkt sich den Zustand
// hier und meldet ihn im Lebenszeichen (svc_bridge_online).
//
// „Irgendein lokaler Client ist verbunden“ (svc_zigbee_connected) sagt das nicht: Hängt
// zigbee2mqtt an einem anderen Broker und eine Bridge spiegelt herüber, bleibt die Bridge
// verbunden, wenn zigbee2mqtt steht.

type bridgeEntry struct {
	online bool
	at     time.Time // Empfang der jüngsten Zustandsmeldung
}

var bridges = struct {
	mu sync.Mutex
	m  map[string]bridgeEntry // je Basis-Topic
}{m: map[string]bridgeEntry{}}

const bridgeStateSuffix = "/bridge/state"

// parseBridgeState liest beide Formen: Text „online“/„offline“ (zigbee2mqtt bis 1.x mit
// legacy-Einstellung) und JSON {"state":"online"}. Alles andere ist kein Zustand.
func parseBridgeState(payload []byte) (online, ok bool) {
	s := strings.TrimSpace(string(payload))
	if strings.HasPrefix(s, "{") {
		var v struct {
			State string `json:"state"`
		}
		if json.Unmarshal(payload, &v) != nil {
			return false, false
		}
		s = v.State
	}
	switch strings.ToLower(strings.Trim(s, `"`)) {
	case "online":
		return true, true
	case "offline":
		return false, true
	}
	return false, false
}

// noteBridgeState merkt sich den Zustand, wenn topic ein <base>/bridge/state ist.
func noteBridgeState(topic string, payload []byte, now time.Time) {
	base, ok := strings.CutSuffix(topic, bridgeStateSuffix)
	if !ok || base == "" {
		return
	}
	online, ok := parseBridgeState(payload)
	if !ok {
		return
	}
	bridges.mu.Lock()
	bridges.m[base] = bridgeEntry{online: online, at: now}
	bridges.mu.Unlock()
}

// BridgeState liefert den Zustand für das Lebenszeichen, zusammengefasst über die Basis-Topics
// bases (keine = alle gesehenen). known = false, solange noch keine Zustandsmeldung kam (Standort
// ohne zigbee2mqtt, oder kurz nach dem Start) — dann wird nichts gemeldet statt „offline“. Bei
// mehreren Bridges: offline, sobald eine bekannte offline ist. at ist der Empfang der jüngsten
// Meldung.
func BridgeState(bases ...string) (online, known bool, at time.Time) {
	bridges.mu.Lock()
	defer bridges.mu.Unlock()
	online = true
	for base, e := range bridges.m {
		if len(bases) > 0 && !slices.Contains(bases, base) {
			continue
		}
		known = true
		online = online && e.online
		if e.at.After(at) {
			at = e.at
		}
	}
	return online && known, known, at
}

// resetBridgeState leert den Merker (Tests).
func resetBridgeState() {
	bridges.mu.Lock()
	bridges.m = map[string]bridgeEntry{}
	bridges.mu.Unlock()
}
