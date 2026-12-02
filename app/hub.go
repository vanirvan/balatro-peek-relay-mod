package main

import (
	"encoding/json"
	"sync"

	"app/analyzer"
)

// HubEvent represents a broadcast payload emitted to remote SSE subscribers.
type HubEvent struct {
	Type string
	Data []byte
}

// StateHub caches the latest game state and seed predictions and broadcasts
// updates to subscribed remote clients without duplicating file reads or seed runs.
type StateHub struct {
	mu          sync.RWMutex
	latestState *LiveState
	latestPred  *analyzer.PredictionResult
	stateJSON   []byte
	predJSON    []byte
	nextSubID   uint64
	subs        map[uint64]chan HubEvent
}

// NewStateHub constructs an initialized StateHub.
func NewStateHub() *StateHub {
	return &StateHub{
		subs: make(map[uint64]chan HubEvent),
	}
}

// UpdateState stores a new LiveState snapshot and notifies all active subscribers.
func (h *StateHub) UpdateState(state *LiveState) {
	if state == nil {
		return
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return
	}

	h.mu.Lock()
	h.latestState = state
	h.stateJSON = raw
	h.broadcastLocked(HubEvent{Type: "state", Data: raw})
	h.mu.Unlock()
}

// UpdatePrediction stores a new PredictionResult snapshot and notifies subscribers.
func (h *StateHub) UpdatePrediction(pred *analyzer.PredictionResult) {
	if pred == nil {
		return
	}
	raw, err := json.Marshal(pred)
	if err != nil {
		return
	}

	h.mu.Lock()
	h.latestPred = pred
	h.predJSON = raw
	h.broadcastLocked(HubEvent{Type: "prediction", Data: raw})
	h.mu.Unlock()
}

func (h *StateHub) broadcastLocked(ev HubEvent) {
	for _, ch := range h.subs {
		select {
		case ch <- ev:
		default:
			// Drop one older buffered event when a client lags so latest state gets through.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

// LatestState returns the most recently cached LiveState, or nil before first update.
func (h *StateHub) LatestState() *LiveState {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.latestState
}

// Snapshot returns copies of the latest serialized state and prediction JSON payloads.
func (h *StateHub) Snapshot() (stateJSON []byte, predJSON []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.stateJSON) > 0 {
		stateJSON = append([]byte(nil), h.stateJSON...)
	}
	if len(h.predJSON) > 0 {
		predJSON = append([]byte(nil), h.predJSON...)
	}
	return stateJSON, predJSON
}

// Subscribe registers a remote listener channel and returns an idempotent unsubscribe func.
func (h *StateHub) Subscribe() (<-chan HubEvent, func()) {
	ch := make(chan HubEvent, 16)

	h.mu.Lock()
	id := h.nextSubID
	h.nextSubID++
	h.subs[id] = ch
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			if c, ok := h.subs[id]; ok {
				delete(h.subs, id)
				close(c)
			}
			h.mu.Unlock()
		})
	}
	return ch, unsub
}

// SubscriberCount reports how many remote SSE listeners are currently connected.
func (h *StateHub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}
