package devices

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	keepOutages = 50               // Ausfälle, an denen Lücken gemessen werden
	restartTime = 30 * time.Second // so lange nach seinem Start schickt zigbee2mqtt gespeicherte Werte
)

// rhythms sind die Takte aller Geräte und die Ausfälle, die keinem Gerät anzulasten sind.
// Geschützt durch Tracker.mu.
type rhythms struct {
	Alive   time.Time `json:"alive"` // letztes Sichern: bis hierhin lief der Proxy
	Outages []Gap     `json:"outages"`
	// All: jede Meldung; Own: ohne Tastendrücke, nur bei Geräten, die welche senden. Schlüssel
	// ist die IEEE-Adresse, sonst der Name.
	All map[string]*rhythm `json:"all"`
	Own map[string]*rhythm `json:"own"`

	bridgeDown time.Time // seit wann zigbee2mqtt offline ist
	bridgeUp   time.Time // seit wann es wieder läuft
}

func newRhythms() rhythms {
	return rhythms{All: map[string]*rhythm{}, Own: map[string]*rhythm{}}
}

func rhythmKey(d *Device) string {
	if d.IEEE != "" {
		return d.IEEE
	}
	return d.Name
}

// report ist das, was eine Meldung über ihren Anlass sagt.
type report struct {
	LastSeen json.RawMessage `json:"last_seen"`
	Action   *string         `json:"action"`
}

func (p report) isPress() bool { return p.Action != nil && *p.Action != "" }

// seen ist die Zeit, zu der zigbee2mqtt das Gerät zuletzt gehört hat (Text nach RFC 3339 oder
// Unix-Millisekunden); ok ist false ohne brauchbare Angabe.
func (p report) seen(at time.Time) (time.Time, bool) {
	var t time.Time
	var ms int64
	if json.Unmarshal(p.LastSeen, &ms) == nil && ms > 0 {
		t = time.UnixMilli(ms)
	} else if json.Unmarshal(p.LastSeen, &t) != nil || t.IsZero() {
		return at, false
	}
	if t.After(at) {
		return at, true // fremde Uhr geht vor
	}
	return t, true
}

// observe verbucht eine Meldung und liefert, wann das Gerät gehört wurde.
func (r *rhythms) observe(d *Device, payload []byte, at time.Time) time.Time {
	var p report
	_ = json.Unmarshal(payload, &p) // kein JSON: eine Meldung ohne Angaben
	seen, ok := p.seen(at)
	if !ok && at.Sub(r.bridgeUp) < restartTime {
		return at // vielleicht nur gespeicherte Werte
	}
	key := rhythmKey(d)
	cause := func(g Gap) string { return r.cause(key, g) }
	all := entry(r.All, key)
	pause := seen.Sub(all.Last)
	all.add(seen, d.LinkQuality, cause)
	if p.isPress() && r.Own[key] == nil {
		r.Own[key] = &rhythm{} // zählt ab der nächsten Meldung von selbst
	}
	// Direkt nach einem Tastendruck folgt eine Meldung ohne ihn; sie kommt nicht von selbst.
	if own := r.Own[key]; own != nil && !p.isPress() && pause >= minGap {
		own.add(seen, d.LinkQuality, cause)
	}
	return seen
}

func entry(m map[string]*rhythm, key string) *rhythm {
	if m[key] == nil {
		m[key] = &rhythm{}
	}
	return m[key]
}

// cause sucht für eine Lücke eine Ursache außerhalb des Geräts.
func (r *rhythms) cause(key string, g Gap) string {
	usual := r.All[key].quantile(0.95)
	for _, o := range r.Outages {
		during := g.overlap(o)
		// Auch ein kurzer Ausfall kann genau die eine fällige Meldung verschluckt haben
		if 2*during >= g.length() || during > 0 && g.length()-during <= 2*usual {
			return o.Cause
		}
	}
	silent := 0
	for k, other := range r.All {
		if k != key && other.silentDuring(g) {
			silent++
		}
	}
	if silent >= sharedCount {
		return CauseShared
	}
	return CauseDevice
}

// setBridge merkt sich, wann zigbee2mqtt offline war.
func (r *rhythms) setBridge(state string, at time.Time) {
	switch {
	case state == "offline" && r.bridgeDown.IsZero():
		r.bridgeDown = at
	case state == "online":
		if !r.bridgeDown.IsZero() {
			r.addOutage(Gap{From: r.bridgeDown, To: at, Cause: CauseBridge})
			r.bridgeDown = time.Time{}
		}
		r.bridgeUp = at
	}
}

func (r *rhythms) addOutage(g Gap) {
	r.Outages = append(r.Outages, g)
	r.Outages = r.Outages[max(0, len(r.Outages)-keepOutages):]
}

// keep vergisst Geräte, die nicht mehr angemeldet sind.
func (r *rhythms) keep(list map[string]*Device) {
	known := map[string]bool{}
	for _, d := range list {
		known[rhythmKey(d)] = true
	}
	for _, m := range []map[string]*rhythm{r.All, r.Own} {
		for k := range m {
			if !known[k] {
				delete(m, k)
			}
		}
	}
}

// valid: Eine von Hand geänderte oder ältere Datei darf den Proxy nicht zum Absturz bringen.
func (r *rhythms) valid() bool {
	for _, m := range []map[string]*rhythm{r.All, r.Own} {
		if m == nil {
			return false
		}
		for _, e := range m {
			if e == nil || !e.Since.IsZero() && len(e.Counts) != len(steps)+1 {
				return false
			}
		}
	}
	return true
}

// LoadRhythms liest die Takte aus path. Die Zeit seit dem letzten Sichern gilt als Ausfall des
// Proxys. Eine fehlende Datei ist kein Fehler.
func (t *Tracker) LoadRhythms(path string, now time.Time) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("takte lesen: %w", err)
	}
	r := newRhythms()
	if err := json.Unmarshal(raw, &r); err != nil || !r.valid() {
		_ = os.Rename(path, path+".broken")
		return fmt.Errorf("takte %s kaputt, beiseitegelegt: %w", path, errors.Join(err, errors.New("ungültiger Inhalt")))
	}
	if !r.Alive.IsZero() && now.After(r.Alive) {
		r.addOutage(Gap{From: r.Alive, To: now, Cause: CauseProxy})
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rhythms = r
	return nil
}

// SaveRhythms schreibt die Takte nach path, immer mit der Zeit: Daran erkennt der nächste Start,
// wie lange der Proxy nicht lief.
func (t *Tracker) SaveRhythms(path string, now time.Time) error {
	t.mu.Lock()
	t.rhythms.Alive = now
	raw, err := json.Marshal(&t.rhythms)
	t.mu.Unlock()
	if err != nil {
		return fmt.Errorf("takte serialisieren: %w", err)
	}
	return writeAtomic(path, raw)
}

// bridgeState liest „online“/„offline“ aus <base>/bridge/state (JSON oder Text).
func bridgeState(payload []byte) string {
	return strings.ToLower(strings.Trim(availability(payload), `"`))
}
