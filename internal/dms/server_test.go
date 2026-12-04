package dms

import (
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/media"
)

func newTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "剧集 & 'SP'"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "电影 A&B.mkv"), []byte(strings.Repeat("x", 10000)), 0o644))
	must(os.WriteFile(filepath.Join(dir, "电影 A&B.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\n你好\n"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "ep10.mp4"), []byte("0123456789"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "ep2.mp4"), []byte("0123456789"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("ignored"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "song.flac"), []byte("fLaC"), 0o644))

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	shares := []config.Share{{Path: dir, Name: "test"}}
	dev := &Device{UUID: "12345678-1234-4234-8234-123456789abc", FriendlyName: "测试 & <服务器>", Version: "test", BootID: 1}
	srv := NewServer(dev, media.NewTree(dev.FriendlyName, shares, log), shares, log)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, dir
}

func soapCall(t *testing.T, url, service, action, args string) (int, string) {
	t.Helper()
	body := `<?xml version="1.0" encoding="utf-8"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
<s:Body><u:` + action + ` xmlns:u="` + service + `">` + args + `</u:` + action + `></s:Body></s:Envelope>`
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPACTION", `"`+service+`#`+action+`"`)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

type browseResult struct {
	Result         string `xml:"Body>BrowseResponse>Result"`
	NumberReturned int    `xml:"Body>BrowseResponse>NumberReturned"`
	TotalMatches   int    `xml:"Body>BrowseResponse>TotalMatches"`
}

type didl struct {
	Containers []struct {
		ID    string `xml:"id,attr"`
		Title string `xml:"title"`
		Class string `xml:"class"`
	} `xml:"container"`
	Items []struct {
		ID       string `xml:"id,attr"`
		ParentID string `xml:"parentID,attr"`
		Title    string `xml:"title"`
		Class    string `xml:"class"`
		Res      []struct {
			ProtocolInfo string `xml:"protocolInfo,attr"`
			Size         string `xml:"size,attr"`
			URL          string `xml:",chardata"`
		} `xml:"res"`
	} `xml:"item"`
}

func browse(t *testing.T, ts *httptest.Server, id, flag string, start, count int) (browseResult, didl) {
	t.Helper()
	code, body := soapCall(t, ts.URL+"/ctl/ContentDirectory", CDSType, "Browse",
		fmt.Sprintf("<ObjectID>%s</ObjectID><BrowseFlag>%s</BrowseFlag><Filter>*</Filter>"+
			"<StartingIndex>%d</StartingIndex><RequestedCount>%d</RequestedCount><SortCriteria></SortCriteria>",
			id, flag, start, count))
	if code != 200 {
		t.Fatalf("Browse %s: HTTP %d: %s", id, code, body)
	}
	var br browseResult
	if err := xml.Unmarshal([]byte(body), &br); err != nil {
		t.Fatalf("SOAP response is not XML: %v\n%s", err, body)
	}
	var d didl
	if err := xml.Unmarshal([]byte(br.Result), &d); err != nil {
		t.Fatalf("DIDL is not XML: %v\n%s", err, br.Result)
	}
	return br, d
}

func TestBrowseRoot(t *testing.T) {
	ts, _ := newTestServer(t)
	br, d := browse(t, ts, "0", "BrowseDirectChildren", 0, 0)
	if br.TotalMatches != 5 || br.NumberReturned != 5 {
		t.Fatalf("want 5 objects (1 folder + 4 media, no .txt/.srt), got total=%d returned=%d", br.TotalMatches, br.NumberReturned)
	}
	if len(d.Containers) != 1 || d.Containers[0].Title != "剧集 & 'SP'" || d.Containers[0].Class != "object.container.storageFolder" {
		t.Fatalf("bad container: %+v", d.Containers)
	}
	var titles []string
	for _, it := range d.Items {
		titles = append(titles, it.Title)
	}
	if got := strings.Join(titles, "|"); got != "ep2|ep10|song|电影 A&B" {
		t.Fatalf("natural order: got %s", got)
	}
	mkv := d.Items[3]
	if mkv.Class != "object.item.videoItem" {
		t.Fatalf("class %s", mkv.Class)
	}
	if len(mkv.Res) != 2 {
		t.Fatalf("want media + subtitle res, got %+v", mkv.Res)
	}
	if mkv.Res[0].Size != "10000" || !strings.Contains(mkv.Res[0].ProtocolInfo, "video/x-matroska:DLNA.ORG_OP=01;DLNA.ORG_CI=0") {
		t.Fatalf("bad res: %+v", mkv.Res[0])
	}
	if !strings.HasPrefix(mkv.Res[0].URL, ts.URL+"/media/") || !strings.HasSuffix(mkv.Res[0].URL, ".mkv") {
		t.Fatalf("bad url %s", mkv.Res[0].URL)
	}
	if d.Items[2].Class != "object.item.audioItem.musicTrack" {
		t.Fatalf("flac class %s", d.Items[2].Class)
	}
}

func TestBrowsePagingAndMetadata(t *testing.T) {
	ts, _ := newTestServer(t)
	br, d := browse(t, ts, "0", "BrowseDirectChildren", 1, 2)
	if br.TotalMatches != 5 || br.NumberReturned != 2 || len(d.Items) != 2 || d.Items[0].Title != "ep2" {
		t.Fatalf("paging: %+v %+v", br, d)
	}
	_, d = browse(t, ts, "0", "BrowseDirectChildren", 99, 0)
	if len(d.Items)+len(d.Containers) != 0 {
		t.Fatal("start past end should return nothing")
	}

	_, d = browse(t, ts, "0", "BrowseMetadata", 0, 0)
	if len(d.Containers) != 1 || d.Containers[0].ID != "0" || d.Containers[0].Title != "测试 & <服务器>" {
		t.Fatalf("root metadata: %+v", d.Containers)
	}
	_, all := browse(t, ts, "0", "BrowseDirectChildren", 0, 0)
	item := all.Items[0]
	_, d = browse(t, ts, item.ID, "BrowseMetadata", 0, 0)
	if len(d.Items) != 1 || d.Items[0].ID != item.ID || d.Items[0].ParentID != "0" {
		t.Fatalf("item metadata: %+v", d.Items)
	}
}

func TestBrowseUnknownObject(t *testing.T) {
	ts, _ := newTestServer(t)
	code, body := soapCall(t, ts.URL+"/ctl/ContentDirectory", CDSType, "Browse",
		"<ObjectID>nope</ObjectID><BrowseFlag>BrowseDirectChildren</BrowseFlag><Filter>*</Filter><StartingIndex>0</StartingIndex><RequestedCount>0</RequestedCount><SortCriteria></SortCriteria>")
	if code != 500 || !strings.Contains(body, "<errorCode>701</errorCode>") {
		t.Fatalf("want 701 fault, got %d %s", code, body)
	}
	code, body = soapCall(t, ts.URL+"/ctl/ContentDirectory", CDSType, "Frobnicate", "")
	if code != 500 || !strings.Contains(body, "<errorCode>401</errorCode>") {
		t.Fatalf("want 401 fault, got %d %s", code, body)
	}
}

func TestConnectionManager(t *testing.T) {
	ts, _ := newTestServer(t)
	code, body := soapCall(t, ts.URL+"/ctl/ConnectionManager", CMSType, "GetProtocolInfo", "")
	if code != 200 || !strings.Contains(body, "http-get:*:video/x-matroska:*") {
		t.Fatalf("GetProtocolInfo: %d %s", code, body)
	}
	code, body = soapCall(t, ts.URL+"/ctl/ConnectionManager", CMSType, "GetCurrentConnectionIDs", "")
	if code != 200 || !strings.Contains(body, "<ConnectionIDs>0</ConnectionIDs>") {
		t.Fatalf("GetCurrentConnectionIDs: %d %s", code, body)
	}
}

func TestDescriptions(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, p := range []string{"/desc.xml", "/scpd/ContentDirectory.xml", "/scpd/ConnectionManager.xml"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d", p, resp.StatusCode)
		}
		var v struct{ XMLName xml.Name }
		if err := xml.Unmarshal(b, &v); err != nil {
			t.Fatalf("%s is not valid XML: %v", p, err)
		}
		if p == "/desc.xml" && !strings.Contains(string(b), "<friendlyName>测试 &amp; &lt;服务器&gt;</friendlyName>") {
			t.Fatalf("friendlyName not escaped:\n%s", b)
		}
	}
}

