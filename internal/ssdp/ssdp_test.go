package ssdp

import (
	"strings"
	"testing"
)

func testConfig() *Config {
	return &Config{Devices: []Device{{
		UUID:         "u1",
		DeviceType:   "urn:schemas-upnp-org:device:MediaServer:1",
		ServiceTypes: []string{"urn:schemas-upnp-org:service:ContentDirectory:1", "urn:schemas-upnp-org:service:ConnectionManager:1"},
		DescPath:     "/desc.xml",
	}}}
}

func TestMatchTwoDevices(t *testing.T) {
	c := testConfig()
	c.Devices = append(c.Devices, Device{
		UUID:       "u2",
		DeviceType: "urn:schemas-upnp-org:device:MediaRenderer:1",
		ServiceTypes: []string{"urn:schemas-upnp-org:service:AVTransport:1", "urn:schemas-upnp-org:service:RenderingControl:1",
			"urn:schemas-upnp-org:service:ConnectionManager:1"},
		DescPath: "/dmr/desc.xml",
	})
	ts := c.targets()
	if got := match(ts, "ssdp:all"); len(got) != 11 {
		t.Fatalf("ssdp:all: %d", len(got))
	}
	if got := match(ts, "upnp:rootdevice"); len(got) != 2 || got[1].descPath != "/dmr/desc.xml" {
		t.Fatalf("rootdevice: %+v", got)
	}
	// ConnectionManager is offered by both devices.
	if got := match(ts, "urn:schemas-upnp-org:service:ConnectionManager:1"); len(got) != 2 {
		t.Fatalf("CM: %+v", got)
	}
	got := match(ts, "urn:schemas-upnp-org:device:MediaRenderer:1")
	if len(got) != 1 || got[0].usn != "uuid:u2::urn:schemas-upnp-org:device:MediaRenderer:1" || got[0].descPath != "/dmr/desc.xml" {
		t.Fatalf("renderer: %+v", got)
	}
}

func TestMatch(t *testing.T) {
	ts := testConfig().targets()
	cases := []struct {
		st      string
		n       int
		wantST  string
		wantUSN string
	}{
		{"ssdp:all", 5, "upnp:rootdevice", "uuid:u1::upnp:rootdevice"},
		{"upnp:rootdevice", 1, "upnp:rootdevice", "uuid:u1::upnp:rootdevice"},
		{"uuid:u1", 1, "uuid:u1", "uuid:u1"},
		{"uuid:other", 0, "", ""},
		{"urn:schemas-upnp-org:device:MediaServer:1", 1, "urn:schemas-upnp-org:device:MediaServer:1", "uuid:u1::urn:schemas-upnp-org:device:MediaServer:1"},
		{"urn:schemas-upnp-org:device:MediaServer:2", 0, "", ""},
		{"urn:schemas-upnp-org:service:ContentDirectory:1", 1, "urn:schemas-upnp-org:service:ContentDirectory:1", "uuid:u1::urn:schemas-upnp-org:service:ContentDirectory:1"},
		{"urn:schemas-upnp-org:device:MediaRenderer:1", 0, "", ""},
		{" ssdp:all ", 5, "upnp:rootdevice", "uuid:u1::upnp:rootdevice"},
	}
	for _, c := range cases {
		got := match(ts, c.st)
		if len(got) != c.n {
			t.Errorf("%q: got %d targets", c.st, len(got))
			continue
		}
		if c.n > 0 && (got[0].nt != c.wantST || got[0].usn != c.wantUSN) {
			t.Errorf("%q: got %+v", c.st, got[0])
		}
	}
}

func TestParseRequest(t *testing.T) {
	for _, raw := range []string{
		"M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: ssdp:all\r\n\r\n",
		"M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: ssdp:all\r\n", // no blank line
		"M-SEARCH * HTTP/1.1\nHost: 239.255.255.250:1900\nMan: \"ssdp:discover\"\nmx: 2\nst: ssdp:all\n\n",         // LF only, odd case
	} {
		req, err := parseRequest([]byte(raw))
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if req.Method != "M-SEARCH" || req.Header.Get("ST") != "ssdp:all" || req.Header.Get("MX") != "2" ||
			!strings.Contains(req.Header.Get("MAN"), "ssdp:discover") {
			t.Fatalf("%q: %+v", raw, req.Header)
		}
	}
}

func TestMessages(t *testing.T) {
	c := testConfig()
	c.HTTPPort, c.Server, c.BootID, c.ConfigID, c.MaxAge = 8200, "S", 7, 1, 1800
	s := &Server{cfg: *c}
	tg := c.targets()[2]
	alive := string(s.alive([]byte{192, 168, 6, 10}, tg))
	for _, want := range []string{"NOTIFY * HTTP/1.1\r\n", "LOCATION: http://192.168.6.10:8200/desc.xml\r\n", "NTS: ssdp:alive\r\n",
		"NT: urn:schemas-upnp-org:device:MediaServer:1\r\n", "USN: uuid:u1::urn:schemas-upnp-org:device:MediaServer:1\r\n",
		"BOOTID.UPNP.ORG: 7\r\n", "CACHE-CONTROL: max-age=1800\r\n"} {
		if !strings.Contains(alive, want) {
			t.Errorf("alive missing %q:\n%s", want, alive)
		}
	}
	if !strings.HasSuffix(alive, "\r\n\r\n") {
		t.Error("alive must end with a blank line")
	}
	resp := string(s.response([]byte{10, 0, 0, 6}, tg))
	for _, want := range []string{"HTTP/1.1 200 OK\r\n", "EXT:\r\n", "ST: urn:schemas-upnp-org:device:MediaServer:1\r\n", "LOCATION: http://10.0.0.6:8200/desc.xml\r\n"} {
		if !strings.Contains(resp, want) {
			t.Errorf("response missing %q:\n%s", want, resp)
		}
	}
	bye := string(s.byebye(tg))
	if !strings.Contains(bye, "NTS: ssdp:byebye\r\n") || strings.Contains(bye, "LOCATION") {
		t.Errorf("bad byebye:\n%s", bye)
	}
}
