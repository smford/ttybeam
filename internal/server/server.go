package server

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/smford/ttybeam/internal/hub"
	"github.com/smford/ttybeam/internal/raster"
	"github.com/smford/ttybeam/internal/web"
)

const wsWriteTimeout = 5 * time.Second

// Config configures the HTTP/WebSocket viewer server.
type Config struct {
	Bind  string
	Port  int
	Token string
	Hub   *hub.Hub
}

// Server serves the embedded viewer UI and read-only WebSocket terminal stream.
type Server struct {
	cfg      Config
	httpSrv  *http.Server
	listener net.Listener
	host     string
	port     int

	rasterOnce sync.Once
	rasterMu   sync.Mutex
	rasterScr  *raster.Screen
	rasterDirty bool
	cachedJPEG []byte
}

type resizeEvent struct {
	Type string `json:"type"`
	Cols int    `json:"cols"`
	Rows int    `json:"rows"`
}

// DetectLANIP returns the primary non-loopback IPv4 address (preferring RFC1918
// private ranges), falling back to 127.0.0.1 if none is found.
func DetectLANIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "127.0.0.1"
	}

	var fallback string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok || ipNet.IP == nil {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() {
				continue
			}
			if ip4.IsPrivate() {
				return ip4.String()
			}
			if fallback == "" {
				fallback = ip4.String()
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "127.0.0.1"
}

// New creates a new Server. Call Start to bind and begin serving.
func New(cfg Config) *Server {
	s := &Server{cfg: cfg}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /", s.withAuth(s.handleIndex))
	mux.HandleFunc("GET /ws", s.withAuth(s.handleWS))
	mux.HandleFunc("GET /image", s.withAuth(s.handleImagePage))
	mux.HandleFunc("GET /frame.jpg", s.withAuth(s.handleFrameJPG))
	mux.HandleFunc("GET /stream.mjpeg", s.withAuth(s.handleMJPEG))

	s.httpSrv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Start binds the TCP listener and starts serving HTTP/WebSocket traffic.
func (s *Server) Start() error {
	bindHost := s.cfg.Bind
	if bindHost == "" {
		bindHost = DetectLANIP()
	}

	listenAddr := fmt.Sprintf("%s:%d", bindHost, s.cfg.Port)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	s.listener = ln

	tcpAddr := ln.Addr().(*net.TCPAddr)
	s.port = tcpAddr.Port
	if bindHost == "0.0.0.0" || bindHost == "::" {
		s.host = DetectLANIP()
	} else {
		s.host = tcpAddr.IP.String()
	}

	go func() {
		if err := s.httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// Serve exited unexpectedly; nothing to propagate after Start.
			_ = err
		}
	}()
	return nil
}

// URL returns the full viewer URL, including the token query parameter if set.
func (s *Server) URL() string {
	return s.URLWithPath("/")
}

// URLWithPath returns the viewer URL for a specific path (e.g. "/" or "/image").
func (s *Server) URLWithPath(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	base := fmt.Sprintf("http://%s:%d%s", s.host, s.port, path)
	if s.cfg.Token != "" {
		return base + "?token=" + s.cfg.Token
	}
	return base
}

// Handler returns the underlying HTTP handler (useful for httptest).
func (s *Server) Handler() http.Handler {
	return s.httpSrv.Handler
}

// Shutdown gracefully stops the HTTP server.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpSrv.Shutdown(ctx)
}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorize(r) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func (s *Server) authorize(r *http.Request) bool {
	if s.cfg.Token == "" {
		return true
	}
	expected := []byte(s.cfg.Token)

	if q := r.URL.Query().Get("token"); q != "" {
		if subtle.ConstantTimeCompare([]byte(q), expected) == 1 {
			return true
		}
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		const prefix = "Bearer "
		if strings.HasPrefix(auth, prefix) {
			bearer := strings.TrimPrefix(auth, prefix)
			if subtle.ConstantTimeCompare([]byte(bearer), expected) == 1 {
				return true
			}
		}
	}
	return false
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *Server) handleIndex(w http.ResponseWriter, _ *http.Request) {
	data, err := web.FS.ReadFile("index.html")
	if err != nil {
		http.Error(w, "viewer unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	// Read-only broadcast: drain and discard any client frames so control frames
	// (close/ping) are processed without ever accepting terminal input.
	ctx := conn.CloseRead(r.Context())

	sub, snapshot, cols, rows := s.cfg.Hub.Subscribe(hub.DefaultSubscriberBuffer)
	defer sub.Close()

	if err := writeResize(ctx, conn, cols, rows); err != nil {
		return
	}
	if len(snapshot) > 0 {
		if err := writeOutput(ctx, conn, snapshot); err != nil {
			return
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-sub.Ch:
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "session ended")
				return
			}
			switch msg.Type {
			case hub.MsgOutput:
				if err := writeOutput(ctx, conn, msg.Data); err != nil {
					return
				}
			case hub.MsgResize:
				if err := writeResize(ctx, conn, msg.Cols, msg.Rows); err != nil {
					return
				}
			}
		}
	}
}