func mediaURLs(t *testing.T, ts *httptest.Server) (mkv, sub string) {
	_, d := browse(t, ts, "0", "BrowseDirectChildren", 0, 0)
	for _, it := range d.Items {
		if strings.HasSuffix(it.Res[0].URL, ".mkv") {
			return it.Res[0].URL, it.Res[1].URL
		}
	}
	t.Fatal("mkv not found")
	return
}

func TestMediaRangeAndDLNAHeaders(t *testing.T) {
	ts, _ := newTestServer(t)
	mkv, sub := mediaURLs(t, ts)

	get := func(method, url string, hdr map[string]string) *http.Response {
		req, _ := http.NewRequest(method, url, nil)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	// full GET + DLNA headers, names exactly as DLNA spells them
	resp := get("GET", mkv, map[string]string{"getcontentFeatures.dlna.org": "1", "getCaptionInfo.sec": "1"})
	if resp.StatusCode != 200 || resp.ContentLength != 10000 || resp.Header.Get("Content-Type") != "video/x-matroska" {
		t.Fatalf("full GET: %d len=%d ct=%s", resp.StatusCode, resp.ContentLength, resp.Header.Get("Content-Type"))
	}
	if resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Fatal("missing Accept-Ranges")
	}
	// The Go client canonicalizes header names when parsing, so check the raw
	// bytes on the wire for DLNA's exact spelling.
	raw := rawHead(t, ts, strings.TrimPrefix(mkv, ts.URL), "getcontentFeatures.dlna.org: 1\r\ngetCaptionInfo.sec: 1\r\n")
	for _, want := range []string{
		"\r\ncontentFeatures.dlna.org: DLNA.ORG_OP=01;DLNA.ORG_CI=0;DLNA.ORG_FLAGS=0170",
		"\r\ntransferMode.dlna.org: Streaming\r\n",
		"\r\nCaptionInfo.sec: " + sub + "\r\n",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("response head missing %q:\n%s", want, raw)
		}
	}

	cases := []struct {
		rng, contentRange string
		code, n           int
	}{
		{"bytes=0-1023", "bytes 0-1023/10000", 206, 1024},
		{"bytes=9000-", "bytes 9000-9999/10000", 206, 1000},
		{"bytes=-500", "bytes 9500-9999/10000", 206, 500},
		{"bytes=20000-", "bytes */10000", 416, -1},
	}
	for _, c := range cases {
		resp := get("GET", mkv, map[string]string{"Range": c.rng})
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != c.code || resp.Header.Get("Content-Range") != c.contentRange {
			t.Fatalf("%s: got %d %q", c.rng, resp.StatusCode, resp.Header.Get("Content-Range"))
		}
		if c.n >= 0 && len(b) != c.n {
			t.Fatalf("%s: got %d bytes", c.rng, len(b))
		}
	}

	resp = get("HEAD", mkv, nil)
	if resp.StatusCode != 200 || resp.ContentLength != 10000 {
		t.Fatalf("HEAD: %d %d", resp.StatusCode, resp.ContentLength)
	}
	resp = get("GET", mkv, map[string]string{"TimeSeekRange.dlna.org": "npt=10-"})
	if resp.StatusCode != 406 {
		t.Fatalf("TimeSeekRange: want 406, got %d", resp.StatusCode)
	}
	resp = get("GET", sub, nil)
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/srt" || !strings.Contains(string(b), "你好") {
		t.Fatalf("subtitle: %d %s %q", resp.StatusCode, resp.Header.Get("Content-Type"), b)
	}
	resp = get("GET", ts.URL+"/media/deadbeefdeadbeef.mkv", nil)
	if resp.StatusCode != 404 {
		t.Fatalf("unknown media: %d", resp.StatusCode)
	}
}

