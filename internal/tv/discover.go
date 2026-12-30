package tv

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	ssdpMulticastAddr = "239.255.255.250:1900"
	DefaultScanTime   = 2 * time.Second
)

// DiscoveredTV represents an LG webOS TV found via SSDP.
type DiscoveredTV struct {
	IP           string
	MAC          string
	FriendlyName string
	Server       string
	Location     string
	ST           string
}

// Discover sends SSDP M-SEARCH probes on the local network and returns
// deduplicated LG webOS TVs that respond before timeout or ctx cancellation.
func Discover(ctx context.Context, timeout time.Duration) ([]DiscoveredTV, error) {
	if timeout <= 0 {
		timeout = DefaultScanTime
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	dst, err := net.ResolveUDPAddr("udp4", ssdpMulticastAddr)
	if err != nil {
		return nil, err
	}

	targets := []string{
		"urn:lge-com:service:webos-second-screen:1",
		"urn:schemas-upnp-org:device:MediaRenderer:1",
	}
	for _, st := range targets {
		req := "M-SEARCH * HTTP/1.1\r\n" +
			"HOST: 239.255.255.250:1900\r\n" +
			"MAN: \"ssdp:discover\"\r\n" +
			"MX: 1\r\n" +
			"ST: " + st + "\r\n\r\n"
		_, _ = conn.WriteTo([]byte(req), dst)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	}

	found := make(map[string]DiscoveredTV)
	buf := make([]byte, 4096)
	for {
		n, raddr, readErr := conn.ReadFrom(buf)
		if n > 0 {
			remoteIP := ""
			if udpAddr, ok := raddr.(*net.UDPAddr); ok && udpAddr.IP != nil {
				remoteIP = udpAddr.IP.String()
			}
			if tv, ok := ParseSSDPResponse(string(buf[:n]), remoteIP); ok {
				if existing, exists := found[tv.IP]; !exists || (existing.Location == "" && tv.Location != "") {
					found[tv.IP] = tv
				}
			}
		}
		if readErr != nil {
			var netErr net.Error
			if errors.As(readErr, &netErr) && netErr.Timeout() {
				break
			}
			if ctx.Err() != nil {
				break
			}
			break
		}
	}

	res := make([]DiscoveredTV, 0, len(found))
	for _, tv := range found {
		if tv.Location != "" {
			tv.FriendlyName = fetchFriendlyName(tv.Location)
		}
		tv.MAC = LookupMAC(tv.IP)
		res = append(res, tv)
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].IP < res[j].IP
	})
	return res, nil
}

// ParseSSDPResponse parses a raw SSDP HTTP response and returns true if it
// identifies an LG / webOS TV.
func ParseSSDPResponse(raw, remoteIP string) (DiscoveredTV, bool) {
	scanner := bufio.NewScanner(strings.NewReader(raw))
	if !scanner.Scan() {
		return DiscoveredTV{}, false
	}
	firstLine := strings.ToUpper(scanner.Text())
	if !strings.Contains(firstLine, "200 OK") && !strings.HasPrefix(firstLine, "NOTIFY") {
		return DiscoveredTV{}, false
	}

	headers := make(map[string]string)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			break
		}
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(line[:idx]))
		v := strings.TrimSpace(line[idx+1:])
		headers[k] = v
	}

	server := headers["server"]
	st := headers["st"]
	usn := headers["usn"]
	loc := headers["location"]

	combined := strings.ToLower(server + " " + st + " " + usn)
	if !strings.Contains(combined, "webos") && !strings.Contains(combined, "lge") && !strings.Contains(combined, "lg ") {
		return DiscoveredTV{}, false
	}

	ip := remoteIP
	if ip == "" && loc != "" {
		if u, err := url.Parse(loc); err == nil {
			ip = u.Hostname()
		}
	}
	if ip == "" {
		return DiscoveredTV{}, false
	}

	return DiscoveredTV{
		IP:       ip,
		Server:   server,
		Location: loc,
		ST:       st,
	}, true
}

func fetchFriendlyName(location string) string {
	client := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := client.Get(location) //nolint:noctx // bounded by client Timeout
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return ""
	}
	var desc struct {
		Device struct {
			FriendlyName string `xml:"friendlyName"`
		} `xml:"device"`
	}
	if err := xml.Unmarshal(body, &desc); err != nil {
		return ""
	}
	return strings.TrimSpace(desc.Device.FriendlyName)
}
