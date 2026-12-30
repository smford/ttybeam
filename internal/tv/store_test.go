package tv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveAndLoadTVRecordMergesFields(t *testing.T) {
	dir := t.TempDir()

	if err := SaveTVRecord(dir, TVRecord{
		IP:           "192.168.1.50",
		MAC:          "aa:bb:cc:d:ee:ff",
		FriendlyName: "Living Room TV",
	}); err != nil {
		t.Fatalf("SaveTVRecord scan fields: %v", err)
	}

	if err := SaveTVRecord(dir, TVRecord{
		IP:        "192.168.1.50",
		ClientKey: "key-123",
		Port:      3001,
		UseTLS:    true,
	}); err != nil {
		t.Fatalf("SaveTVRecord connection fields: %v", err)
	}

	rec, ok := LoadTVRecord(dir, "192.168.1.50")
	if !ok {
		t.Fatal("expected TVRecord to exist")
	}
	if rec.MAC != "aa:bb:cc:0d:ee:ff" {
		t.Fatalf("expected normalized MAC aa:bb:cc:0d:ee:ff, got %q", rec.MAC)
	}
	if rec.FriendlyName != "Living Room TV" {
		t.Fatalf("expected FriendlyName preserved, got %q", rec.FriendlyName)
	}
	if rec.ClientKey != "key-123" {
		t.Fatalf("expected ClientKey key-123, got %q", rec.ClientKey)
	}
	if rec.Port != 3001 || !rec.UseTLS {
		t.Fatalf("expected Port=3001 UseTLS=true, got Port=%d UseTLS=%v", rec.Port, rec.UseTLS)
	}
}

func TestParseProcNetARP(t *testing.T) {
	sample := `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.1      0x1         0x2         94:2a:6f:18:ae:37     *        eth0
192.168.1.50     0x1         0x2         aa:bb:cc:dd:ee:ff     *        eth0
192.168.1.99     0x1         0x0         00:00:00:00:00:00     *        eth0
`
	if got := parseProcNetARP(sample, "192.168.1.50"); got != "aa:bb:cc:dd:ee:ff" {
		t.Fatalf("expected aa:bb:cc:dd:ee:ff, got %q", got)
	}
	if got := parseProcNetARP(sample, "192.168.1.99"); got != "" {
		t.Fatalf("expected empty MAC for zero address, got %q", got)
	}
}

func TestParseBSDARPOutput(t *testing.T) {
	sample := `? (192.168.1.11) at 8e:7e:7e:0:48:a8 on en0 ifscope [ethernet]
localhost.localdomain (192.168.1.80) at (incomplete) on en0 ifscope [ethernet]
`
	if got := parseBSDARPOutput(sample, "192.168.1.11"); got != "8e:7e:7e:00:48:a8" {
		t.Fatalf("expected 8e:7e:7e:00:48:a8, got %q", got)
	}
	if got := parseBSDARPOutput(sample, "192.168.1.80"); got != "" {
		t.Fatalf("expected empty MAC for incomplete entry, got %q", got)
	}
}

func TestListTVRecords(t *testing.T) {
	dir := t.TempDir()
	_ = SaveTVRecord(dir, TVRecord{IP: "192.168.1.60", FriendlyName: "Bedroom TV"})
	_ = SaveTVRecord(dir, TVRecord{IP: "192.168.1.50", ClientKey: "key-1", MAC: "aa:bb:cc:dd:ee:ff"})

	recs := ListTVRecords(dir)
	if len(recs) != 2 {
		t.Fatalf("expected 2 records, got %d", len(recs))
	}
	if recs[0].IP != "192.168.1.50" || recs[0].ClientKey != "key-1" {
		t.Fatalf("unexpected first record: %+v", recs[0])
	}
	if recs[1].IP != "192.168.1.60" || recs[1].ClientKey != "" {
		t.Fatalf("unexpected second record: %+v", recs[1])
	}
}

func TestLoadOrCreateAppConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := LoadOrCreateAppConfig(dir)
	if cfg.TVMode != "image" || !cfg.TVKeepAwake || cfg.TVKeepAwakeIntervalSec != 15 || !cfg.TVCloseOnExit {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err != nil {
		t.Fatalf("expected config.json to be created: %v", err)
	}
}

func TestDefaultConfigDir(t *testing.T) {
	t.Setenv("TTYBEAM_PATH", "")
	dir, err := DefaultConfigDir()
	if err != nil {
		t.Fatalf("DefaultConfigDir failed: %v", err)
	}
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, ".ttybeam")
	if dir != want {
		t.Fatalf("expected %q, got %q", want, dir)
	}

	custom := t.TempDir()
	t.Setenv("TTYBEAM_PATH", custom)
	dir, err = DefaultConfigDir()
	if err != nil {
		t.Fatalf("DefaultConfigDir with TTYBEAM_PATH failed: %v", err)
	}
	if dir != custom {
		t.Fatalf("expected %q, got %q", custom, dir)
	}
}
