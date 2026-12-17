// Package hls works around HLS playlists that splice clips together with
// #EXT-X-DISCONTINUITY, such as video apps that put adverts and an intro in
// front of an episode. Each clip's timestamps start over, and FFmpeg's HLS
// demuxer (which mpv uses) ignores the tag: mpv sees the sound jump back,
// restarts playback, and the picture ends up seconds away from the sound.
//
// A Splitter cuts such a playlist at its discontinuities into one playlist
// per clip, serves them on loopback, and returns an mpv EDL that plays the
// clips back to back on one timeline. mpv opens each clip separately, so
// every clip's timestamps are its own.
package hls

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Path is the loopback URL path prefix the clip playlists are served under.
const Path = "/dmr/hls/"

const (
	maxPlaylist = 4 << 20 // bytes
	maxParts    = 32      // mpv opens every clip when loading; more is slow
	keepSets    = 2       // split playlists kept for serving
)

// Splitter splits playlists and serves the parts.
type Splitter struct {
	base   string // e.g. http://127.0.0.1:8200
	client *http.Client
	log    *slog.Logger

	mu   sync.Mutex
	seq  int
	sets map[int][][]byte
}

// New returns a Splitter whose parts are fetched by mpv from base (the
// loopback address of the HTTP server the Splitter is registered on).
func New(base string, log *slog.Logger) *Splitter {
	return &Splitter{
		base:   strings.TrimSuffix(base, "/"),
		client: &http.Client{Timeout: 5 * time.Second},
		log:    log,
		sets:   map[int][][]byte{},
	}
}

// Register serves the parts on mux.
func (s *Splitter) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET "+Path+"{set}/{part}", s.serve)
}

// Rewrite returns what mpv should load for uri: an edl:// URL when uri is a
// finished HLS playlist with discontinuities, otherwise uri itself.
func (s *Splitter) Rewrite(ctx context.Context, uri string) string {
	if !strings.Contains(strings.ToLower(uri), "m3u8") {
		return uri
	}
	parts, err := s.split(ctx, uri)
	if err != nil {
		s.log.Debug("hls: playing as is", "reason", err)
		return uri
	}
	s.mu.Lock()
	s.seq++
	id := s.seq
	s.sets[id] = parts
	delete(s.sets, id-keepSets)
	s.mu.Unlock()

	var edl strings.Builder
	edl.WriteString("edl://")
	for i := range parts {
		if i > 0 {
			edl.WriteByte(';')
		}
		u := fmt.Sprintf("%s%s%d/%d.m3u8", s.base, Path, id, i)
		fmt.Fprintf(&edl, "%%%d%%%s", len(u), u)
	}
	s.log.Info(i18n.T("播放列表由多段拼接（如广告、片头），分段播放以保持声画同步", "the playlist splices clips together (adverts, an intro): playing them clip by clip to keep sound and picture in sync"), "clips", len(parts))
	return edl.String()
}

func (s *Splitter) serve(w http.ResponseWriter, r *http.Request) {
	// The parts carry the phone's segment URLs: loopback (mpv) only.
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err != nil || !net.ParseIP(host).IsLoopback() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id, err1 := strconv.Atoi(r.PathValue("set"))
	n, err2 := strconv.Atoi(strings.TrimSuffix(r.PathValue("part"), ".m3u8"))
	s.mu.Lock()
	parts := s.sets[id]
	s.mu.Unlock()
	if err1 != nil || err2 != nil || n < 0 || n >= len(parts) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Write(parts[n])
}

func (s *Splitter) split(ctx context.Context, uri string) ([][]byte, error) {
	base, body, err := s.fetch(ctx, uri)
	if err != nil {
		return nil, err
	}
	if variant, ok := bestVariant(base, body); ok {
		if base, body, err = s.fetch(ctx, variant); err != nil {
			return nil, err
		}
	}
	return Split(base, body)
}

func (s *Splitter) fetch(ctx context.Context, uri string) (*url.URL, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "libmpv") // what mpv would send
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlaylist+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxPlaylist {
		return nil, nil, errors.New("playlist too large")
	}
	if !bytes.HasPrefix(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")), []byte("#EXTM3U")) {
		return nil, nil, errors.New("not an HLS playlist")
	}
	// Resolve against where the playlist really came from (redirects).
	return resp.Request.URL, body, nil
}

