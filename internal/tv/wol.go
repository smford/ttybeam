package tv

import (
	"fmt"
	"net"
)

// BuildMagicPacket constructs a 102-byte Wake-on-LAN magic packet for macStr.
func BuildMagicPacket(macStr string) ([]byte, error) {
	hw, err := net.ParseMAC(macStr)
	if err != nil {
		return nil, fmt.Errorf("invalid MAC %q: %w", macStr, err)
	}
	if len(hw) != 6 {
		return nil, fmt.Errorf("expected 6-byte MAC, got %d bytes", len(hw))
	}
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xff
	}
	for i := 1; i <= 16; i++ {
		copy(pkt[i*6:], hw)
	}
	return pkt, nil
}

// SendWoL broadcasts a Wake-on-LAN magic packet on UDP port 9.
func SendWoL(macStr string) error {
	pkt, err := BuildMagicPacket(macStr)
	if err != nil {
		return err
	}
	addr := &net.UDPAddr{IP: net.IPv4bcast, Port: 9}
	conn, err := net.DialUDP("udp4", nil, addr)
	if err != nil {
		return fmt.Errorf("dial WoL broadcast: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Write(pkt); err != nil {
		return fmt.Errorf("send WoL packet: %w", err)
	}
	return nil
}
