package tv

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// MockOptions configures fault injection and behavior for the mock LG webOS TV.
type MockOptions struct {
	AcceptDelay   time.Duration
	SendPrompt    bool
	RejectPairing bool
	DropAfter     time.Duration
	OpenBrowser   bool
	StateFile     string
	Logger        io.Writer
	PowerState    string
	ForegroundApp string
}

// MockHandler simulates an LG webOS SSAP WebSocket endpoint for testing.
type MockHandler struct {
	opts MockOptions
	mu   sync.Mutex
	keys map[string]bool

	// Observed counters and simulated state for tests
	RegisterCount int
	IssuedKeys    int
	ReusedKeys    int
	LaunchedURLs  []string
	ClosedApps    []string
	TurnOnCount   int
	PowerState    string
	ForegroundApp string
}

// NewMockHandler creates a new MockHandler with optional state persistence.
func NewMockHandler(opts MockOptions) *MockHandler {
	m := &MockHandler{
		opts:          opts,
		keys:          make(map[string]bool),
		PowerState:    opts.PowerState,
		ForegroundApp: opts.ForegroundApp,
	}
	if opts.StateFile != "" {
		if data, err := os.ReadFile(opts.StateFile); err == nil {
			var saved []string
			if json.Unmarshal(data, &saved) == nil {
				for _, k := range saved {
					m.keys[k] = true
				}
			}
		}
	}
	return m
}

func (m *MockHandler) logf(format string, args ...any) {
	if m.opts.Logger != nil {
		_, _ = fmt.Fprintf(m.opts.Logger, format+"\n", args...)
	}
}

func (m *MockHandler) persistKeysLocked() {
	if m.opts.StateFile == "" {
		return
	}
	list := make([]string, 0, len(m.keys))
	for k := range m.keys {
		list = append(list, k)
	}
	if data, err := json.MarshalIndent(list, "", "  "); err == nil {
		_ = os.WriteFile(m.opts.StateFile, data, 0o600)
	}
}

func (m *MockHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	ctx := r.Context()
	if m.opts.DropAfter > 0 {
		timer := time.AfterFunc(m.opts.DropAfter, func() {
			_ = conn.CloseNow()
		})
		defer timer.Stop()
	}

	for {
		_, raw, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg ssapMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			_ = writeSSAP(ctx, conn, ssapMessage{
				Type:  "error",
				Error: "400 invalid json",
			})
			continue
		}

		switch msg.Type {
		case "register":
			if !m.handleRegister(ctx, conn, msg) {
				return
			}
		case "request":
			m.logf("[mocktv] request: %s", string(raw))
			m.handleRequest(ctx, conn, msg)
		default:
			_ = writeSSAP(ctx, conn, ssapMessage{
				ID:    msg.ID,
				Type:  "error",
				Error: fmt.Sprintf("400 unknown message type %q", msg.Type),
			})
		}
	}
}

func (m *MockHandler) handleRegister(ctx context.Context, conn *websocket.Conn, msg ssapMessage) bool {
	m.mu.Lock()
	m.RegisterCount++
	m.mu.Unlock()

	if m.opts.SendPrompt {
		promptPayload, _ := json.Marshal(map[string]any{
			"pairingType": "PROMPT",
			"returnValue": true,
		})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: promptPayload,
		})
	}

	if m.opts.AcceptDelay > 0 {
		select {
		case <-time.After(m.opts.AcceptDelay):
		case <-ctx.Done():
			return false
		}
	}

	if m.opts.RejectPairing {
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:    msg.ID,
			Type:  "error",
			Error: "403 pairing rejected by user",
		})
		return false
	}

	var rp struct {
		ClientKey string `json:"client-key"`
	}
	_ = json.Unmarshal(msg.Payload, &rp)

	m.mu.Lock()
	key := rp.ClientKey
	if key != "" && m.keys[key] {
		m.ReusedKeys++
		m.logf("[mocktv] register: reused client-key %s", key)
	} else {
		key = generateKey()
		m.keys[key] = true
		m.IssuedKeys++
		m.persistKeysLocked()
		m.logf("[mocktv] register: issued new client-key %s", key)
	}
	m.mu.Unlock()

	payload, _ := json.Marshal(registeredPayload{ClientKey: key})
	_ = writeSSAP(ctx, conn, ssapMessage{
		ID:      msg.ID,
		Type:    "registered",
		Payload: payload,
	})
	return true
}

func (m *MockHandler) handleRequest(ctx context.Context, conn *websocket.Conn, msg ssapMessage) {
	switch msg.URI {
	case "ssap://com.webos.service.tvpower/power/turnOnScreen":
		m.mu.Lock()
		m.TurnOnCount++
		m.PowerState = "Active"
		m.ForegroundApp = "com.webos.app.browser"
		m.mu.Unlock()
		payload, _ := json.Marshal(responsePayload{ReturnValue: true})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: payload,
		})
	case "ssap://com.webos.service.tvpower/power/getPowerState":
		m.mu.Lock()
		st := m.PowerState
		if st == "" {
			st = "Active"
		}
		m.mu.Unlock()
		payload, _ := json.Marshal(map[string]any{"returnValue": true, "state": st})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: payload,
		})
	case "ssap://system.launcher/close":
		var cp struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(msg.Payload, &cp)
		m.mu.Lock()
		m.ClosedApps = append(m.ClosedApps, cp.ID)
		m.mu.Unlock()
		payload, _ := json.Marshal(responsePayload{ReturnValue: true})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: payload,
		})
	case "ssap://com.webos.applicationManager/getForegroundAppInfo":
		m.mu.Lock()
		appID := m.ForegroundApp
		if appID == "" {
			appID = "com.webos.app.browser"
		}
		m.mu.Unlock()
		payload, _ := json.Marshal(map[string]any{"returnValue": true, "appId": appID})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: payload,
		})
	case "ssap://system.launcher/launch", "ssap://system.launcher/open":
		target := extractTargetURL(msg.Payload)
		if target != "" {
			m.mu.Lock()
			m.LaunchedURLs = append(m.LaunchedURLs, target)
			m.mu.Unlock()
			if m.opts.OpenBrowser {
				openLocalBrowser(target)
			}
		}
		payload, _ := json.Marshal(responsePayload{ReturnValue: true})
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:      msg.ID,
			Type:    "response",
			Payload: payload,
		})
	default:
		_ = writeSSAP(ctx, conn, ssapMessage{
			ID:    msg.ID,
			Type:  "error",
			Error: fmt.Sprintf("404 unknown uri %s", msg.URI),
		})
	}
}

func extractTargetURL(raw json.RawMessage) string {
	var body struct {
		Target string `json:"target"`
		Params struct {
			Target string `json:"target"`
		} `json:"params"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return ""
	}
	if body.Params.Target != "" {
		return body.Params.Target
	}
	return body.Target
}

func generateKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openLocalBrowser(target string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	_ = cmd.Start()
}
