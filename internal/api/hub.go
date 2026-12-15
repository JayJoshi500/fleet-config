package api

import "sync"

// Hub lets long-polling readers wait for a device's config to change.
// Subscribe returns a channel that is closed on the next Notify for that
// device. Callers must Subscribe BEFORE reading the current version, so a
// change between the read and the wait is never missed.
//
// This is in-process state: it works with one API replica. With several, the
// notification would have to travel through the database (e.g. Postgres
// LISTEN/NOTIFY). Polling remains the correctness fallback either way.
type Hub struct {
	mu    sync.Mutex
	chans map[int64]chan struct{}
	done  chan struct{}
	once  sync.Once
}

func NewHub() *Hub {
	return &Hub{chans: map[int64]chan struct{}{}, done: make(chan struct{})}
}

func (h *Hub) Subscribe(deviceID int64) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch, ok := h.chans[deviceID]
	if !ok {
		ch = make(chan struct{})
		h.chans[deviceID] = ch
	}
	return ch
}

func (h *Hub) Notify(deviceID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ch, ok := h.chans[deviceID]; ok {
		close(ch)
		delete(h.chans, deviceID)
	}
}

// Done is closed when the server is shutting down so waiters return promptly.
func (h *Hub) Done() <-chan struct{} { return h.done }
func (h *Hub) Close()                { h.once.Do(func() { close(h.done) }) }
