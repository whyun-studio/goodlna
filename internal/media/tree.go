// Package media maps shared directories to the UPnP object tree.
//
// There is no database: every Browse reads the directory on the spot. Object
// IDs are a hash of the absolute path, so they stay the same across restarts;
// the id -> path index lives in memory and is filled as directories are listed.
// An ID that is not in the index yet (handed out before a restart) triggers a
// rescan of the shares, at most once per reindexInterval.
package media

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/whyun-studio/goodlna/internal/config"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// RootID is the mandatory ID of the top container.
const RootID = "0"

var ErrNotFound = errors.New("no such object")

// Object is one container or item.
type Object struct {
	ID       string
	ParentID string
	Title    string
	IsDir    bool
	Path     string // empty for the virtual root

	// items only
	Type    Type
	Size    int64
	ModTime time.Time
	SubID   string // ID of a same-name .srt next to a video, if any
}

type node struct {
	path     string
	parentID string
	title    string
	isDir    bool
}

// Tree resolves IDs to files.
type Tree struct {
	title  string
	shares []config.Share
	log    *slog.Logger

	mu        sync.RWMutex
	nodes     map[string]node
	lastIndex time.Time // last full rescan
}

// NewTree builds the tree. With one share its contents appear directly under
// the root; with several, each share is a top-level folder.
func NewTree(title string, shares []config.Share, log *slog.Logger) *Tree {
	t := &Tree{title: title, shares: shares, log: log, nodes: map[string]node{}}
	if len(shares) == 1 {
		t.nodes[RootID] = node{path: shares[0].Path, parentID: "-1", title: title, isDir: true}
	} else {
		t.nodes[RootID] = node{parentID: "-1", title: title, isDir: true}
		for _, s := range shares {
			t.nodes[idFor(s.Path)] = node{path: s.Path, parentID: RootID, title: s.Name, isDir: true}
		}
	}
	return t
}

func idFor(path string) string {
	sum := sha1.Sum([]byte(strings.ToLower(filepath.Clean(path))))
	return hex.EncodeToString(sum[:8])
}

// lookup resolves an ID, rescanning the shares once if it is unknown.
func (t *Tree) lookup(id string) (node, bool) {
	t.mu.RLock()
	n, ok := t.nodes[id]
	t.mu.RUnlock()
	if ok || !validID(id) || !t.reindex() {
		return n, ok
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	n, ok = t.nodes[id]
	return n, ok
}

// validID: our IDs are 16 lower-case hex digits; anything else cannot be
// found by a rescan, so it should not trigger one.
func validID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Get returns the metadata of one object (BrowseMetadata).
func (t *Tree) Get(id string) (Object, error) {
	n, ok := t.lookup(id)
	if !ok {
		return Object{}, ErrNotFound
	}
	obj := Object{ID: id, ParentID: n.parentID, Title: n.title, IsDir: n.isDir, Path: n.path}
	if n.isDir || n.path == "" {
		return obj, nil
	}
	st, err := os.Stat(n.path)
	if err != nil {
		return Object{}, ErrNotFound
	}
	obj.Type, _ = Lookup(n.path)
	obj.Size = st.Size()
	obj.ModTime = st.ModTime()
	if obj.Type.Kind == KindVideo {
		obj.SubID = t.sidecarID(n.path)
	}
	return obj, nil
}

// File returns the path and type of a servable file (media or subtitle).
func (t *Tree) File(id string) (path string, typ Type, subID string, err error) {
	n, ok := t.lookup(id)
	if !ok || n.isDir || n.path == "" {
		return "", Type{}, "", ErrNotFound
	}
	typ, ok = Lookup(n.path)
	if !ok {
		return "", Type{}, "", ErrNotFound
	}
	if typ.Kind == KindVideo {
		subID = t.sidecarID(n.path)
	}
	return n.path, typ, subID, nil
}

// sidecarID finds "<same name>.srt" next to a video and registers it.
func (t *Tree) sidecarID(videoPath string) string {
	base := strings.TrimSuffix(videoPath, filepath.Ext(videoPath))
	for _, ext := range []string{".srt", ".SRT", ".Srt"} {
		p := base + ext
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			id := idFor(p)
			t.mu.Lock()
			t.nodes[id] = node{path: p, parentID: idFor(filepath.Dir(videoPath)), title: filepath.Base(p)}
			t.mu.Unlock()
			return id
		}
	}
	return ""
}

// Children lists a container (BrowseDirectChildren): folders first, then
// files, each in natural name order.
func (t *Tree) Children(id string) ([]Object, error) {
	n, ok := t.lookup(id)
	if !ok || !n.isDir {
		return nil, ErrNotFound
	}
	if n.path == "" { // virtual root over several shares
		out := make([]Object, 0, len(t.shares))
		for _, s := range t.shares {
			out = append(out, Object{ID: idFor(s.Path), ParentID: RootID, Title: s.Name, IsDir: true, Path: s.Path})
		}
		return out, nil
	}

	dirs, files, nodes, err := t.scanDir(n.path, id)
	if err != nil {
		t.log.Warn(i18n.T("读取目录失败", "cannot read folder"), "dir", n.path, "err", err)
		return nil, ErrNotFound
	}
	t.register(nodes)
	byTitle := func(a, b Object) int { return naturalCompare(a.Title, b.Title) }
	slices.SortFunc(dirs, byTitle)
	slices.SortFunc(files, byTitle)
	return append(dirs, files...), nil
}