// rawHead sends a HEAD request over a plain TCP connection and returns the
// response head exactly as written by the server.
func rawHead(t *testing.T, ts *httptest.Server, path, extra string) string {
	t.Helper()
	c, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "HEAD %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n%s\r\n", path, ts.Listener.Addr(), extra)
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestSubscribe(t *testing.T) {
	ts, _ := newTestServer(t)
	got := make(chan string, 1)
	cb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Method + " " + r.Header.Get("SID") + " " + string(b)
	}))
	defer cb.Close()

	req, _ := http.NewRequest("SUBSCRIBE", ts.URL+"/evt/ContentDirectory", nil)
	req.Header.Set("CALLBACK", "<"+cb.URL+"/cb>")
	req.Header.Set("NT", "upnp:event")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	sid := resp.Header.Get("SID")
	if resp.StatusCode != 200 || !strings.HasPrefix(sid, "uuid:") || resp.Header.Get("TIMEOUT") != "Second-1800" {
		t.Fatalf("SUBSCRIBE: %d %v", resp.StatusCode, resp.Header)
	}
	ev := <-got
	if !strings.HasPrefix(ev, "NOTIFY "+sid+" ") || !strings.Contains(ev, "<SystemUpdateID>1</SystemUpdateID>") {
		t.Fatalf("initial event: %s", ev)
	}
}
