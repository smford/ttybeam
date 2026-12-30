package tv

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	DefaultTimeout = 5 * time.Second
	PairingTimeout = 60 * time.Second
)

var errPairingRequired = errors.New("tv pairing approval required on TV")

// Config configures a best-effort LG webOS TV browser launch.
type Config struct {
	IP        string
	Port      int
	MAC       string
	UseTLS    bool
	TargetURL string
	Timeout   time.Duration
	ConfigDir string
}

type ssapMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	URI     string          `json:"uri,omitempty"`
	Error   string          `json:"error,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type registerPayload struct {
	ForcePairing bool             `json:"forcePairing"`
	PairingType  string           `json:"pairingType"`
	ClientKey    string           `json:"client-key,omitempty"`
	Manifest     registerManifest `json:"manifest"`
}

type registerManifest struct {
	ManifestVersion int      `json:"manifestVersion"`
	AppVersion      string   `json:"appVersion"`
	Permissions     []string `json:"permissions"`
}

type registeredPayload struct {
	ClientKey string `json:"client-key"`
}

type launchPayload struct {
	ID     string       `json:"id"`
	Params launchParams `json:"params"`
}

type launchParams struct {
	Target string `json:"target"`
}

type responsePayload struct {
	ReturnValue bool `json:"returnValue"`
}

func loadClientKey(dir, tvIP string) string {
	if rec, ok := LoadTVRecord(dir, tvIP); ok && rec.ClientKey != "" {
		return rec.ClientKey
	}
	return ""
}

// Launch connects to the LG webOS TV SSAP WebSocket API, pairs if necessary,
// and requests com.webos.app.browser to open cfg.TargetURL.
func Launch(ctx context.Context, cfg Config) error {
	if cfg.IP == "" {
		return errors.New("tv IP is empty")
	}
	port := cfg.Port
	if port <= 0 {
		if cfg.UseTLS {
			port = 3001
		} else {
			port = 3000
		}
	}
	cfgDir := cfg.ConfigDir
	if cfgDir == "" {
		var err error
		cfgDir, err = DefaultConfigDir()
		if err != nil {
			return err
		}
	}

	if cfg.MAC == "" {
		if rec, ok := LoadTVRecord(cfgDir, cfg.IP); ok && rec.MAC != "" {
			cfg.MAC = rec.MAC
		}
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		if loadClientKey(cfgDir, cfg.IP) == "" {
			timeout = PairingTimeout
		} else if cfg.MAC != "" {
			timeout = 15 * time.Second
		} else {
			timeout = DefaultTimeout
		}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	wsURL, dialOpts, _, err := resolveTVParams(cfg)
	if err != nil {
		return err
	}
	if cfg.MAC != "" {
		if err := SendWoL(cfg.MAC); err != nil {
			return fmt.Errorf("wake-on-lan: %w", err)
		}
	}

	conn, err := dialWithFallback(ctx, &cfg, &port, wsURL, dialOpts, cfgDir)
	if err != nil {
		return err
	}
	defer func() { _ = conn.CloseNow() }()

	// Best-effort wake from screensaver/screen-off before launching browser.
	if err := writeSSAP(ctx, conn, ssapMessage{
		ID:   "wake_1",
		Type: "request",
		URI:  "ssap://com.webos.service.tvpower/power/turnOnScreen",
	}); err == nil {
		_, _ = readSSAP(ctx, conn)
	}

	if err := launchBrowser(ctx, conn, cfg.TargetURL); err != nil {
		return err
	}
	mac := cfg.MAC
	if mac == "" {
		mac = LookupMAC(cfg.IP)
	}
	_ = SaveTVRecord(cfgDir, TVRecord{
		IP:     cfg.IP,
		MAC:    mac,
		Port:   port,
		UseTLS: cfg.UseTLS,
	})
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	return nil
}

func dialWithFallback(ctx context.Context, cfg *Config, port *int, wsURL string, dialOpts *websocket.DialOptions, cfgDir string) (*websocket.Conn, error) {
	if cfg.UseTLS || (cfg.Port != 0 && cfg.Port != 3000) {
		return dialAndRegister(ctx, *cfg, wsURL, dialOpts, cfgDir, true)
	}

	// Probe ws://:3000 quickly first (without burning the whole context on WoL retries)
	// so newer webOS TVs that reset port 3000 fall back to wss://:3001 immediately.
	probeCfg := *cfg
	probeCfg.MAC = ""
	probeCtx, probeCancel := context.WithTimeout(ctx, 2*time.Second)
	conn, err := dialAndRegister(probeCtx, probeCfg, wsURL, dialOpts, cfgDir, true)
	probeCancel()
	if err == nil {
		return conn, nil
	}
	if !strings.HasPrefix(err.Error(), "connect ") {
		return nil, err
	}

	tlsCfg := *cfg
	tlsCfg.UseTLS = true
	tlsCfg.Port = 3001
	tlsURL, tlsDialOpts, _, rerr := resolveTVParams(tlsCfg)
	if rerr == nil {
		conn, terr := dialAndRegister(ctx, tlsCfg, tlsURL, tlsDialOpts, cfgDir, true)
		if terr == nil {
			cfg.UseTLS = true
			*port = 3001
			return conn, nil
		}
		return nil, terr
	}
	return nil, err
}

func resolveTVParams(cfg Config) (wsURL string, dialOpts *websocket.DialOptions, cfgDir string, err error) {
	port := cfg.Port
	if port <= 0 {
		if cfg.UseTLS {
			port = 3001
		} else {
			port = 3000
		}
	}
	cfgDir = cfg.ConfigDir
	if cfgDir == "" {
		cfgDir, err = DefaultConfigDir()
		if err != nil {
			return "", nil, "", err
		}
	}
	scheme := "ws"
	if cfg.UseTLS {
		scheme = "wss"
		dialOpts = &websocket.DialOptions{
			HTTPClient: &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // LG webOS TV uses a local self-signed cert
				},
			},
		}
	}
	return fmt.Sprintf("%s://%s:%d", scheme, cfg.IP, port), dialOpts, cfgDir, nil
}

func dialAndRegister(ctx context.Context, cfg Config, wsURL string, dialOpts *websocket.DialOptions, cfgDir string, allowPrompt bool) (*websocket.Conn, error) {
	var conn *websocket.Conn
	var err error
	deadline, hasDeadline := ctx.Deadline()
	for {
		conn, _, err = websocket.Dial(ctx, wsURL, dialOpts)
		if err == nil {
			break
		}
		if cfg.MAC == "" || ctx.Err() != nil || (hasDeadline && time.Until(deadline) < 2*time.Second) {
			return nil, fmt.Errorf("connect %s: %w", wsURL, err)
		}
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
			return nil, fmt.Errorf("connect %s: %w", wsURL, ctx.Err())
		}
	}

	savedKey := loadClientKey(cfgDir, cfg.IP)
	regPayload, err := json.Marshal(registerPayload{
		ForcePairing: false,
		PairingType:  "PROMPT",
		ClientKey:    savedKey,
		Manifest: registerManifest{
			ManifestVersion: 1,
			AppVersion:      "0.1.0",
			Permissions: []string{
				"LAUNCH",
				"CONTROL_DISPLAY",
				"CONTROL_POWER",
				"READ_POWER_STATE",
				"READ_RUNNING_APPS",
				"READ_APP_STATUS",
				"CONTROL_INPUT_JOYSTICK",
				"CONTROL_MOUSE_AND_KEYBOARD",
			},
		},
	})
	if err != nil {
		_ = conn.CloseNow()
		return nil, err
	}

	if err := writeSSAP(ctx, conn, ssapMessage{
		ID:      "reg_1",
		Type:    "register",
		Payload: regPayload,
	}); err != nil {
		_ = conn.CloseNow()
		return nil, fmt.Errorf("send register: %w", err)
	}

	prompted := false
	for {
		msg, err := readSSAP(ctx, conn)
		if err != nil {
			_ = conn.CloseNow()
			if prompted {
				return nil, fmt.Errorf("tv pairing timed out waiting for approval on TV: %w", err)
			}
			return nil, fmt.Errorf("register response: %w", err)
		}
		if msg.Type == "error" {
			_ = conn.CloseNow()
			return nil, fmt.Errorf("tv pairing rejected: %s", msg.Error)
		}
		if msg.Type == "response" {
			var rp struct {
				PairingType string `json:"pairingType"`
			}
			if json.Unmarshal(msg.Payload, &rp) == nil && strings.EqualFold(rp.PairingType, "PROMPT") {
				if !allowPrompt {
					_ = conn.CloseNow()
					return nil, errPairingRequired
				}
				prompted = true
			}
		}
		if msg.Type == "registered" {
			var rp registeredPayload
			if err := json.Unmarshal(msg.Payload, &rp); err == nil && rp.ClientKey != "" && rp.ClientKey != savedKey {
				_ = SaveTVRecord(cfgDir, TVRecord{
					IP:        cfg.IP,
					ClientKey: rp.ClientKey,
				})
			}
			return conn, nil
		}
	}
}

func launchBrowser(ctx context.Context, conn *websocket.Conn, targetURL string) error {
	launchBytes, err := json.Marshal(launchPayload{
		ID:     "com.webos.app.browser",
		Params: launchParams{Target: targetURL},
	})
	if err != nil {
		return err
	}
	if err := writeSSAP(ctx, conn, ssapMessage{
		ID:      "launch_1",
		Type:    "request",
		URI:     "ssap://system.launcher/launch",
		Payload: launchBytes,
	}); err != nil {
		return fmt.Errorf("send launch: %w", err)
	}
	for {
		msg, err := readSSAP(ctx, conn)
		if err != nil {
			return fmt.Errorf("launch response: %w", err)
		}
		if msg.Type == "error" {
			return fmt.Errorf("tv launch error: %s", msg.Error)
		}
		if msg.Type == "response" && msg.ID == "launch_1" {
			var resp responsePayload
			if err := json.Unmarshal(msg.Payload, &resp); err == nil && !resp.ReturnValue {
				return errors.New("tv launch returned false")
			}
			return nil
		}
	}
}

// WatchKeepAwake polls the TV's power state and foreground app over SSAP on
// interval and wakes the TV / re-launches the browser if screensaver activates.
func WatchKeepAwake(ctx context.Context, cfg Config, interval time.Duration, onWarn func(string)) {
	if cfg.IP == "" {
		return
	}
	if interval <= 0 {
		interval = 15 * time.Second
	}
	wsURL, dialOpts, cfgDir, err := resolveTVParams(cfg)
	if err != nil {
		if onWarn != nil {
			onWarn(fmt.Sprintf("tv keep-awake error: %v", err))
		}
		return
	}

	go func() {
		var lastWarnMsg string
		var lastWarnAt time.Time
		warnf := func(format string, args ...any) {
			if onWarn == nil {
				return
			}
			msg := fmt.Sprintf(format, args...)
			if msg == lastWarnMsg && time.Since(lastWarnAt) < 60*time.Second {
				return
			}
			lastWarnMsg = msg
			lastWarnAt = time.Now()
			onWarn(msg)
		}

		var state keepAwakeState
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if checkAndWake(ctx, cfg, wsURL, dialOpts, cfgDir, warnf, &state) {
					return
				}
			}
		}
	}()
}

func isSleepPowerState(state string) bool {
	st := strings.ToLower(strings.TrimSpace(state))
	return strings.Contains(st, "screen saver") ||
		strings.Contains(st, "screen off") ||
		strings.Contains(st, "suspend") ||
		strings.Contains(st, "standby") ||
		strings.Contains(st, "power off")
}

func isIdleForegroundApp(appID string) bool {
	switch strings.TrimSpace(appID) {
	case "", "com.webos.app.screensaver", "com.webos.app.alwaysready", "com.webos.app.ambient", "com.webos.app.home":
		return true
	default:
		return false
	}
}

type keepAwakeState struct {
	fgAppDenied   bool
	turnOnDenied  bool
	pointerDenied bool
}

func isInsufficientPermissions(errMsg string) bool {
	s := strings.ToLower(errMsg)
	return strings.Contains(s, "401") || strings.Contains(s, "insufficient permissions")
}

func checkAndWake(ctx context.Context, cfg Config, wsURL string, dialOpts *websocket.DialOptions, cfgDir string, warnf func(string, ...any), state *keepAwakeState) bool {
	cctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()

	// Do not send WoL inside dialAndRegister on every poll; handle unreachable TV below.
	pollCfg := cfg
	pollCfg.MAC = ""
	conn, err := dialAndRegister(cctx, pollCfg, wsURL, dialOpts, cfgDir, false)
	if err != nil {
		if errors.Is(err, errPairingRequired) {
			warnf("tv keep-awake paused: TV requires pairing approval (accept prompt on TV, then restart ttybeam)")
			return true
		}
		if cfg.MAC != "" {
			if werr := SendWoL(cfg.MAC); werr != nil {
				warnf("tv keep-awake connect failed (%v); WoL failed: %v", err, werr)
			} else {
				warnf("tv unreachable (%v); sent Wake-on-LAN to %s", err, cfg.MAC)
			}
		} else {
			warnf("tv keep-awake connect failed: %v", err)
		}
		return false
	}
	defer func() { _ = conn.CloseNow() }()

	needWake := false
	needRelaunch := false
	fgApp := ""

	if err := writeSSAP(cctx, conn, ssapMessage{
		ID:   "pwr_1",
		Type: "request",
		URI:  "ssap://com.webos.service.tvpower/power/getPowerState",
	}); err != nil {
		warnf("tv keep-awake getPowerState send failed: %v", err)
	} else if msg, rerr := readSSAP(cctx, conn); rerr != nil {
		warnf("tv keep-awake getPowerState read failed: %v", rerr)
	} else if msg.Type == "error" {
		warnf("tv keep-awake getPowerState error: %s", msg.Error)
	} else if msg.Type == "response" {
		var pwr struct {
			State string `json:"state"`
		}
		if json.Unmarshal(msg.Payload, &pwr) == nil && isSleepPowerState(pwr.State) {
			needWake = true
		}
	}

	if !state.fgAppDenied {
		if err := writeSSAP(cctx, conn, ssapMessage{
			ID:   "fg_1",
			Type: "request",
			URI:  "ssap://com.webos.applicationManager/getForegroundAppInfo",
		}); err != nil {
			warnf("tv keep-awake getForegroundAppInfo send failed: %v", err)
		} else if msg, rerr := readSSAP(cctx, conn); rerr != nil {
			warnf("tv keep-awake getForegroundAppInfo read failed: %v", rerr)
		} else if msg.Type == "error" {
			if isInsufficientPermissions(msg.Error) {
				state.fgAppDenied = true
				warnf("tv keep-awake getForegroundAppInfo denied (%s); re-pair TV by removing saved config to grant READ_RUNNING_APPS", msg.Error)
			} else {
				warnf("tv keep-awake getForegroundAppInfo error: %s", msg.Error)
			}
		} else if msg.Type == "response" {
			var fg struct {
				AppID string `json:"appId"`
			}
			if json.Unmarshal(msg.Payload, &fg) == nil {
				fgApp = fg.AppID
				if isIdleForegroundApp(fg.AppID) {
					needWake = true
					needRelaunch = true
				}
			}
		}
	}

	if needWake {
		if fgApp != "com.webos.app.browser" || state.turnOnDenied {
			needRelaunch = true
		}
		if !state.turnOnDenied {
			if err := writeSSAP(cctx, conn, ssapMessage{
				ID:   "wake_2",
				Type: "request",
				URI:  "ssap://com.webos.service.tvpower/power/turnOnScreen",
			}); err != nil {
				warnf("tv keep-awake turnOnScreen send failed: %v", err)
			} else if msg, rerr := readSSAP(cctx, conn); rerr != nil {
				warnf("tv keep-awake turnOnScreen read failed: %v", rerr)
			} else if msg.Type == "error" {
				if isInsufficientPermissions(msg.Error) {
					state.turnOnDenied = true
					warnf("tv keep-awake turnOnScreen unsupported (%s); falling back to pointer wake / browser relaunch", msg.Error)
				} else {
					warnf("tv keep-awake turnOnScreen error: %s", msg.Error)
				}
			}
		}
		if state.turnOnDenied && !state.pointerDenied {
			if perr := wakeViaPointerInput(cctx, conn, dialOpts); perr != nil {
				if isInsufficientPermissions(perr.Error()) {
					state.pointerDenied = true
				}
				needRelaunch = true
			}
		}
	}
	if needRelaunch && cfg.TargetURL != "" {
		if err := launchBrowser(cctx, conn, cfg.TargetURL); err != nil {
			warnf("tv keep-awake relaunch failed: %v", err)
		}
	}
	_ = conn.Close(websocket.StatusNormalClosure, "done")
	return false
}

func wakeViaPointerInput(ctx context.Context, conn *websocket.Conn, dialOpts *websocket.DialOptions) error {
	if err := writeSSAP(ctx, conn, ssapMessage{
		ID:   "ptr_1",
		Type: "request",
		URI:  "ssap://com.webos.service.networkinput/getPointerInputSocket",
	}); err != nil {
		return err
	}
	msg, err := readSSAP(ctx, conn)
	if err != nil {
		return err
	}
	if msg.Type == "error" {
		return errors.New(msg.Error)
	}
	var resp struct {
		SocketPath string `json:"socketPath"`
	}
	if err := json.Unmarshal(msg.Payload, &resp); err != nil || resp.SocketPath == "" {
		return errors.New("empty pointer socketPath")
	}
	pconn, _, err := websocket.Dial(ctx, resp.SocketPath, dialOpts)
	if err != nil {
		return err
	}
	defer func() { _ = pconn.CloseNow() }()

	if err := pconn.Write(ctx, websocket.MessageText, []byte("type:button\nname:UP\n\n")); err != nil {
		return err
	}
	_ = pconn.Close(websocket.StatusNormalClosure, "done")
	return nil
}

// CloseBrowser connects to the LG webOS TV SSAP WebSocket API (if already paired)
// and requests com.webos.app.browser to close.
func CloseBrowser(ctx context.Context, cfg Config) error {
	if cfg.IP == "" {
		return errors.New("tv IP is empty")
	}
	wsURL, dialOpts, cfgDir, err := resolveTVParams(cfg)
	if err != nil {
		return err
	}
	if rec, ok := LoadTVRecord(cfgDir, cfg.IP); ok {
		if rec.UseTLS && !cfg.UseTLS {
			cfg.UseTLS = true
			if rec.Port > 0 {
				cfg.Port = rec.Port
			}
			wsURL, dialOpts, cfgDir, err = resolveTVParams(cfg)
			if err != nil {
				return err
			}
		}
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Never trigger a pairing prompt or Wake-on-LAN when exiting.
	closeCfg := cfg
	closeCfg.MAC = ""
	conn, err := dialAndRegister(cctx, closeCfg, wsURL, dialOpts, cfgDir, false)
	if err != nil {
		if errors.Is(err, errPairingRequired) {
			return nil
		}
		return err
	}
	defer func() { _ = conn.CloseNow() }()

	payload, err := json.Marshal(struct {
		ID string `json:"id"`
	}{ID: "com.webos.app.browser"})
	if err != nil {
		return err
	}
	if err := writeSSAP(cctx, conn, ssapMessage{
		ID:      "close_1",
		Type:    "request",
		URI:     "ssap://system.launcher/close",
		Payload: payload,
	}); err != nil {
		return fmt.Errorf("send close: %w", err)
	}
	for {
		msg, err := readSSAP(cctx, conn)
		if err != nil {
			return fmt.Errorf("close response: %w", err)
		}
		if msg.Type == "error" {
			return fmt.Errorf("tv close error: %s", msg.Error)
		}
		if msg.Type == "response" && msg.ID == "close_1" {
			var resp responsePayload
			if err := json.Unmarshal(msg.Payload, &resp); err == nil && !resp.ReturnValue {
				return errors.New("tv close returned false")
			}
			_ = conn.Close(websocket.StatusNormalClosure, "done")
			return nil
		}
	}
}

// LaunchAsync runs Launch in the background so the interactive shell is never delayed.
func LaunchAsync(cfg Config, onWarn func(string)) {
	go func() {
		if err := Launch(context.Background(), cfg); err != nil && onWarn != nil {
			onWarn(fmt.Sprintf("tv launch warning: %v", err))
		}
	}()
}

func writeSSAP(ctx context.Context, conn *websocket.Conn, msg ssapMessage) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return conn.Write(ctx, websocket.MessageText, data)
}

func readSSAP(ctx context.Context, conn *websocket.Conn) (ssapMessage, error) {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return ssapMessage{}, err
	}
	var msg ssapMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		return ssapMessage{}, err
	}
	return msg, nil
}
