package player

import (
	"io"
	"log/slog"
	"os"
	"testing"
	"time"
)

// TestRealMPV drives a real mpv (headless: no video/audio output). Set
// GOODLNA_MPV to the mpv executable, otherwise mpv is looked up on PATH; the
// test is skipped when none is found.
func TestRealMPV(t *testing.T) {
	path, err := FindMPV(os.Getenv("GOODLNA_MPV"))
	if err != nil {
		t.Skip("mpv not found:", err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := New(Options{Path: path, Args: []string{"--vo=null", "--ao=null", "--no-config"}, Title: "test", Volume: 50, Log: log})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { m.Run(stop); close(done) }()
	defer func() { close(stop); <-done }()

	waitEvent := func(kind EventKind) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case e := <-m.Events():
				if e.Kind == kind {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for event %d (status %+v)", kind, m.Status())
			}
		}
	}

	// Volume set before mpv runs is remembered and applied at start.
	if err := m.SetVolume(30); err != nil {
		t.Fatal(err)
	}
	// A 3-second generated clip, so no media file is needed.
	src := "av://lavfi:testsrc=duration=3:size=160x120:rate=10"
	if err := m.Load(src, "测试, 标题", 1); err != nil {
		t.Fatal(err)
	}
	waitEvent(EventLoaded)
	time.Sleep(700 * time.Millisecond)
	st := m.Status()
	if !st.Running || st.Idle || st.Volume != 30 || st.Duration < 2.5 || st.Position < 1 {
		t.Fatalf("after load: %+v", st)
	}

	if err := m.SetPause(true); err != nil {
		t.Fatal(err)
	}
	if !m.Status().Paused {
		t.Fatal("not paused")
	}
	if err := m.Seek(0.5); err != nil {
		t.Fatal(err)
	}
	if err := m.SetPause(false); err != nil {
		t.Fatal(err)
	}
	waitEvent(EventEnded)

	// After the end mpv idles; a new Load reuses the same process.
	if err := m.Load(src, "", 0); err != nil {
		t.Fatal(err)
	}
	waitEvent(EventLoaded)
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(700 * time.Millisecond)
	if st := m.Status(); !st.Idle || !st.Running {
		t.Fatalf("after stop: %+v", st)
	}

	// A file that cannot be opened reports EventFailed.
	if err := m.Load("http://127.0.0.1:1/nothing.mp4", "", 0); err != nil {
		t.Fatal(err)
	}
	waitEvent(EventFailed)

	// The process dies (like closing the window): EventExited, then a new Load
	// starts a fresh mpv.
	if err := m.do(&call{cmds: [][]any{{"quit"}}}); err != nil {
		t.Logf("quit: %v (expected: connection closes)", err)
	}
	waitEvent(EventExited)
	if m.Status().Running {
		t.Fatal("still running after quit")
	}
	if err := m.Load(src, "", 0); err != nil {
		t.Fatal(err)
	}
	waitEvent(EventLoaded)
	if st := m.Status(); st.Volume != 30 {
		t.Fatalf("volume not carried over to the new process: %+v", st)
	}
}
