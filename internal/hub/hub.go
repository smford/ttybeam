package hub

import (
	"sync"
	"sync/atomic"
)

// DefaultBufferSize is the default ring buffer capacity (512 KB).
const DefaultBufferSize = 512 * 1024

// DefaultSubscriberBuffer is the default channel capacity per subscriber.
const DefaultSubscriberBuffer = 512

// MessageType distinguishes PTY output chunks from terminal resize events.
type MessageType uint8

const (
	MsgOutput MessageType = iota
	MsgResize
)

// Message is a single event fanned out to connected viewers.
type Message struct {
	Type MessageType
	Data []byte
	Cols int
	Rows int
}

// Subscriber receives messages from the Hub until unsubscribed or evicted.
type Subscriber struct {
	ID   uint64
	Ch   chan Message
	hub  *Hub
	once sync.Once
}

// Close unsubscribes this subscriber from the Hub.
func (s *Subscriber) Close() {
	s.hub.Unsubscribe(s.ID)
}

// RingBuffer is a fixed-capacity circular byte buffer.
type RingBuffer struct {
	buf   []byte
	cap   int
	start int
	size  int
}

// NewRingBuffer creates a RingBuffer with the given byte capacity.
func NewRingBuffer(capacity int) *RingBuffer {
	if capacity <= 0 {
		capacity = DefaultBufferSize
	}
	return &RingBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

// Write appends p to the ring buffer, overwriting the oldest bytes on overflow.
func (r *RingBuffer) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	if len(p) >= r.cap {
		copy(r.buf, p[len(p)-r.cap:])
		r.start = 0
		r.size = r.cap
		return
	}

	writePos := (r.start + r.size) % r.cap
	first := r.cap - writePos
	if first >= len(p) {
		copy(r.buf[writePos:], p)
	} else {
		copy(r.buf[writePos:], p[:first])
		copy(r.buf[0:], p[first:])
	}

	newSize := r.size + len(p)
	if newSize > r.cap {
		overflow := newSize - r.cap
		r.start = (r.start + overflow) % r.cap
		r.size = r.cap
	} else {
		r.size = newSize
	}
}

// Bytes returns a contiguous copy of all bytes currently stored in the buffer.
func (r *RingBuffer) Bytes() []byte {
	if r.size == 0 {
		return nil
	}
	out := make([]byte, r.size)
	first := r.cap - r.start
	if first >= r.size {
		copy(out, r.buf[r.start:r.start+r.size])
	} else {
		copy(out, r.buf[r.start:])
		copy(out[first:], r.buf[:r.size-first])
	}
	return out
}

// Hub fans out PTY output and resize events to multiple subscribers without
// ever blocking the producer.
type Hub struct {
	mu          sync.Mutex
	ring        *RingBuffer
	subs        map[uint64]*Subscriber
	nextID      atomic.Uint64
	cols        int
	rows        int
	closed      bool
	evictedCnt  atomic.Uint64
}

// New creates a Hub with the specified ring buffer capacity in bytes.
func New(bufferBytes int) *Hub {
	return &Hub{
		ring: NewRingBuffer(bufferBytes),
		subs: make(map[uint64]*Subscriber),
		cols: 80,
		rows: 24,
	}
}

// Write records PTY output in the ring buffer and broadcasts it to subscribers.
// Slow subscribers whose channels are full are evicted immediately.
func (h *Hub) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	data := make([]byte, len(p))
	copy(data, p)

	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.ring.Write(data)
	h.broadcastLocked(Message{
		Type: MsgOutput,
		Data: data,
	})
}

// Resize updates the current terminal dimensions and broadcasts a resize event.
func (h *Hub) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.cols = cols
	h.rows = rows
	h.broadcastLocked(Message{
		Type: MsgResize,
		Cols: cols,
		Rows: rows,
	})
}

func (h *Hub) broadcastLocked(msg Message) {
	for id, sub := range h.subs {
		select {
		case sub.Ch <- msg:
		default:
			// Slow consumer: evict immediately so PTY loop never blocks.
			delete(h.subs, id)
			sub.once.Do(func() { close(sub.Ch) })
			h.evictedCnt.Add(1)
		}
	}
}

// Subscribe atomically snapshots the ring buffer and current terminal size,
// then registers a new subscriber for subsequent live events.
func (h *Hub) Subscribe(chanBuf int) (sub *Subscriber, snapshot []byte, cols, rows int) {
	if chanBuf <= 0 {
		chanBuf = DefaultSubscriberBuffer
	}
	id := h.nextID.Add(1)
	s := &Subscriber{
		ID:  id,
		Ch:  make(chan Message, chanBuf),
		hub: h,
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	snapshot = h.ring.Bytes()
	cols = h.cols
	rows = h.rows
	if h.closed {
		s.once.Do(func() { close(s.Ch) })
		return s, snapshot, cols, rows
	}
	h.subs[id] = s
	return s, snapshot, cols, rows
}

// Unsubscribe removes a subscriber and closes its channel.
func (h *Hub) Unsubscribe(id uint64) {
	h.mu.Lock()
	sub, ok := h.subs[id]
	if ok {
		delete(h.subs, id)
	}
	h.mu.Unlock()
	if ok {
		sub.once.Do(func() { close(sub.Ch) })
	}
}

// Close shuts down the hub and closes all active subscriber channels.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	subs := make([]*Subscriber, 0, len(h.subs))
	for _, s := range h.subs {
		subs = append(subs, s)
	}
	clear(h.subs)
	h.mu.Unlock()

	for _, s := range subs {
		s.once.Do(func() { close(s.Ch) })
	}
}

// SubscriberCount returns the number of currently active subscribers.
func (h *Hub) SubscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// EvictedCount returns the total number of slow subscribers evicted.
func (h *Hub) EvictedCount() uint64 {
	return h.evictedCnt.Load()
}
