package tv

import (
	"context"
	"net"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func hostPortFromServer(t *testing.T, ts *httptest.Server) (string, int) {
	t.Helper()
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("parse server url: %v", err)
	}
	host, portStr, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}
	return host, port
}

func TestMockTVFirstPairingAndReuse(t *testing.T) {
	mock := NewMockHandler(MockOptions{})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	cfgDir := t.TempDir()
	targetURL := "http://192.168.1.10:8080/?token=abc"

	// First run: no saved key -> issues & saves key -> launches browser URL
	err := Launch(context.Background(), Config{
		IP:        host,
		Port:      port,
		TargetURL: targetURL,
		Timeout:   2 * time.Second,
		ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("first Launch failed: %v", err)
	}
	if mock.IssuedKeys != 1 || mock.ReusedKeys != 0 {
		t.Fatalf("unexpected key counts after first run: issued=%d reused=%d", mock.IssuedKeys, mock.ReusedKeys)
	}

	// Second run: reuses saved client-key
	err = Launch(context.Background(), Config{
		IP:        host,
		Port:      port,
		TargetURL: targetURL,
		Timeout:   2 * time.Second,
		ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("second Launch failed: %v", err)
	}
	if mock.IssuedKeys != 1 || mock.ReusedKeys != 1 {
		t.Fatalf("unexpected key counts after second run: issued=%d reused=%d", mock.IssuedKeys, mock.ReusedKeys)
	}
	if len(mock.LaunchedURLs) != 2 || mock.LaunchedURLs[0] != targetURL {
		t.Fatalf("unexpected launched URLs: %v", mock.LaunchedURLs)
	}
}

func TestMockTVAcceptDelayTimeout(t *testing.T) {
	mock := NewMockHandler(MockOptions{
		AcceptDelay: 500 * time.Millisecond,
	})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	err := Launch(context.Background(), Config{
		IP:        host,
		Port:      port,
		TargetURL: "http://127.0.0.1:8080/",
		Timeout:   100 * time.Millisecond,
		ConfigDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected timeout error when accept-delay exceeds timeout")
	}
}

func TestMockTVRejectPairing(t *testing.T) {
	mock := NewMockHandler(MockOptions{
		RejectPairing: true,
	})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	err := Launch(context.Background(), Config{
		IP:        host,
		Port:      port,
		TargetURL: "http://127.0.0.1:8080/",
		Timeout:   2 * time.Second,
		ConfigDir: t.TempDir(),
	})
	if err == nil {
		t.Fatal("expected error when pairing is rejected")
	}
	if len(mock.LaunchedURLs) != 0 {
		t.Fatalf("expected 0 launched URLs on rejected pairing, got %d", len(mock.LaunchedURLs))
	}
}

func TestWatchKeepAwakeDetectsScreensaver(t *testing.T) {
	mock := NewMockHandler(MockOptions{
		PowerState:    "Screen Saver",
		ForegroundApp: "com.webos.app.screensaver",
	})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	WatchKeepAwake(ctx, Config{
		IP:        host,
		Port:      port,
		TargetURL: "http://127.0.0.1:8080/image",
		ConfigDir: t.TempDir(),
	}, 40*time.Millisecond, nil)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mock.mu.Lock()
		woke := mock.TurnOnCount > 0 && len(mock.LaunchedURLs) > 0
		mock.mu.Unlock()
		if woke {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("expected WatchKeepAwake to detect screensaver and send turnOnScreen + relaunch")
}

func TestKeepAwakeStateHelpers(t *testing.T) {
	for _, st := range []string{"Screen Saver", "Screen Off", "Suspend", "Active Standby", "Power Off"} {
		if !isSleepPowerState(st) {
			t.Errorf("expected isSleepPowerState(%q) to be true", st)
		}
	}
	if isSleepPowerState("Active") {
		t.Error("expected isSleepPowerState(\"Active\") to be false")
	}

	for _, app := range []string{"", "com.webos.app.screensaver", "com.webos.app.alwaysready", "com.webos.app.ambient", "com.webos.app.home"} {
		if !isIdleForegroundApp(app) {
			t.Errorf("expected isIdleForegroundApp(%q) to be true", app)
		}
	}
	for _, app := range []string{"com.webos.app.browser", "netflix"} {
		if isIdleForegroundApp(app) {
			t.Errorf("expected isIdleForegroundApp(%q) to be false", app)
		}
	}
}

func TestWatchKeepAwakeWarnsOnConnectionFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	warnCh := make(chan string, 4)
	WatchKeepAwake(ctx, Config{
		IP:        "127.0.0.1",
		Port:      1, // closed port
		ConfigDir: t.TempDir(),
	}, 30*time.Millisecond, func(msg string) {
		select {
		case warnCh <- msg:
		default:
		}
	})

	select {
	case msg := <-warnCh:
		if msg == "" {
			t.Fatal("expected non-empty warning message")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected WatchKeepAwake to surface warning on connection failure")
	}
}

func TestWatchKeepAwakeStopsWhenPairingPrompted(t *testing.T) {
	mock := NewMockHandler(MockOptions{
		SendPrompt:  true,
		AcceptDelay: 10 * time.Second, // simulates user not yet clicking Accept
	})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	warnCh := make(chan string, 8)
	WatchKeepAwake(ctx, Config{
		IP:        host,
		Port:      port,
		TargetURL: "http://127.0.0.1:8080/",
		ConfigDir: t.TempDir(),
	}, 25*time.Millisecond, func(msg string) {
		select {
		case warnCh <- msg:
		default:
		}
	})

	select {
	case msg := <-warnCh:
		if msg == "" {
			t.Fatal("expected non-empty pairing pause warning")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected WatchKeepAwake to warn when pairing prompt is shown")
	}

	// Wait through several intervals to verify keep-awake stopped instead of spamming prompts.
	time.Sleep(150 * time.Millisecond)
	mock.mu.Lock()
	regCount := mock.RegisterCount
	mock.mu.Unlock()
	if regCount != 1 {
		t.Fatalf("expected exactly 1 register attempt before pausing, got %d", regCount)
	}
}

func TestLaunchSucceedsAfterPromptAndAccept(t *testing.T) {
	mock := NewMockHandler(MockOptions{
		SendPrompt:  true,
		AcceptDelay: 80 * time.Millisecond,
	})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	cfgDir := t.TempDir()

	err := Launch(context.Background(), Config{
		IP:        host,
		Port:      port,
		TargetURL: "http://127.0.0.1:8080/",
		ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("expected Launch to succeed after prompt + accept, got %v", err)
	}
	if rec, ok := LoadTVRecord(cfgDir, host); !ok || rec.ClientKey == "" {
		t.Fatal("expected ClientKey to be saved after pairing")
	}
}

func TestCloseBrowser(t *testing.T) {
	mock := NewMockHandler(MockOptions{})
	ts := httptest.NewServer(mock)
	defer ts.Close()

	host, port := hostPortFromServer(t, ts)
	cfgDir := t.TempDir()
	_ = SaveTVRecord(cfgDir, TVRecord{
		IP:        host,
		ClientKey: "saved-key",
	})

	err := CloseBrowser(context.Background(), Config{
		IP:        host,
		Port:      port,
		ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("CloseBrowser failed: %v", err)
	}
	if len(mock.ClosedApps) != 1 || mock.ClosedApps[0] != "com.webos.app.browser" {
		t.Fatalf("expected com.webos.app.browser to be closed, got %v", mock.ClosedApps)
	}
}