func (s *Server) handleImagePage(w http.ResponseWriter, r *http.Request) {
	base := "/frame.jpg"
	sep := "?"
	if q := r.URL.RawQuery; q != "" {
		base += "?" + q
		sep = "&"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html><html><head><meta charset="utf-8"><title>ttybeam</title><style>*{margin:0;padding:0;box-sizing:border-box}html,body{width:100%%;height:100%%;background:#0b0d10;overflow:hidden}img{width:100vw;height:100vh;object-fit:contain;display:block}</style></head><body><img id="v" alt="ttybeam"><script>(function(){var img=document.getElementById("v"),base=%q,sep=%q;function next(){img.src=base+sep+"t="+Date.now();}img.onload=function(){setTimeout(next,80);};img.onerror=function(){setTimeout(next,1000);};next();function keepAwake(){if(navigator.wakeLock&&navigator.wakeLock.request){navigator.wakeLock.request("screen").catch(function(){});}}keepAwake();document.addEventListener("visibilitychange",function(){if(!document.hidden)keepAwake();});try{var c=document.createElement("canvas");c.width=2;c.height=2;var cx=c.getContext("2d");if(cx&&c.captureStream){var t=0,draw=function(){t=1-t;cx.fillStyle=t?"#0b0d10":"#0b0d11";cx.fillRect(0,0,2,2);};draw();setInterval(draw,5000);var v=document.createElement("video");v.muted=true;v.autoplay=true;v.loop=true;v.playsInline=true;v.setAttribute("playsinline","");v.style.cssText="position:fixed;bottom:0;right:0;width:2px;height:2px;opacity:0.01;pointer-events:none;";v.srcObject=c.captureStream(1);document.body.appendChild(v);var play=function(){v.play().catch(function(){});};play();document.addEventListener("visibilitychange",function(){if(!document.hidden)play();});}}catch(_){}})();</script></body></html>`, base, sep)
}

func (s *Server) initRasterFeed() {
	s.rasterOnce.Do(func() {
		sub, snapshot, cols, rows := s.cfg.Hub.Subscribe(hub.DefaultSubscriberBuffer)
		scr := raster.NewScreen(cols, rows)
		if len(snapshot) > 0 {
			scr.Feed(snapshot)
		}
		s.rasterMu.Lock()
		s.rasterScr = scr
		s.rasterDirty = true
		s.rasterMu.Unlock()

		go func() {
			defer sub.Close()
			for msg := range sub.Ch {
				s.rasterMu.Lock()
				switch msg.Type {
				case hub.MsgOutput:
					s.rasterScr.Feed(msg.Data)
					s.rasterDirty = true
				case hub.MsgResize:
					s.rasterScr.Resize(msg.Cols, msg.Rows)
					s.rasterDirty = true
				}
				s.rasterMu.Unlock()
			}
		}()
	})
}

func (s *Server) handleFrameJPG(w http.ResponseWriter, _ *http.Request) {
	s.initRasterFeed()

	s.rasterMu.Lock()
	dirty := s.rasterDirty || len(s.cachedJPEG) == 0
	var out []byte
	if !dirty {
		out = s.cachedJPEG
		s.rasterMu.Unlock()
	} else {
		img := s.rasterScr.RenderRGBA(1920, 1080)
		s.rasterDirty = false
		s.rasterMu.Unlock()

		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			http.Error(w, "encode failed", http.StatusInternalServerError)
			return
		}
		out = buf.Bytes()

		s.rasterMu.Lock()
		s.cachedJPEG = out
		s.rasterMu.Unlock()
	}

	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(out)
}

func (s *Server) handleMJPEG(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	const boundary = "ttybeamframe"
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	sub, snapshot, cols, rows := s.cfg.Hub.Subscribe(hub.DefaultSubscriberBuffer)
	defer sub.Close()

	scr := raster.NewScreen(cols, rows)
	if len(snapshot) > 0 {
		scr.Feed(snapshot)
	}

	writeFrame := func() bool {
		img := scr.RenderRGBA(1920, 1080)
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", boundary, buf.Len()); err != nil {
			return false
		}
		if _, err := w.Write(buf.Bytes()); err != nil {
			return false
		}
		if _, err := w.Write([]byte("\r\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !writeFrame() {
		return
	}

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	keepalive := time.NewTicker(5 * time.Second)
	defer keepalive.Stop()
	dirty := false
	ctx := r.Context()

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-sub.Ch:
			if !ok {
				return
			}
			switch msg.Type {
			case hub.MsgOutput:
				scr.Feed(msg.Data)
				dirty = true
			case hub.MsgResize:
				scr.Resize(msg.Cols, msg.Rows)
				dirty = true
			}
		case <-ticker.C:
			if dirty {
				dirty = false
				if !writeFrame() {
					return
				}
			}
		case <-keepalive.C:
			if !writeFrame() {
				return
			}
		}
	}
}

func writeOutput(ctx context.Context, conn *websocket.Conn, data []byte) error {
	wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageBinary, data)
}

func writeResize(ctx context.Context, conn *websocket.Conn, cols, rows int) error {
	payload, err := json.Marshal(resizeEvent{
		Type: "resize",
		Cols: cols,
		Rows: rows,
	})
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, wsWriteTimeout)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, payload)
}
