package tv

import "testing"

func TestBuildMagicPacket(t *testing.T) {
	pkt, err := BuildMagicPacket("aa:bb:cc:dd:ee:ff")
	if err != nil {
		t.Fatalf("BuildMagicPacket failed: %v", err)
	}
	if len(pkt) != 102 {
		t.Fatalf("len = %d, want 102", len(pkt))
	}
	for i := 0; i < 6; i++ {
		if pkt[i] != 0xff {
			t.Fatalf("byte %d = %#x, want 0xff", i, pkt[i])
		}
	}
	wantMAC := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	for rep := 1; rep <= 16; rep++ {
		for j := 0; j < 6; j++ {
			if pkt[rep*6+j] != wantMAC[j] {
				t.Fatalf("mismatch at rep %d byte %d", rep, j)
			}
		}
	}

	if _, err := BuildMagicPacket("not-a-mac"); err == nil {
		t.Fatal("expected error for invalid MAC")
	}
}
