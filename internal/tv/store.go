package tv

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// TVRecord stores persisted connection, pairing, and Wake-on-LAN metadata for a TV.
type TVRecord struct {
	IP           string `json:"ip"`
	MAC          string `json:"mac,omitempty"`
	ClientKey    string `json:"client_key,omitempty"`
	FriendlyName string `json:"friendly_name,omitempty"`
	Port         int    `json:"port,omitempty"`
	UseTLS       bool   `json:"use_tls,omitempty"`
}

// DefaultConfigDir returns the configuration directory for ttybeam.
// If TTYBEAM_PATH is set, it returns that path; otherwise it uses ~/.ttybeam.
func DefaultConfigDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("TTYBEAM_PATH")); env != "" {
		return filepath.Clean(env), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", fmt.Errorf("resolve home dir: %w", err)
	}
	return filepath.Join(home, ".ttybeam"), nil
}

func loadTVStore(dir string) map[string]TVRecord {
	records := make(map[string]TVRecord)
	if dir == "" {
		return records
	}

	if data, err := os.ReadFile(filepath.Join(dir, "tvs.json")); err == nil {
		_ = json.Unmarshal(data, &records)
	}

	return records
}

// LoadTVRecord loads the stored TVRecord for tvIP from dir, if present.
func LoadTVRecord(dir, tvIP string) (TVRecord, bool) {
	if dir == "" || tvIP == "" {
		return TVRecord{}, false
	}
	records := loadTVStore(dir)
	rec, ok := records[tvIP]
	return rec, ok
}

// ListTVRecords returns all stored TVRecords from dir, sorted by IP.
func ListTVRecords(dir string) []TVRecord {
	records := loadTVStore(dir)
	out := make([]TVRecord, 0, len(records))
	for _, rec := range records {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].IP < out[j].IP
	})
	return out
}

// SaveTVRecord merges non-empty fields of rec into tvs.json.
func SaveTVRecord(dir string, rec TVRecord) error {
	if dir == "" || rec.IP == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	records := loadTVStore(dir)
	existing := records[rec.IP]
	existing.IP = rec.IP
	if rec.MAC != "" {
		if norm := normalizeMAC(rec.MAC); norm != "" {
			existing.MAC = norm
		} else {
			existing.MAC = rec.MAC
		}
	}
	if rec.ClientKey != "" {
		existing.ClientKey = rec.ClientKey
	}
	if rec.FriendlyName != "" {
		existing.FriendlyName = rec.FriendlyName
	}
	if rec.Port > 0 {
		existing.Port = rec.Port
	}
	if rec.UseTLS {
		existing.UseTLS = true
	}
	records[rec.IP] = existing

	encoded, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "tvs.json"), encoded, 0o600)
}

// LookupMAC resolves the MAC address for an IP from the local OS ARP/neighbor table.
// Returns "" if the IP is loopback, invalid, or not present in the ARP cache.
func LookupMAC(ip string) string {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	if parsed == nil || parsed.IsLoopback() {
		return ""
	}
	ipStr := parsed.String()

	if runtime.GOOS == "linux" {
		if data, err := os.ReadFile("/proc/net/arp"); err == nil {
			if mac := parseProcNetARP(string(data), ipStr); mac != "" {
				return mac
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "arp", "-n", ipStr).Output()
	if err != nil {
		return ""
	}
	return parseBSDARPOutput(string(out), ipStr)
}

func parseProcNetARP(content, targetIP string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	// Skip header line
	if !scanner.Scan() {
		return ""
	}
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 4 && fields[0] == targetIP {
			if mac := normalizeMAC(fields[3]); mac != "" {
				return mac
			}
		}
	}
	return ""
}

func parseBSDARPOutput(content, targetIP string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.Contains(line, "("+targetIP+")") {
			continue
		}
		fields := strings.Fields(line)
		for i, f := range fields {
			if f == "at" && i+1 < len(fields) {
				if mac := normalizeMAC(fields[i+1]); mac != "" {
					return mac
				}
			}
		}
	}
	return ""
}

func normalizeMAC(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "(incomplete)" {
		return ""
	}
	parts := strings.Split(raw, ":")
	if len(parts) == 6 {
		for i, p := range parts {
			if len(p) == 1 {
				parts[i] = "0" + p
			}
		}
		raw = strings.Join(parts, ":")
	}
	hw, err := net.ParseMAC(raw)
	if err != nil || len(hw) != 6 {
		return ""
	}
	mac := hw.String()
	if mac == "00:00:00:00:00:00" {
		return ""
	}
	return mac
}
