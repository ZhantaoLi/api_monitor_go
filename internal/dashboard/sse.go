package dashboard

import (
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

const defaultMaxSSESubscribers = 256

type SSEBus struct {
	mu             sync.Mutex
	subscribers    map[chan string]struct{}
	closed         bool
	maxSubscribers int
}

func NewSSEBus() *SSEBus {
	return &SSEBus{
		subscribers:    make(map[chan string]struct{}),
		maxSubscribers: defaultMaxSSESubscribers,
	}
}

func (b *SSEBus) subscribe() (chan string, bool) {
	ch := make(chan string, 64)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		close(ch)
		return ch, true
	}
	limit := b.maxSubscribers
	if limit <= 0 {
		limit = defaultMaxSSESubscribers
	}
	if len(b.subscribers) >= limit {
		b.mu.Unlock()
		return nil, false
	}
	b.subscribers[ch] = struct{}{}
	b.mu.Unlock()
	return ch, true
}

func (b *SSEBus) unsubscribe(ch chan string) {
	b.mu.Lock()
	delete(b.subscribers, ch)
	b.mu.Unlock()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		default:
			return
		}
	}
}

func (b *SSEBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for ch := range b.subscribers {
		close(ch)
		delete(b.subscribers, ch)
	}
}

func (b *SSEBus) Publish(event, data string) {
	msg := fmt.Sprintf("event: %s\ndata: %s\n\n", event, data)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	for ch := range b.subscribers {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (b *SSEBus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	ch, accepted := b.subscribe()
	if !accepted {
		http.Error(w, "too many concurrent event streams", http.StatusServiceUnavailable)
		return
	}
	defer b.unsubscribe(ch)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	if _, err := fmt.Fprint(w, "event: connected\ndata: ok\n\n"); err != nil {
		log.Printf("[sse] initial write failed: %v", err)
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(30 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if _, err := fmt.Fprint(w, msg); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
