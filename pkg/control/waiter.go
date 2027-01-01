package control

import (
	"encoding/json"
	"sync"
)

// Waiters warten auf die Zustandsmeldung eines Geräts nach einem Befehl. Gefüttert werden sie mit
// jeder Meldung <base>/<gerät> — vom eigenen Broker (Direktbetrieb) oder vom z2m-Broker.
type Waiters struct {
	mu      sync.Mutex
	byTopic map[string][]*waiter // <base>/<gerät> → offene Wartende
}

type waiter struct {
	want  map[string]any
	done  chan map[string]any // erhält den gemeldeten Zustand, sobald er passt
	last  map[string]any      // zuletzt gemeldeter Zustand (auch wenn er nicht passte)
	fired bool
}

// NewWaiters legt die Warteliste an.
func NewWaiters() *Waiters {
	return &Waiters{byTopic: map[string][]*waiter{}}
}

// Add meldet einen Wartenden für das Gerät mit dem Topic topic (<base>/<gerät>) an. done liefert den
// Zustand, sobald eine Meldung die gewünschten Felder trägt; cancel räumt ab (Timeout) und liefert den letzten Zustand.
func (w *Waiters) Add(topic string, want map[string]any) (done <-chan map[string]any, cancel func() map[string]any) {
	wt := &waiter{want: want, done: make(chan map[string]any, 1)}
	w.mu.Lock()
	w.byTopic[topic] = append(w.byTopic[topic], wt)
	w.mu.Unlock()
	return wt.done, func() map[string]any {
		w.mu.Lock()
		defer w.mu.Unlock()
		list := w.byTopic[topic]
		for i, x := range list {
			if x == wt {
				w.byTopic[topic] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(w.byTopic[topic]) == 0 {
			delete(w.byTopic, topic)
		}
		return wt.last
	}
}

// Observe verarbeitet eine Meldung vom Broker (Signatur wie broker.Observer, ohne Zeit).
func (w *Waiters) Observe(topic string, payload []byte) {
	w.mu.Lock()
	list := w.byTopic[topic]
	w.mu.Unlock()
	if len(list) == 0 {
		return
	}
	var state map[string]any
	if json.Unmarshal(payload, &state) != nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, wt := range w.byTopic[topic] {
		wt.last = state
		if !wt.fired && Matches(wt.want, state) {
			wt.fired = true
			wt.done <- state
		}
	}
}
