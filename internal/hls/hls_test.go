package hls

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// Shaped like a video app's playlist: two adverts and an intro before the
// episode, each with its own timestamps.
const spliced = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-TARGETDURATION:15
#EXTINF:10.000000,
http://cdn.example/ad1-1.ts?k=1
#EXTINF:5.000000,
ad1-2.ts
#EXT-X-DISCONTINUITY
#EXT-X-KEY:METHOD=AES-128,URI="key1"
#EXTINF:10.000000,
ad2-1.ts
#EXT-X-DISCONTINUITY
#EXTINF:12.000000,
/head/1.ts
#EXT-X-DISCONTINUITY
#EXT-X-KEY:METHOD=NONE
#EXTINF:8.000000,
main/1.ts
#EXTINF:11.000000,
main/2.ts
#EXT-X-ENDLIST
`

func TestSplit(t *testing.T) {
	base, _ := url.Parse("http://192.168.1.2:4455/src1/list/m3u8?vid=1")
	parts, err := Split(base, []byte(spliced))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:15\n#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXTINF:10.000000,\nhttp://cdn.example/ad1-1.ts?k=1\n#EXTINF:5.000000,\nhttp://192.168.1.2:4455/src1/list/ad1-2.ts\n#EXT-X-ENDLIST\n",
		"#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:15\n#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXT-X-KEY:METHOD=AES-128,URI=\"http://192.168.1.2:4455/src1/list/key1\"\n#EXTINF:10.000000,\nhttp://192.168.1.2:4455/src1/list/ad2-1.ts\n#EXT-X-ENDLIST\n",
		// The key carries over the discontinuity.
		"#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:15\n#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXT-X-KEY:METHOD=AES-128,URI=\"http://192.168.1.2:4455/src1/list/key1\"\n#EXTINF:12.000000,\nhttp://192.168.1.2:4455/head/1.ts\n#EXT-X-ENDLIST\n",
		"#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:15\n#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXT-X-KEY:METHOD=AES-128,URI=\"http://192.168.1.2:4455/src1/list/key1\"\n#EXT-X-KEY:METHOD=NONE\n" +
			"#EXTINF:8.000000,\nhttp://192.168.1.2:4455/src1/list/main/1.ts\n#EXTINF:11.000000,\nhttp://192.168.1.2:4455/src1/list/main/2.ts\n#EXT-X-ENDLIST\n",
	}
	if len(parts) != len(want) {
		t.Fatalf("got %d parts, want %d", len(parts), len(want))
	}
	for i := range want {
		if string(parts[i]) != want[i] {
			t.Errorf("part %d:\n%s\nwant:\n%s", i, parts[i], want[i])
		}
	}
}

func TestSplitLeavesOthersAlone(t *testing.T) {
	base, _ := url.Parse("http://h/a.m3u8")
	for name, body := range map[string]string{
		"no discontinuity": "#EXTM3U\n#EXTINF:5,\na.ts\n#EXTINF:5,\nb.ts\n#EXT-X-ENDLIST\n",
		"live":             "#EXTM3U\n#EXTINF:5,\na.ts\n#EXT-X-DISCONTINUITY\n#EXTINF:5,\nb.ts\n",
		"master":           "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nv.m3u8\n",
		// A leading discontinuity splits nothing off.
		"leading tag": "#EXTM3U\n#EXT-X-DISCONTINUITY\n#EXTINF:5,\na.ts\n#EXT-X-ENDLIST\n",
	} {
		if parts, err := Split(base, []byte(body)); err == nil {
			t.Errorf("%s: split into %d parts", name, len(parts))
		}
	}
}

func TestBestVariant(t *testing.T) {
	base, _ := url.Parse("http://h/dir/master.m3u8")
	got, ok := bestVariant(base, []byte("#EXTM3U\n"+
		"#EXT-X-STREAM-INF:BANDWIDTH=800000,CODECS=\"avc1.4d401f,mp4a.40.2\",RESOLUTION=640x360\nlow.m3u8\n"+
		"#EXT-X-STREAM-INF:BANDWIDTH=2500000,RESOLUTION=1280x720\nhd/index.m3u8\n"))
	if !ok || got != "http://h/dir/hd/index.m3u8" {
		t.Errorf("got %q %v", got, ok)
	}
	if _, ok := bestVariant(base, []byte("#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",URI=\"a.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=1,AUDIO=\"a\"\nv.m3u8\n")); ok {
		t.Error("split a master playlist with separate audio")
	}
}

func TestRewrite(t *testing.T) {
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1\nlist/m3u8\n")
		case "/list/m3u8":
			io.WriteString(w, spliced)
		case "/plain.m3u8":
			io.WriteString(w, "#EXTM3U\n#EXTINF:5,\na.ts\n#EXT-X-ENDLIST\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer src.Close()

	mux := http.NewServeMux()
	local := httptest.NewServer(mux)
	defer local.Close()
	s := New(local.URL, slog.New(slog.DiscardHandler))
	s.Register(mux)

	for _, uri := range []string{src.URL + "/video.mp4", src.URL + "/plain.m3u8", src.URL + "/missing.m3u8"} {
		if got := s.Rewrite(context.Background(), uri); got != uri {
			t.Errorf("%s rewritten to %s", uri, got)
		}
	}

	got := s.Rewrite(context.Background(), src.URL+"/master.m3u8")
	if !strings.HasPrefix(got, "edl://") {
		t.Fatalf("not rewritten: %s", got)
	}
	entries := strings.Split(strings.TrimPrefix(got, "edl://"), ";")
	if len(entries) != 4 {
		t.Fatalf("%d entries: %s", len(entries), got)
	}
	// Each entry is %len%url; fetch the last part as mpv would.
	last := entries[3]
	u := last[strings.Index(last[1:], "%")+2:]
	if want := "%" + strconv.Itoa(len(u)) + "%"; !strings.HasPrefix(last, want) {
		t.Errorf("bad length prefix in %q", last)
	}
	resp, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), src.URL+"/list/main/2.ts") {
		t.Errorf("part 3:\n%s", body)
	}
	if r, _ := http.Get(local.URL + Path + "99/0.m3u8"); r.StatusCode != http.StatusNotFound {
		t.Errorf("unknown set: %s", r.Status)
	}
}
