package hub

import (
	"bytes"
	"sync"
	"testing"
)

func TestRingBufferWrapAround(t *testing.T) {
	rb := NewRingBuffer(10)

	rb.Write([]byte("123456"))
	if got := string(rb.Bytes()); got != "123456" {
		t.Fatalf("got %q, want %q", got, "123456")
	}

	// Wrap around past capacity 10: total 12 bytes -> last 10 are "3456abcdef"
	rb.Write([]byte("abcdef"))
	if got := string(rb.Bytes()); got != "3456abcdef" {
		t.Fatalf("got %q, want %q", got, "3456abcdef")
	}

	// Write larger than capacity: keep only last 10 bytes
	rb.Write([]byte("0123456789XYZ"))
	if got := string(rb.Bytes()); got != "3456789XYZ" {
		t.Fatalf("got %q, want %q", got, "3456789XYZ")
	}

	// Write exact capacity
	rb.Write([]byte("ABCDEFGHIJ"))
	if got := string(rb.Bytes()); got != "ABCDEFGHIJ" {
		t.Fatalf("got %q, want %q", got, "ABCDEFGHIJ")
	}
}

func TestSlowConsumerEviction(t *testing.T) {
	h := New(1024)
	defer h.Close()

	// Slow subscriber with tiny buffer that never drains
	slow, _, _, _ := h.Subscribe(2)
	// Fast subscriber
	fast, _, _, _ := h.Subscribe(32)

	var fastBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for msg := range fast.Ch {
			if msg.Type == MsgOutput {
				fastBuf.Write(msg.Data)
			}
		}
	}()

	// Write 10 messages; slow subscriber (cap 2) must be evicted without blocking.
	for i := 0; i < 10; i++ {
		h.Write([]byte("msg"))
	}

	if h.EvictedCount() != 1 {
		t.Fatalf("expected 1 evicted subscriber, got %d", h.EvictedCount())
	}
	if h.SubscriberCount() != 1 {
		t.Fatalf("expected 1 remaining subscriber, got %d", h.SubscriberCount())
	}

	// Slow channel should be closed after draining its 2 buffered items.
	drained := 0
	for range slow.Ch {
		drained++
	}
	if drained != 2 {
		t.Fatalf("expected 2 buffered messages before close, got %d", drained)
	}

	h.Close()
	wg.Wait()

	want := bytes.Repeat([]byte("msg"), 10)
	if !bytes.Equal(fastBuf.Bytes(), want) {
		t.Fatalf("fast subscriber got %q, want %q", fastBuf.String(), string(want))
	}
}

func TestSubscribeSnapshotAndResize(t *testing.T) {
	h := New(64)
	defer h.Close()

	h.Resize(120, 40)
	h.Write([]byte("hello "))

	sub, snap, cols, rows := h.Subscribe(8)
	defer sub.Close()

	if string(snap) != "hello " {
		t.Fatalf("snapshot = %q, want %q", string(snap), "hello ")
	}
	if cols != 120 || rows != 40 {
		t.Fatalf("size = %dx%d, want 120x40", cols, rows)
	}

	h.Write([]byte("world"))
	msg := <-sub.Ch
	if msg.Type != MsgOutput || string(msg.Data) != "world" {
		t.Fatalf("unexpected msg: %+v", msg)
	}
}