func (t *Tree) register(nodes map[string]node) {
	t.mu.Lock()
	for k, v := range nodes {
		t.nodes[k] = v
	}
	t.mu.Unlock()
}

// scanDir reads one directory: sub-folders, media files, and the sidecar
// subtitles of videos, as objects plus the index entries for them.
func (t *Tree) scanDir(dir, parentID string) (dirs, files []Object, nodes map[string]node, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, nil, err
	}
	names := make(map[string]string, len(entries)) // lower-case -> actual name
	for _, e := range entries {
		names[strings.ToLower(e.Name())] = e.Name()
	}
	nodes = make(map[string]node, len(entries))
	for _, e := range entries {
		name := e.Name()
		if skipName(name) {
			continue
		}
		if !utf8.ValidString(name) || strings.ContainsRune(name, utf8.RuneError) {
			t.log.Warn(i18n.T("跳过无法表示为 UTF-8 的文件名", "skipping a file name that is not valid UTF-8"), "dir", dir, "name", name)
			continue
		}
		full := filepath.Join(dir, name)
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 || info.Mode()&fs.ModeIrregular != 0 {
			if info, err = os.Stat(full); err != nil { // follow links / junctions
				continue
			}
		}
		if isHidden(full, info) {
			continue
		}
		cid := idFor(full)
		if info.IsDir() {
			nodes[cid] = node{path: full, parentID: parentID, title: name, isDir: true}
			dirs = append(dirs, Object{ID: cid, ParentID: parentID, Title: name, IsDir: true, Path: full})
			continue
		}
		typ, ok := Lookup(name)
		if !ok || typ.Kind == KindSubtitle {
			continue
		}
		title := strings.TrimSuffix(name, filepath.Ext(name))
		obj := Object{ID: cid, ParentID: parentID, Title: title, Path: full, Type: typ, Size: info.Size(), ModTime: info.ModTime()}
		if typ.Kind == KindVideo {
			if sub, ok := names[strings.ToLower(title)+".srt"]; ok {
				subPath := filepath.Join(dir, sub)
				obj.SubID = idFor(subPath)
				nodes[obj.SubID] = node{path: subPath, parentID: parentID, title: sub}
			}
		}
		nodes[cid] = node{path: full, parentID: parentID, title: title}
		files = append(files, obj)
	}
	return dirs, files, nodes, nil
}

// reindexInterval limits full rescans triggered by unknown IDs.
const reindexInterval = 30 * time.Second

// reindex walks every share and registers all objects, so IDs handed out by an
// earlier run (TV bookmarks, URLs a phone kept) resolve after a restart.
// Returns false when skipped because a rescan ran recently.
func (t *Tree) reindex() bool {
	t.mu.Lock()
	if time.Since(t.lastIndex) < reindexInterval {
		t.mu.Unlock()
		return false
	}
	t.lastIndex = time.Now()
	t.mu.Unlock()

	t0 := time.Now()
	type job struct{ path, id string }
	var queue []job
	if len(t.shares) == 1 {
		queue = append(queue, job{t.shares[0].Path, RootID})
	} else {
		for _, s := range t.shares {
			queue = append(queue, job{s.Path, idFor(s.Path)})
		}
	}
	count := 0
	for len(queue) > 0 {
		j := queue[0]
		queue = queue[1:]
		dirs, _, nodes, err := t.scanDir(j.path, j.id)
		if err != nil {
			continue
		}
		t.register(nodes)
		count += len(nodes)
		for _, d := range dirs {
			queue = append(queue, job{d.Path, d.ID})
		}
	}
	t.log.Info(i18n.T("已重建目录索引", "folder index rebuilt"), "objects", count, "dur", time.Since(t0).Round(time.Millisecond))
	return true
}

func skipName(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
		return true
	}
	switch strings.ToLower(name) {
	case "system volume information", "thumbs.db", "desktop.ini", "@eadir":
		return true
	}
	return false
}

// naturalCompare orders "ep2" before "ep10", case-insensitively.
func naturalCompare(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		ca, cb := a[0], b[0]
		if isDigit(ca) && isDigit(cb) {
			na, ra := splitDigits(a)
			nb, rb := splitDigits(b)
			ta, tb := strings.TrimLeft(na, "0"), strings.TrimLeft(nb, "0")
			if len(ta) != len(tb) {
				return len(ta) - len(tb)
			}
			if c := strings.Compare(ta, tb); c != 0 {
				return c
			}
			a, b = ra, rb
			continue
		}
		ra, sa := utf8.DecodeRuneInString(a)
		rb, sb := utf8.DecodeRuneInString(b)
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		a, b = a[sa:], b[sb:]
	}
	return len(a) - len(b)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func splitDigits(s string) (digits, rest string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return s[:i], s[i:]
}
