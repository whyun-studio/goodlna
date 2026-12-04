package media

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/whyun-studio/goodlna/internal/config"
)

func TestNaturalCompare(t *testing.T) {
	cases := []struct {
		a, b string
		less bool
	}{
		{"ep2", "ep10", true},
		{"EP2", "ep10", true},
		{"ep010", "ep9", false},
		{"a", "b", true},
		{"第2集", "第10集", true},
		{"abc", "abcd", true},
	}
	for _, c := range cases {
		if got := naturalCompare(c.a, c.b) < 0; got != c.less {
			t.Errorf("%q < %q: got %v", c.a, c.b, got)
		}
	}
}

func TestMultipleSharesAndStableIDs(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(a, "x.mp4"), []byte("1"), 0o644)
	os.Mkdir(filepath.Join(b, "sub"), 0o755)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	shares := []config.Share{{Path: a, Name: "A"}, {Path: b, Name: "B"}}

	tr := NewTree("root", shares, log)
	top, err := tr.Children(RootID)
	if err != nil || len(top) != 2 || top[0].Title != "A" || !top[0].IsDir {
		t.Fatalf("%+v %v", top, err)
	}
	items, err := tr.Children(top[0].ID)
	if err != nil || len(items) != 1 || items[0].Title != "x" || items[0].ParentID != top[0].ID {
		t.Fatalf("%+v %v", items, err)
	}

	// A fresh tree (= process restart) derives the same IDs.
	tr2 := NewTree("root", shares, log)
	items2, _ := tr2.Children(top[0].ID)
	if len(items2) != 1 || items2[0].ID != items[0].ID {
		t.Fatalf("IDs changed across restarts: %v vs %v", items, items2)
	}
	if _, err := tr2.Get("ffffffffffffffff"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestUnknownIDTriggersRescan(t *testing.T) {
	dir := t.TempDir()
	deep := filepath.Join(dir, "a", "b")
	os.MkdirAll(deep, 0o755)
	os.WriteFile(filepath.Join(deep, "ep1.mkv"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(deep, "ep1.srt"), []byte("1"), 0o644)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	shares := []config.Share{{Path: dir, Name: "S"}}

	// First run: browse down to the file to learn its ID.
	tr := NewTree("root", shares, log)
	a, _ := tr.Children(RootID)
	b, _ := tr.Children(a[0].ID)
	files, _ := tr.Children(b[0].ID)
	if len(files) != 1 || files[0].SubID == "" {
		t.Fatalf("%+v", files)
	}

	// "Restart": a fresh tree has never listed those folders.
	tr2 := NewTree("root", shares, log)
	path, typ, subID, err := tr2.File(files[0].ID)
	if err != nil || path != files[0].Path || typ.Kind != KindVideo || subID != files[0].SubID {
		t.Fatalf("File after restart: %q %+v %q %v", path, typ, subID, err)
	}
	o, err := tr2.Get(files[0].ID)
	if err != nil || o.ParentID != b[0].ID || o.Title != "ep1" {
		t.Fatalf("Get after restart: %+v %v", o, err)
	}
	// The rescan is rate-limited: an unknown ID right after does not rescan again.
	if tr2.reindex() {
		t.Fatal("second rescan within the interval should be skipped")
	}
	// Junk IDs never trigger a rescan.
	tr3 := NewTree("root", shares, log)
	tr3.Get("not-an-id")
	if !tr3.lastIndex.IsZero() {
		t.Fatal("junk ID triggered a rescan")
	}
}
