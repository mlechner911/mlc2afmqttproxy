package devices

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const fourDevices = `[
 {"ieee_address":"0xa","friendly_name":"a"},{"ieee_address":"0xb","friendly_name":"b"},
 {"ieee_address":"0xc","friendly_name":"c"},{"ieee_address":"0xd","friendly_name":"d"}]`

type site struct {
	*testing.T
	tr *Tracker
	at time.Time
}

func newSite(t *testing.T) *site {
	s := &site{T: t, tr: New(""), at: now}
	s.tr.Observe("zigbee2mqtt/bridge/devices", []byte(fourDevices), now)
	return s
}

// send lässt die Geräte n-mal im Abstand every senden.
func (s *site) send(n int, every time.Duration, names ...string) {
	for range n {
		s.at = s.at.Add(every)
		for _, name := range names {
			s.tr.Observe("zigbee2mqtt/"+name, []byte(`{"linkquality":90}`), s.at)
		}
	}
}

func (s *site) device(name string) Device {
	s.Helper()
	for _, d := range s.tr.List() {
		if d.Name == name {
			return d
		}
	}
	s.Fatalf("%s fehlt", name)
	return Device{}
}

// expect prüft Zahl der eigenen Lücken und der fremden Ausfälle und die Ursache des längsten.
func (s *site) expect(name string, gaps, outages int, cause string) {
	s.Helper()
	r := s.device(name).Rhythm
	if len(r.Gaps) != gaps || len(r.Outages) != outages || outages > 0 && r.Outages[0].Cause != cause {
		s.Errorf("%s: Lücken %v, Ausfälle %v; erwartet %d und %d (%s)", name, r.Gaps, r.Outages, gaps, outages, cause)
	}
}

func TestDeviceGap(t *testing.T) {
	s := newSite(t)
	s.send(21, 30*time.Second, "a", "b", "c", "d")
	s.send(20, 30*time.Second, "b", "c", "d") // nur a schweigt
	s.send(1, 30*time.Second, "a", "b", "c", "d")
	s.expect("a", 1, 0, "")
	s.expect("b", 0, 0, "")
	r := s.device("a").Rhythm
	if g := r.Gaps[0]; g.length() != 630*time.Second || g.Cause != CauseDevice || g.LinkQuality == nil || *g.LinkQuality != 90 {
		t.Errorf("Lücke = %+v", g)
	}
	if r.TypicalS != 30 || r.UsualMaxS != 30 {
		t.Errorf("Takt = %d / %d s, erwartet 30 / 30", r.TypicalS, r.UsualMaxS)
	}
}

func TestSharedGap(t *testing.T) {
	s := newSite(t)
	s.send(21, 30*time.Second, "a", "b", "c", "d")
	s.send(20, 30*time.Second, "d") // a, b und c hängen am selben Repeater
	s.send(1, 30*time.Second, "a", "b", "c", "d")
	for _, name := range []string{"a", "b", "c"} { // auch das letzte, wenn die anderen schon wieder da sind
		s.expect(name, 0, 1, CauseShared)
	}
	s.expect("d", 0, 0, "")
}

func TestBridgeOutage(t *testing.T) {
	s := newSite(t)
	s.send(21, 30*time.Second, "a")
	s.tr.Observe("zigbee2mqtt/bridge/state", []byte(`{"state":"offline"}`), s.at)
	s.at = s.at.Add(10 * time.Minute)
	s.tr.Observe("zigbee2mqtt/bridge/state", []byte(`online`), s.at)
	s.send(1, 10*time.Second, "a") // gespeicherter Wert beim Start: keine Meldung
	s.send(1, 40*time.Second, "a")
	s.expect("a", 0, 1, CauseBridge)
	if got := s.device("a").Rhythm.Outages[0].length(); got != 650*time.Second {
		t.Errorf("Ausfall %v, erwartet 10m50s", got)
	}
}

// Ein kurzer Ausfall verschluckt die eine fällige Meldung eines Geräts, das stündlich sendet —
// eine viel längere Lücke entschuldigt er nicht.
func TestShortOutage(t *testing.T) {
	for silence, gaps := range map[time.Duration]int{2 * time.Hour: 0, 9 * time.Hour: 1} {
		s := newSite(t)
		s.send(5, time.Hour, "a")
		s.tr.Observe("zigbee2mqtt/bridge/state", []byte(`offline`), s.at.Add(59*time.Minute))
		s.tr.Observe("zigbee2mqtt/bridge/state", []byte(`online`), s.at.Add(61*time.Minute))
		before := len(s.device("a").Rhythm.Gaps)
		s.send(1, silence, "a")
		if got := len(s.device("a").Rhythm.Gaps) - before; got != gaps {
			t.Errorf("Lücke von %v: %d dem Gerät angelastet, erwartet %d", silence, got, gaps)
		}
	}
}

func TestRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h", "rhythms.json")
	s := newSite(t)
	s.send(21, 30*time.Second, "a")
	if err := s.tr.SaveRhythms(path, s.at); err != nil {
		t.Fatal(err)
	}
	s.at = s.at.Add(time.Hour) // Stromausfall
	s.tr = New("")
	if err := s.tr.LoadRhythms(path, s.at); err != nil {
		t.Fatal(err)
	}
	s.tr.Observe("zigbee2mqtt/bridge/devices", []byte(fourDevices), s.at)
	s.send(1, 40*time.Second, "a")
	s.expect("a", 0, 1, CauseProxy)
	if r := s.device("a").Rhythm; r.TypicalS != 30 || !r.Since.Equal(now.Add(30*time.Second)) {
		t.Errorf("Takt nach dem Neustart = %+v", r)
	}
}

func TestLastSeen(t *testing.T) {
	s := newSite(t)
	heard := now.Add(time.Second)
	for i, last := range []string{`"` + heard.Format(time.RFC3339Nano) + `"`, fmt.Sprint(heard.UnixMilli())} {
		// Dieselbe Funkmeldung, später noch einmal veröffentlicht
		s.tr.Observe("zigbee2mqtt/a", []byte(`{"last_seen":`+last+`}`), now.Add(time.Duration(i+1)*time.Hour))
	}
	if d := s.device("a"); !d.LastSeen.Equal(heard) || len(d.Rhythm.Gaps) != 0 {
		t.Errorf("zuletzt gehört %v, Lücken %v", d.LastSeen, d.Rhythm.Gaps)
	}
	s.tr.Observe("zigbee2mqtt/b", []byte(`{"last_seen":"2099-01-01T00:00:00Z"}`), now)
	if d := s.device("b"); !d.LastSeen.Equal(now) {
		t.Errorf("Zeit in der Zukunft übernommen: %v", d.LastSeen)
	}
}

// Ein Taster schweigt, wenn niemand drückt; gemessen wird an dem, was er von selbst schickt.
func TestPresses(t *testing.T) {
	s := newSite(t)
	press := func(after time.Duration) {
		s.at = s.at.Add(after)
		s.tr.Observe("zigbee2mqtt/a", []byte(`{"action":"single","battery":100}`), s.at)
		s.tr.Observe("zigbee2mqtt/a", []byte(`{"battery":100}`), s.at.Add(250*time.Millisecond))
	}
	press(time.Hour)
	for range 4 {
		s.send(1, 4*time.Hour, "a")
		press(time.Hour)
	}
	own := s.device("a").OwnRhythm
	if own == nil || len(own.Gaps) != 3 || own.Gaps[0].length() != 5*time.Hour {
		t.Fatalf("von selbst = %+v, erwartet drei Abstände von 5 h", own)
	}
	s.send(3, time.Minute, "b")
	if s.device("b").OwnRhythm != nil {
		t.Error("b sendet keine Tastendrücke")
	}
}

func TestKeepsLongest(t *testing.T) {
	s := newSite(t)
	for i := range 9 {
		s.send(1, time.Duration(i+1)*time.Minute, "a")
	}
	g := s.device("a").Rhythm.Gaps
	if len(g) != keepGaps || g[0].length() != 9*time.Minute || g[4].length() != 5*time.Minute {
		t.Errorf("Lücken = %v", g)
	}
	s.tr.Observe("zigbee2mqtt/bridge/devices", []byte(`[{"ieee_address":"0xb","friendly_name":"b"}]`), s.at)
	if len(s.tr.rhythms.All) != 0 {
		t.Error("abgemeldetes Gerät noch gespeichert")
	}
}

func TestDamagedRhythms(t *testing.T) {
	for _, content := range []string{`{`, `{"all":null}`, `{"all":{"x":null}}`, `{"all":{"x":{"since":"2026-01-01T00:00:00Z","counts":[1]}}}`} {
		path := filepath.Join(t.TempDir(), "rhythms.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		tr := New("")
		if tr.LoadRhythms(path, now) == nil {
			t.Errorf("%s angenommen", content)
		}
		tr.Observe("zigbee2mqtt/x", []byte(`{}`), now) // läuft weiter
		if _, err := os.Stat(path + ".broken"); err != nil {
			t.Errorf("%s nicht beiseitegelegt", content)
		}
	}
}
