package bus

import (
	"encoding/json"
	"sync"
	"time"

	"agu/internal/domain"
)

// Envelope is what live clients receive: persisted events plus ephemeral deltas.
type Envelope struct {
	ProjectID string          `json:"projectId"`
	Seq       int64           `json:"seq"`
	Type      string          `json:"type"`
	ThreadID  string          `json:"threadId,omitempty"`
	TurnID    string          `json:"turnId,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	At        time.Time       `json:"at"`
	Ephemeral bool            `json:"ephemeral,omitempty"`
}

func FromEvent(e domain.Event) Envelope {
	return Envelope{
		ProjectID: e.ProjectID,
		Seq:       e.Seq,
		Type:      e.Type,
		ThreadID:  e.ThreadID,
		TurnID:    e.TurnID,
		Payload:   json.RawMessage(e.Payload),
		At:        e.At,
	}
}

type Hub struct {
	mu   sync.RWMutex
	subs map[string]map[chan Envelope]struct{}
}

func New() *Hub {
	return &Hub{subs: map[string]map[chan Envelope]struct{}{}}
}

func (h *Hub) Subscribe(projectID string) (<-chan Envelope, func()) {
	ch := make(chan Envelope, 256)
	h.mu.Lock()
	if h.subs[projectID] == nil {
		h.subs[projectID] = map[chan Envelope]struct{}{}
	}
	h.subs[projectID][ch] = struct{}{}
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		if set, ok := h.subs[projectID]; ok {
			if _, exists := set[ch]; exists {
				delete(set, ch)
				close(ch)
			}
			if len(set) == 0 {
				delete(h.subs, projectID)
			}
		}
		h.mu.Unlock()
	}
	return ch, cancel
}

// Publish never blocks: a slow client resumes from its sequence cursor.
func (h *Hub) Publish(e Envelope) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs[e.ProjectID] {
		select {
		case ch <- e:
		default:
		}
	}
}
