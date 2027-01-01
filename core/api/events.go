package api

import (
	"encoding/json"
	"sync"
)

// Event is one WebSocket push message.
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// EventHub fan-outs events to connected WebSocket clients.
type EventHub struct {
	mu      sync.RWMutex
	clients map[chan []byte]struct{}
}

// NewEventHub creates an empty hub.
func NewEventHub() *EventHub {
	return &EventHub{clients: map[chan []byte]struct{}{}}
}

// Subscribe registers a new client channel.
func (h *EventHub) Subscribe() chan []byte {
	ch := make(chan []byte, 64)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

// Unsubscribe removes a client channel.
func (h *EventHub) Unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
}

// Publish marshals and sends an event to all clients, dropping messages for
// slow consumers instead of blocking the caller.
func (h *EventHub) Publish(typ string, data any) {
	payload, err := json.Marshal(Event{Type: typ, Data: data})
	if err != nil {
		return
	}
	h.mu.RLock()
	for ch := range h.clients {
		select {
		case ch <- payload:
		default:
		}
	}
	h.mu.RUnlock()
}

// ClientCount returns the number of connected WebSocket clients.
func (h *EventHub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}
