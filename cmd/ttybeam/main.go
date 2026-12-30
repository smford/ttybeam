package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/smford/ttybeam/internal/hub"
	"github.com/smford/ttybeam/internal/pty"
	"github.com/smford/ttybeam/internal/server"
	"github.com/smford/ttybeam/internal/tv"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "0.1.0"

func main() {
	var (
		bind        = flag.String("bind", "", "bind IP address (default auto-detected LAN IPv4)")
		port        = flag.Int("port", 8080, "HTTP/WebSocket listen port (0 for ephemeral)")
		bufferKB    = flag.Int("buffer-kb", 512, "ring buffer size in KB for late-joining viewers")
		token       = flag.String("token", "", "optional viewer access token")
		randomToken = flag.Bool("random-token", false, "generate a random viewer access token")
		tvIP        = flag.String("tv-ip", "", "optional LG webOS TV IP address to auto-launch browser")
		tvPort      = flag.Int("tv-port", 3000, "LG webOS TV SSAP port (defaults to 3001 if --tv-tls is set)")
		tvMAC       = flag.String("tv-mac", "", "optional TV MAC address for Wake-on-LAN before connecting")
		tvTLS       = flag.Bool("tv-tls", false, "use WSS (TLS) when connecting to LG webOS TV")
		tvAuto      = flag.Bool("tv-auto", false, "scan LAN for LG webOS TVs and auto-select the first found")
		tvMode      = flag.String("tv-mode", "image", "TV viewer mode: dom (webpage) or image (MJPEG rasterized stream)")
		tvKeepAwake   = flag.Bool("tv-keep-awake", true, "poll TV over SSAP and wake/relaunch if screensaver activates")
		tvCloseOnExit = flag.Bool("tv-close-on-exit", true, "close the TV browser when the ttybeam session exits")
		scanTVs     = flag.Bool("scan", false, "scan LAN for LG webOS TVs and exit")
		listTVs     = flag.Bool("list-tvs", false, "list paired/saved TVs and exit")
		showVersion = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()

	if *showVersion {
		fmt.Printf("ttybeam %s\n", version)
		return
	}

	if *listTVs {
		cfgDir, err := tv.DefaultConfigDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "ttybeam: failed to resolve config dir: %v\n", err)
			os.Exit(1)
		}
		recs := tv.ListTVRecords(cfgDir)
		paired := 0
		for _, rec := range recs {
			if rec.ClientKey == "" {
				continue
			}
			paired++
			name := rec.FriendlyName
			if name == "" {
				name = "-"
			}
			mac := rec.MAC
			if mac == "" {
				mac = "-"
			}
			proto := "ws"
			if rec.UseTLS {
				proto = "wss"
			}
			port := rec.Port
			if port <= 0 {
				if rec.UseTLS {
					port = 3001
				} else {
					port = 3000
				}
			}
			fmt.Printf("%s\t%s\t%s\t%s://%s:%d\n", rec.IP, name, mac, proto, rec.IP, port)
		}
		if paired == 0 {
			fmt.Println("No paired TVs found.")
		}
		return
	}

	if *scanTVs {
		tvs, err := tv.Discover(context.Background(), tv.DefaultScanTime)
		if err != nil {
			fmt.Fprintf(os.Stderr, "ttybeam: scan failed: %v\n", err)
			os.Exit(1)
		}
		if len(tvs) == 0 {
			fmt.Println("No LG webOS TVs found on local network.")
			return
		}
		cfgDir, _ := tv.DefaultConfigDir()
		for _, d := range tvs {
			if cfgDir != "" {
				_ = tv.SaveTVRecord(cfgDir, tv.TVRecord{
					IP:           d.IP,
					MAC:          d.MAC,
					FriendlyName: d.FriendlyName,
				})
			}
			name := d.FriendlyName
			if name == "" {
				name = d.Server
			}
			if d.MAC != "" {
				fmt.Printf("%s\t%s\t%s\n", d.IP, name, d.MAC)
			} else {
				fmt.Printf("%s\t%s\n", d.IP, name)
			}
		}
		return
	}

	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	keepAwakeInterval := 15 * time.Second
	if cfgDir, err := tv.DefaultConfigDir(); err == nil {
		appCfg := tv.LoadOrCreateAppConfig(cfgDir)
		if !explicitFlags["bind"] && appCfg.Bind != "" {
			*bind = appCfg.Bind
		}
		if !explicitFlags["port"] {
			*port = appCfg.Port
		}
		if !explicitFlags["buffer-kb"] {
			*bufferKB = appCfg.BufferKB
		}
		if !explicitFlags["tv-auto"] {
			*tvAuto = appCfg.TVAuto
		}
		if !explicitFlags["tv-ip"] && appCfg.TVIP != "" {
			*tvIP = appCfg.TVIP
		}
		if !explicitFlags["tv-mode"] {
			*tvMode = appCfg.TVMode
		}
		if !explicitFlags["tv-keep-awake"] {
			*tvKeepAwake = appCfg.TVKeepAwake
		}
		if !explicitFlags["tv-close-on-exit"] {
			*tvCloseOnExit = appCfg.TVCloseOnExit
		}
		if appCfg.TVKeepAwakeIntervalSec > 0 {
			keepAwakeInterval = time.Duration(appCfg.TVKeepAwakeIntervalSec) * time.Second
		}
	}

	authToken := *token
	if authToken == "" && *randomToken {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			fmt.Fprintf(os.Stderr, "ttybeam: failed to generate random token: %v\n", err)
			os.Exit(1)
		}
		authToken = hex.EncodeToString(b)
	}

	if *bufferKB <= 0 {
		*bufferKB = 512
	}

	h := hub.New(*bufferKB * 1024)
	srv := server.New(server.Config{
		Bind:  *bind,
		Port:  *port,
		Token: authToken,
		Hub:   h,
	})
	if err := srv.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "ttybeam: server start failed: %v\n", err)
		os.Exit(1)
	}

	viewerURL := srv.URL()
	tvTargetURL := viewerURL
	if *tvMode == "image" {
		tvTargetURL = srv.URLWithPath("/image")
	}
	targetTVIP := *tvIP
	tvStatus := "disabled"
	if targetTVIP == "" && *tvAuto {
		tvs, err := tv.Discover(context.Background(), tv.DefaultScanTime)
		if err != nil {
			tvStatus = fmt.Sprintf("auto-scan failed (%v)", err)
		} else if len(tvs) == 0 {
			tvStatus = "auto-scan: no TVs found"
		} else {
			targetTVIP = tvs[0].IP
		}
	}
	wakeCtx, wakeCancel := context.WithCancel(context.Background())
	defer wakeCancel()

	if targetTVIP != "" && *tvCloseOnExit {
		effectiveTVPort := *tvPort
		effectiveMAC := *tvMAC
		effectiveTLS := *tvTLS
		tvPortExplicit := false
		tvTLSExplicit := false
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "tv-port":
				tvPortExplicit = true
			case "tv-tls":
				tvTLSExplicit = true
			}
		})
		if cfgDir, err := tv.DefaultConfigDir(); err == nil {
			if rec, ok := tv.LoadTVRecord(cfgDir, targetTVIP); ok {
				if effectiveMAC == "" && rec.MAC != "" {
					effectiveMAC = rec.MAC
				}
				if !tvTLSExplicit && rec.UseTLS {
					effectiveTLS = true
				}
				if !tvPortExplicit && rec.Port > 0 {
					effectiveTVPort = rec.Port
				}
			}
		}
		if effectiveTLS && !tvPortExplicit && effectiveTVPort == 3000 {
			effectiveTVPort = 3001
		}
		proto := "ws"
		if effectiveTLS {
			proto = "wss"
		}
		tvStatus = fmt.Sprintf("launching %s://%s:%d (async)", proto, targetTVIP, effectiveTVPort)

		tvCfg := tv.Config{
			IP:        targetTVIP,
			Port:      effectiveTVPort,
			MAC:       effectiveMAC,
			UseTLS:    effectiveTLS,
			TargetURL: tvTargetURL,
		}
		warnFn := func(msg string) {
			fmt.Fprintf(os.Stderr, "\r\nttybeam: %s\r\n", msg)
		}
		go func() {
			if err := tv.Launch(wakeCtx, tvCfg); err != nil {
				warnFn(fmt.Sprintf("tv launch warning: %v", err))
				if cfgDir, cerr := tv.DefaultConfigDir(); cerr != nil {
					return
				} else if rec, ok := tv.LoadTVRecord(cfgDir, targetTVIP); !ok || rec.ClientKey == "" {
					return
				}
			}
			if cfgDir, cerr := tv.DefaultConfigDir(); cerr == nil {
				if rec, ok := tv.LoadTVRecord(cfgDir, targetTVIP); ok {
					if rec.UseTLS {
						tvCfg.UseTLS = true
					}
					if rec.Port > 0 {
						tvCfg.Port = rec.Port
					}
				}
			}
			if *tvKeepAwake && wakeCtx.Err() == nil {
				tv.WatchKeepAwake(wakeCtx, tvCfg, keepAwakeInterval, warnFn)
			}
		}()
	}

	fmt.Fprintf(os.Stderr, "ttybeam %s | viewer: %s | tv: %s\n", version, viewerURL, tvStatus)

	exitCode, runErr := pty.Run(context.Background(), h)
	wakeCancel()
	if runErr != nil {
		fmt.Fprintf(os.Stderr, "ttybeam: pty error: %v\n", runErr)
	}

	if targetTVIP != "" && *tvCloseOnExit {
		closeCfg := tv.Config{
			IP:     targetTVIP,
			Port:   *tvPort,
			UseTLS: *tvTLS,
		}
		if err := tv.CloseBrowser(context.Background(), closeCfg); err != nil {
			fmt.Fprintf(os.Stderr, "ttybeam: tv close warning: %v\n", err)
		}
	}

	h.Close()
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = srv.Shutdown(shutCtx)
	cancel()

	os.Exit(exitCode)
}