// bestVariant returns the highest-bandwidth stream of a master playlist.
// Playlists with separate audio or subtitle renditions are left to mpv.
func bestVariant(base *url.URL, body []byte) (string, bool) {
	var best string
	bestBW := -1
	next := false
	bw := 0
	for _, line := range lines(body) {
		switch {
		case strings.HasPrefix(line, "#EXT-X-MEDIA:") && strings.Contains(line, "URI="):
			return "", false
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			next, bw = true, 0
			if v, ok := attr(line, "BANDWIDTH"); ok {
				bw, _ = strconv.Atoi(v)
			}
		case next && line != "" && !strings.HasPrefix(line, "#"):
			next = false
			if bw > bestBW {
				best, bestBW = resolve(base, line), bw
			}
		}
	}
	return best, best != ""
}

// Tags that describe the whole playlist; each part gets its own copy.
var playlistTags = []string{
	"#EXT-X-VERSION", "#EXT-X-TARGETDURATION", "#EXT-X-PLAYLIST-TYPE",
	"#EXT-X-INDEPENDENT-SEGMENTS", "#EXT-X-ALLOW-CACHE",
}

// Split cuts a finished media playlist at its discontinuities into
// self-contained playlists with absolute URLs. It fails when there is
// nothing to split, or when the playlist is not one it can split safely.
func Split(base *url.URL, body []byte) ([][]byte, error) {
	var header []string
	var groups [][]string
	var cur []string
	var key, mapTag string // in force at the current position
	segs, ended := 0, false
	start := func() {
		if segs > 0 {
			groups = append(groups, cur)
		}
		cur, segs = nil, 0
		// Encryption and init segments carry over a discontinuity.
		if key != "" {
			cur = append(cur, key)
		}
		if mapTag != "" {
			cur = append(cur, mapTag)
		}
	}
	start()
	for _, line := range lines(body) {
		switch {
		case line == "" || line == "#EXTM3U":
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF"), strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			return nil, errors.New("master playlist")
		case line == "#EXT-X-ENDLIST":
			ended = true
		case line == "#EXT-X-DISCONTINUITY":
			start()
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE"), strings.HasPrefix(line, "#EXT-X-DISCONTINUITY-SEQUENCE"):
		case hasTag(line, playlistTags):
			header = append(header, line)
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			key = resolveAttr(base, line)
			cur = append(cur, key)
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			mapTag = resolveAttr(base, line)
			cur = append(cur, mapTag)
		case strings.HasPrefix(line, "#"):
			cur = append(cur, line)
		default:
			cur = append(cur, resolve(base, line))
			segs++
		}
	}
	if segs > 0 {
		groups = append(groups, cur)
	}
	switch {
	case !ended:
		return nil, errors.New("live playlist")
	case len(groups) < 2:
		return nil, errors.New("no discontinuities")
	case len(groups) > maxParts:
		return nil, fmt.Errorf("%d discontinuities", len(groups)-1)
	}
	parts := make([][]byte, len(groups))
	for i, g := range groups {
		var b bytes.Buffer
		b.WriteString("#EXTM3U\n")
		for _, l := range header {
			b.WriteString(l + "\n")
		}
		b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
		for _, l := range g {
			b.WriteString(l + "\n")
		}
		b.WriteString("#EXT-X-ENDLIST\n")
		parts[i] = b.Bytes()
	}
	return parts, nil
}

func lines(body []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))))
	sc.Buffer(make([]byte, 64<<10), maxPlaylist)
	for sc.Scan() {
		out = append(out, strings.TrimSpace(sc.Text()))
	}
	return out
}

func hasTag(line string, tags []string) bool {
	for _, t := range tags {
		if line == t || strings.HasPrefix(line, t+":") {
			return true
		}
	}
	return false
}

func resolve(base *url.URL, ref string) string {
	u, err := base.Parse(ref)
	if err != nil {
		return ref
	}
	return u.String()
}

// resolveAttr makes the URI="..." attribute of a tag absolute.
func resolveAttr(base *url.URL, line string) string {
	const k = `URI="`
	i := strings.Index(line, k)
	if i < 0 {
		return line
	}
	j := strings.IndexByte(line[i+len(k):], '"')
	if j < 0 {
		return line
	}
	v := line[i+len(k) : i+len(k)+j]
	return line[:i+len(k)] + resolve(base, v) + line[i+len(k)+j:]
}

// attr reads an unquoted attribute such as BANDWIDTH=123.
func attr(line, name string) (string, bool) {
	_, rest, ok := strings.Cut(line, ":")
	if !ok {
		return "", false
	}
	for _, kv := range strings.Split(rest, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) == name {
			return strings.Trim(v, `"`), true
		}
	}
	return "", false
}
