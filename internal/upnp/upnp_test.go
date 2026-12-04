package upnp

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestParseSOAPLenient(t *testing.T) {
	// No namespace prefixes, ISO-8859-1 declaration.
	r, err := ParseSOAP(strings.NewReader(`<?xml version="1.0" encoding="ISO-8859-1"?><Envelope><Body><Browse><ObjectID>0</ObjectID></Browse></Body></Envelope>`), "")
	if err != nil || r.Action != "Browse" || r.Args["ObjectID"] != "0" {
		t.Fatalf("%+v %v", r, err)
	}
	// Action only in the SOAPACTION header.
	r, err = ParseSOAP(strings.NewReader(`<s:Envelope xmlns:s="x"><s:Body></s:Body></s:Envelope>`), `"urn:schemas-upnp-org:service:ContentDirectory:1#GetSystemUpdateID"`)
	if err != nil || r.Action != "GetSystemUpdateID" {
		t.Fatalf("%+v %v", r, err)
	}
	// Escaped XML inside an argument (CurrentURIMetaData) is unescaped once.
	r, err = ParseSOAP(strings.NewReader(`<s:Envelope xmlns:s="x"><s:Body><u:SetAVTransportURI xmlns:u="y"><InstanceID>0</InstanceID><CurrentURI>http://a/b?x=1&amp;y=2</CurrentURI><CurrentURIMetaData>&lt;DIDL-Lite&gt;&lt;/DIDL-Lite&gt;</CurrentURIMetaData></u:SetAVTransportURI></s:Body></s:Envelope>`), "")
	if err != nil || r.Args["CurrentURI"] != "http://a/b?x=1&y=2" || r.Args["CurrentURIMetaData"] != "<DIDL-Lite></DIDL-Lite>" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestEscape(t *testing.T) {
	if got := Escape("a&b<c>\"d'\x01e�"); got != "a&amp;b&lt;c&gt;&quot;d&apos;e" {
		t.Fatal(got)
	}
}

func TestParseCallbacksAndTimeout(t *testing.T) {
	cbs := parseCallbacks("<http://192.168.1.5:4004/ev/1><http://10.0.0.2/x> <ftp://no>")
	if len(cbs) != 2 || cbs[0] != "http://192.168.1.5:4004/ev/1" || cbs[1] != "http://10.0.0.2/x" {
		t.Fatalf("%v", cbs)
	}
	if parseTimeout("Second-300") != 300*time.Second || parseTimeout("Second-infinite") != defaultTimeout ||
		parseTimeout("Second-99999") != maxTimeout || parseTimeout("") != defaultTimeout {
		t.Fatal("timeout parsing")
	}
}

func TestSubscriptionsLifecycle(t *testing.T) {
	got := make(chan *http.Request, 10)
	bodies := make(chan string, 10)
	cb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r
		bodies <- string(b)
	}))
	defer cb.Close()

	subs := NewSubscriptions(slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subs.Handle(w, r, func() []KV { return []KV{{"LastChange", "<Event>initial</Event>"}} })
	}))
	defer srv.Close()

	do := func(method string, hdr map[string]string) *http.Response {
		req, _ := http.NewRequest(method, srv.URL, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	resp := do("SUBSCRIBE", map[string]string{"CALLBACK": "<" + cb.URL + "/x>", "NT": "upnp:event", "TIMEOUT": "Second-300"})
	sid := resp.Header.Get("SID")
	if resp.StatusCode != 200 || !strings.HasPrefix(sid, "uuid:") || resp.Header.Get("TIMEOUT") != "Second-300" {
		t.Fatalf("subscribe: %d %v", resp.StatusCode, resp.Header)
	}
	r := <-got
	body := <-bodies
	if r.Method != "NOTIFY" || r.Header.Get("SID") != sid || r.Header.Get("SEQ") != "0" || r.Header.Get("NT") != "upnp:event" ||
		!strings.Contains(body, "<LastChange>&lt;Event&gt;initial&lt;/Event&gt;</LastChange>") {
		t.Fatalf("initial event: %s %v %s", r.Method, r.Header, body)
	}

	subs.Notify([]KV{{"LastChange", "second"}})
	r = <-got
	if r.Header.Get("SEQ") != "1" || !strings.Contains(<-bodies, "second") {
		t.Fatalf("second event SEQ=%s", r.Header.Get("SEQ"))
	}

	if resp := do("SUBSCRIBE", map[string]string{"SID": sid, "TIMEOUT": "Second-600"}); resp.StatusCode != 200 || resp.Header.Get("TIMEOUT") != "Second-600" {
		t.Fatalf("renew: %d %v", resp.StatusCode, resp.Header)
	}
	if resp := do("SUBSCRIBE", map[string]string{"SID": "uuid:unknown"}); resp.StatusCode != 412 {
		t.Fatalf("renew unknown: %d", resp.StatusCode)
	}
	if resp := do("SUBSCRIBE", map[string]string{"NT": "upnp:event"}); resp.StatusCode != 412 {
		t.Fatalf("no callback: %d", resp.StatusCode)
	}
	if resp := do("UNSUBSCRIBE", map[string]string{"SID": sid}); resp.StatusCode != 200 || subs.Count() != 0 {
		t.Fatalf("unsubscribe: %d count=%d", resp.StatusCode, subs.Count())
	}
}
