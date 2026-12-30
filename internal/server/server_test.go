package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/smford/ttybeam/internal/hub"
)

func TestTokenValidation(t *testing.T) {
	h := hub.New(1024)
	defer h.Close()

	srv := New(Config{
		Token: "secret123",
		Hub:   h,
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Healthz is always open
	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz status = %d, want 200", resp.StatusCode)
	}

	// Missing token -> 401
	resp, err = http.Get(ts.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET / without token = %d, want 401", resp.StatusCode)
	}

	// Wrong token -> 401
	resp, err = http.Get(ts.URL + "/?token=wrong")
	if err != nil {
		t.Fatalf("GET /?token=wrong: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET / with wrong token = %d, want 401", resp.StatusCode)
	}

	// Valid query token -> 200
	resp, err = http.Get(ts.URL + "/?token=secret123")
	if err != nil {
		t.Fatalf("GET /?token=secret123: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / with valid token = %d, want 200", resp.StatusCode)
	}

	// WebSocket with Bearer header -> succeeds and receives snapshot
	h.Write([]byte("boot"))
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer secret123"}},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	defer func() { _ = conn.CloseNow() }()

	// First frame is resize JSON, second frame is snapshot "boot"
	typ, data, err := conn.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("expected resize text frame, got typ=%v err=%v", typ, err)
	}
	typ, data, err = conn.Read(ctx)
	if err != nil || typ != websocket.MessageBinary || string(data) != "boot" {
		t.Fatalf("expected binary snapshot 'boot', got typ=%v data=%q err=%v", typ, string(data), err)
	}
}
