package devices

import (
	"slices"
	"time"
)

// Ursache einer Lücke. Nur CauseDevice sagt etwas über das Gerät; ein Stromausfall am Standort
// darf ihm nicht angelastet werden.
const (
	CauseDevice = "device" // nichts anderes bekannt
	CauseProxy  = "proxy"  // der Proxy lief nicht
	CauseBridge = "bridge" // zigbee2mqtt war offline (Prozess oder Funk-Stick)
	CauseShared = "shared" // mehrere Geräte schwiegen zugleich, z. B. fehlte ein Repeater
)

const (
	keepGaps    = 5           // längste Lücken je Gerät und Art
	minGap      = time.Minute // kürzere Pausen sind keine Lücke
	minSamples  = 3           // ab so vielen Abständen gibt es eine Aussage zum Takt
	sharedCount = 2           // so viele andere müssen zugleich schweigen
)

// steps sind die Obergrenzen der Zeitklassen für die Abstände; darüber liegt eine letzte Klasse.
// Feste Klassen statt einzelner Werte: gleich wenig Speicher bei jedem Gerät.
var steps = []time.Duration{
	10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute,
	15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour,
	12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour,
}

// Gap ist eine Zeit ohne Meldung.
type Gap struct {
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	Cause string    `json:"cause" enums:"device,proxy,bridge,shared" example:"device"`
	// LinkQuality ist der Empfang der letzten Meldung davor: Ein schlechter Platz ist kein
	// schlechtes Gerät.
	LinkQuality *float64 `json:"linkquality,omitempty"`
}

func (g Gap) length() time.Duration { return g.To.Sub(g.From) }

// overlap ist die gemeinsame Zeit zweier Lücken.
func (g Gap) overlap(o Gap) time.Duration {
	from, to := g.From, g.To
	if o.From.After(from) {
		from = o.From
	}
	if o.To.Before(to) {
		to = o.To
	}
	return max(to.Sub(from), 0)
}

// rhythm ist der gespeicherte Takt eines Geräts.
type rhythm struct {
	Since   time.Time `json:"since"` // Beginn der Beobachtung
	Last    time.Time `json:"last"`
	Quality *float64  `json:"quality,omitempty"` // Empfang der letzten Meldung
	Counts  []int64   `json:"counts"`            // Abstände je Zeitklasse, ohne fremde Ausfälle
	Gaps    []Gap     `json:"gaps,omitempty"`    // CauseDevice, längste zuerst
	Outages []Gap     `json:"outages,omitempty"` // andere Ursachen, längste zuerst
}

// Rhythm sagt, wie regelmäßig ein Gerät sendet.
type Rhythm struct {
	Since time.Time `json:"since"`
	// TypicalS: Die Hälfte der Abstände ist höchstens so lang; 0 = noch zu wenige Meldungen.
	TypicalS int64 `json:"typical_s" example:"30"`
	// UsualMaxS: 95 % der Abstände sind höchstens so lang; 0 = noch zu wenige Meldungen.
	UsualMaxS int64 `json:"usual_max_s" example:"60"`
	// Gaps: die längsten Lücken, für die nur das Gerät als Ursache bleibt.
	Gaps []Gap `json:"gaps"`
	// Outages: die längsten Lücken durch Ausfälle von Proxy, zigbee2mqtt oder Umgebung.
	Outages []Gap `json:"outages"`
}

func (r *rhythm) info() *Rhythm {
	return &Rhythm{Since: r.Since, TypicalS: int64(r.quantile(0.5).Seconds()), UsualMaxS: int64(r.quantile(0.95).Seconds()),
		Gaps: append([]Gap{}, r.Gaps...), Outages: append([]Gap{}, r.Outages...)}
}

// quantile ist die Obergrenze der Zeitklasse, unter der der Anteil q der Abstände liegt.
func (r *rhythm) quantile(q float64) time.Duration {
	var total, sum int64
	for _, n := range r.Counts {
		total += n
	}
	if total < minSamples {
		return 0
	}
	for i, n := range r.Counts {
		sum += n
		if float64(sum) >= q*float64(total) {
			return steps[min(i, len(steps)-1)]
		}
	}
	return steps[len(steps)-1]
}

// add verbucht die Zeit bis zur Meldung at; cause urteilt über eine Lücke.
func (r *rhythm) add(at time.Time, quality *float64, cause func(Gap) string) {
	if r.Since.IsZero() {
		r.Since, r.Counts = at, make([]int64, len(steps)+1)
	} else {
		if !at.After(r.Last) {
			return // dieselbe Meldung noch einmal, z. B. gespeicherte Werte beim Start
		}
		r.close(Gap{From: r.Last, To: at, Cause: CauseDevice, LinkQuality: r.Quality}, cause)
	}
	r.Last = at
	if quality != nil {
		r.Quality = quality
	}
}

func (r *rhythm) close(g Gap, cause func(Gap) string) {
	if g.length() >= minGap {
		g.Cause = cause(g)
	}
	if g.Cause != CauseDevice {
		r.Outages = longest(append(r.Outages, g))
		return
	}
	i, _ := slices.BinarySearch(steps, g.length())
	r.Counts[i]++
	if g.length() >= minGap {
		r.Gaps = longest(append(r.Gaps, g))
	}
}

func longest(list []Gap) []Gap {
	slices.SortStableFunc(list, func(a, b Gap) int { return int((b.length() - a.length()) / time.Millisecond) })
	return list[:min(len(list), keepGaps)]
}

// silentDuring: Schwieg das Gerät in dieser Zeit, obwohl es sonst öfter sendet?
func (r *rhythm) silentDuring(g Gap) bool {
	if usual := r.quantile(0.95); usual == 0 || 2*usual > g.length() {
		return false // Pausen dieser Länge sind bei ihm normal
	}
	if r.Last.Before(g.From.Add(g.length() / 2)) {
		return true // schweigt noch
	}
	covers := func(o Gap) bool { return 2*g.overlap(o) >= g.length() }
	return slices.ContainsFunc(r.Gaps, covers) || slices.ContainsFunc(r.Outages, covers)
}
