package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/smford/ttybeam/internal/tv"
)

func main() {
	var (
		port          = flag.Int("port", 3000, "listen port (defaults to 3001 when --tls is set without --port)")
		useTLS        = flag.Bool("tls", false, "enable WSS with an in-memory self-signed certificate")
		acceptDelay   = flag.Duration("accept-delay", 0, "delay before accepting pairing (e.g. 2s, 10s)")
		rejectPairing = flag.Bool("reject-pairing", false, "simulate user denying pairing on TV")
		dropAfter     = flag.Duration("drop-after", 0, "abruptly close WebSocket after duration")
		openBrowser   = flag.Bool("open-browser", false, "open received target URL in local browser")
		stateFile     = flag.String("state-file", "", "optional JSON file to persist paired client keys")
	)
	flag.Parse()

	portExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "port" {
			portExplicit = true
		}
	})
	listenPort := *port
	if *useTLS && !portExplicit {
		listenPort = 3001
	}

	handler := tv.NewMockHandler(tv.MockOptions{
		AcceptDelay:   *acceptDelay,
		RejectPairing: *rejectPairing,
		DropAfter:     *dropAfter,
		OpenBrowser:   *openBrowser,
		StateFile:     *stateFile,
		Logger:        os.Stdout,
	})

	addr := fmt.Sprintf("0.0.0.0:%d", listenPort)
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if *useTLS {
		cert, err := generateSelfSignedCert()
		if err != nil {
			log.Fatalf("generate self-signed cert: %v", err)
		}
		srv.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
		ln, err := tls.Listen("tcp", addr, srv.TLSConfig)
		if err != nil {
			log.Fatalf("listen wss %s: %v", addr, err)
		}
		fmt.Printf("[mocktv] listening on wss://%s (delay=%s reject=%v drop=%s)\n",
			addr, *acceptDelay, *rejectPairing, *dropAfter)
		log.Fatal(srv.Serve(ln))
		return
	}

	fmt.Printf("[mocktv] listening on ws://%s (delay=%s reject=%v drop=%s)\n",
		addr, *acceptDelay, *rejectPairing, *dropAfter)
	log.Fatal(srv.ListenAndServe())
}

func generateSelfSignedCert() (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "mocktv.local"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}, nil
}
