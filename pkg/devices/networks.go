package devices

import (
	"errors"
	"path/filepath"
	"strings"
	"time"
)

// Network beschreibt ein Zigbee-Netz für die Gerätestatistik.
type Network struct {
	Base string // Basis-Topic von zigbee2mqtt (leer = DefaultBaseTopic)
	ID   string // Kennung; leer = das eine Netz ohne Kennung
	Name string
}

// Networks beobachtet die Geräte mehrerer Zigbee-Netze, jedes mit eigener Liste: Gleiche Namen in
// zwei Netzen sind zwei Geräte.
type Networks struct{ list []netTracker }

type netTracker struct {
	*Tracker
	net   Network
	first bool // führt die Dateien und den Verlauf aus der Zeit mit nur einem Netz fort
}

// NewNetworks legt je Netz einen Tracker an.
func NewNetworks(nets ...Network) *Networks {
	n := &Networks{}
	for i, net := range nets {
		if net.Base == "" {
			net.Base = DefaultBaseTopic
		}
		n.list = append(n.list, netTracker{Tracker: New(net.Base), net: net, first: i == 0})
	}
	return n
}

// Observe gibt eine empfangene Nachricht an das Netz, zu dem sie gehört.
func (n *Networks) Observe(topic string, payload []byte, at time.Time) {
	for _, t := range n.list {
		t.Observe(topic, payload, at)
	}
}

// ByIEEE sucht ein Gerät in allen Netzen. Steht es in mehreren (in ein anderes Netz umgezogen und im
// alten nicht entfernt), zählt das Netz, in dem es erreichbar ist und zuletzt gehört wurde.
func (n *Networks) ByIEEE(ieee string) (Device, bool) { return n.find("", ieee) }

// In liefert die Suche wie ByIEEE, beschränkt auf das Netz mit dem Basis-Topic base (leer = alle).
func (n *Networks) In(base string) func(ieee string) (Device, bool) {
	return func(ieee string) (Device, bool) { return n.find(base, ieee) }
}

func (n *Networks) find(base, ieee string) (best Device, ok bool) {
	bestUp := false
	for _, t := range n.list {
		if base != "" && base != t.net.Base {
			continue
		}
		d, found := t.ByIEEE(ieee)
		if !found {
			continue
		}
		up := d.Availability != "offline" && !t.bridgeOffline()
		if !ok || up && !bestUp || up == bestUp && d.LastSeen.After(best.LastSeen) {
			best, bestUp, ok = t.mark(d), up, true
		}
	}
	return best, ok
}

// List liefert die Geräte aller Netze, ohne die Koordinatoren.
func (n *Networks) List() []Device {
	out := []Device{}
	for _, t := range n.list {
		for _, d := range t.List() {
			out = append(out, t.mark(d))
		}
	}
	return out
}

// Drain liefert die Nachrichten je Gerät seit dem letzten Aufruf, unter dem Schlüssel des Verlaufs
// (Device.HistoryKey).
func (n *Networks) Drain() map[string]int64 {
	out := map[string]int64{}
	for _, t := range n.list {
		for name, count := range t.Drain() {
			d := t.mark(Device{Name: name})
			out[d.HistoryKey()] += count
		}
	}
	return out
}

// Load liest den gespeicherten Stand aller Netze aus dir.
func (n *Networks) Load(dir string, now time.Time) error {
	var errs []error
	for _, t := range n.list {
		errs = append(errs, t.Load(t.file(dir, "devices")), t.LoadRhythms(t.file(dir, "rhythms"), now))
	}
	return errors.Join(errs...)
}

// Save schreibt den Stand aller Netze nach dir.
func (n *Networks) Save(dir string, now time.Time) error {
	var errs []error
	for _, t := range n.list {
		errs = append(errs, t.Save(t.file(dir, "devices")), t.SaveRhythms(t.file(dir, "rhythms"), now))
	}
	return errors.Join(errs...)
}

func (t netTracker) file(dir, name string) string {
	if !t.first {
		name += "-" + t.net.ID
	}
	return filepath.Join(dir, name+".json")
}

// mark trägt das Netz in die Kopie eines Geräts ein.
func (t netTracker) mark(d Device) Device {
	d.Base, d.Network, d.NetworkName = strings.TrimSuffix(t.net.Base, "/"), t.net.ID, t.net.Name
	if !t.first {
		d.Key = d.Name + "@" + t.net.ID
	}
	return d
}

// bridgeOffline meldet, ob zigbee2mqtt dieses Netzes sich abgemeldet hat.
func (t *Tracker) bridgeOffline() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.rhythms.bridgeDown.IsZero()
}

// HistoryKey ist der Schlüssel des Geräts im Verlauf.
func (d Device) HistoryKey() string {
	if d.Key != "" {
		return d.Key
	}
	return d.Name
}
