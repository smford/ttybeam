package tv

import "testing"

func TestParseSSDPResponse(t *testing.T) {
	rawLG := "HTTP/1.1 200 OK\r\n" +
		"CACHE-CONTROL: max-age=1800\r\n" +
		"LOCATION: http://192.168.1.50:1945/\r\n" +
		"SERVER: Linux/4.4.84 UPnP/1.0 LGE WebOS TV/1.0\r\n" +
		"ST: urn:lge-com:service:webos-second-screen:1\r\n" +
		"USN: uuid:1234::urn:lge-com:service:webos-second-screen:1\r\n\r\n"

	got, ok := ParseSSDPResponse(rawLG, "192.168.1.50")
	if !ok {
		t.Fatal("expected LG webOS SSDP response to match")
	}
	if got.IP != "192.168.1.50" {
		t.Fatalf("IP = %q, want 192.168.1.50", got.IP)
	}
	if got.Location != "http://192.168.1.50:1945/" {
		t.Fatalf("Location = %q", got.Location)
	}

	rawOther := "HTTP/1.1 200 OK\r\n" +
		"SERVER: Linux/5.0 UPnP/1.0 Sonos/1.0\r\n" +
		"ST: urn:schemas-upnp-org:device:ZonePlayer:1\r\n\r\n"
	if _, ok := ParseSSDPResponse(rawOther, "192.168.1.99"); ok {
		t.Fatal("expected non-LG SSDP response to be ignored")
	}
}
