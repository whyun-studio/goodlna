// Package player drives mpv over its JSON IPC (a named pipe on Windows, a
// Unix socket elsewhere).
//
// A single goroutine owns the connection: it writes a command and reads lines
// until the matching request_id, handling mpv events it meets on the way. This
// avoids concurrent reads and writes on a synchronous Windows pipe handle,
// which Windows would serialize into a deadlock. State is polled twice a
// second; a closed mpv window simply means the process exited.
package player

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Status is the last polled player state.
type Status struct {
	Running  bool // mpv process is alive
	Idle     bool // nothing loaded
	Paused   bool
	Position float64 // seconds
	Duration float64 // seconds, 0 if unknown (e.g. live streams)
	Volume   int     // 0-100
	Mute     bool
}

type EventKind int

const (
	EventLoaded  EventKind = iota + 1 // file opened and playback is starting
	EventEnded                        // reached the end of the file
	EventFailed                       // could not open/play the file
	EventExited                       // mpv quit (window closed by the user)
	EventChanged                      // pause/volume/mute/duration changed (e.g. from the mpv window)
)

type Event struct {
	Kind   EventKind
	Detail string
}

// Options configures the mpv process.
type Options struct {
	Path   string   // mpv executable
	Args   []string // extra command-line arguments
	Title  string   // window title suffix
	Volume int      // initial volume
	Log    *slog.Logger
}

// MPV is a lazily started mpv instance.
type MPV struct {
	opt    Options
	calls  chan *call
	events chan Event

	mu sync.Mutex
	st Status
}

type call struct {
	spawn bool    // start mpv if it is not running
	cmds  [][]any // commands, sent in order
	apply func()  // updates desired state when mpv is not running
	reply chan error
}

func New(opt Options) *MPV {
	return &MPV{
		opt:    opt,
		calls:  make(chan *call),
		events: make(chan Event, 32),
		st:     Status{Idle: true, Volume: opt.Volume},
	}
}

// FindMPV looks for mpv: an explicit path, next to our executable (also in an
// "mpv" subfolder), then PATH.
func FindMPV(explicit string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", i18n.E("找不到 mpv: %w", "mpv not found: %w", err)
		}
		return explicit, nil
	}
	name := "mpv"
	if exeSuffix != "" {
		name += exeSuffix
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, p := range []string{filepath.Join(dir, name), filepath.Join(dir, "mpv", name)} {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	if p, err := exec.LookPath("mpv"); err == nil {
		return p, nil
	}
	return "", errors.New(i18n.T("找不到 mpv：把 mpv.exe 放到 goodlna.exe 同目录（或其 mpv 子目录），加入 PATH，或在配置里写 [renderer] mpv = '路径'", "mpv not found: put mpv.exe next to goodlna.exe (or in its mpv subfolder), add it to PATH, or set [renderer] mpv = 'path' in the config"))
}

// Events delivers player events. Slow consumers lose events rather than
// blocking the player.
func (m *MPV) Events() <-chan Event { return m.events }

// Status returns the last polled state.
func (m *MPV) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

func (m *MPV) do(c *call) error {
	c.reply = make(chan error, 1)
	m.calls <- c
	return <-c.reply
}

// Load starts playing url, replacing whatever is playing. start is in seconds.
func (m *MPV) Load(url, title string, start float64) error {
	// mpv stays alive between casts, and a track chosen on its OSC (e.g. the
	// audio button clicked to "no") would otherwise stick to every later
	// file. Per-file options reset the track choice for each cast.
	opts := []string{"aid=auto", "sid=auto"}
	if start > 0 {
		opts = append(opts, "start="+strconv.FormatFloat(start, 'f', 3, 64))
	}
	if title != "" {
		// %N% quotes a value of N bytes, so commas in the title are safe.
		opts = append(opts, "force-media-title="+mpvQuote(title))
	}
	// index -1 = append position, ignored for replace (mpv >= 0.38)
	load := []any{"loadfile", url, "replace", -1, strings.Join(opts, ",")}
	return m.do(&call{spawn: true, cmds: [][]any{load, {"set_property", "pause", false}}})
}

// LoadLive plays a live stream (screen mirroring) with buffering turned
// down, so the picture follows the phone closely.
func (m *MPV) LoadLive(url, title string) error {
	opts := []string{
		"aid=auto", "sid=auto",
		"cache=no", "demuxer-readahead-secs=0",
		"demuxer-lavf-o=fflags=+nobuffer",
		"demuxer-lavf-probesize=524288", "demuxer-lavf-analyzeduration=0.5",
		"video-latency-hacks=yes",
		// The phone re-encodes when it rotates: resize the window to the new
		// shape, but keep it on screen (a portrait phone is 2340 px tall).
		"auto-window-resize=yes",
		"autofit-larger=" + mpvQuote("90%x90%"),
		"force-media-title=" + mpvQuote(title),
	}
	load := []any{"loadfile", url, "replace", -1, strings.Join(opts, ",")}
	return m.do(&call{spawn: true, cmds: [][]any{load, {"set_property", "pause", false}}})
}

// SetLiveCrop crops the current stream (screen mirroring: a landscape phone
// letterboxed in a portrait frame). It is file-local, so the next file
// plays uncropped.
func (m *MPV) SetLiveCrop(crop string) error {
	return m.do(&call{cmds: [][]any{{"set_property", "file-local-options/video-crop", crop}}})
}

func (m *MPV) SetPause(p bool) error {
	return m.do(&call{cmds: [][]any{{"set_property", "pause", p}}})
}

func (m *MPV) Stop() error {
	return m.do(&call{cmds: [][]any{{"stop"}}})
}

func (m *MPV) Seek(sec float64) error {
	return m.do(&call{cmds: [][]any{{"seek", sec, "absolute"}}})
}

func (m *MPV) SetVolume(v int) error {
	v = max(0, min(v, 100))
	return m.do(&call{
		cmds:  [][]any{{"set_property", "volume", v}},
		apply: func() { m.st.Volume = v },
	})
}

func (m *MPV) SetMute(mute bool) error {
	return m.do(&call{
		cmds:  [][]any{{"set_property", "mute", mute}},
		apply: func() { m.st.Mute = mute },
	})
}

func (m *MPV) emit(e Event) {
	select {
	case m.events <- e:
	default:
		m.opt.Log.Debug(i18n.T("播放器事件队列已满，丢弃", "player event queue full, dropping"), "kind", e.Kind)
	}
}

// Run owns the mpv process until stop is closed, then kills it.
func (m *MPV) Run(stop <-chan struct{}) {
	var p *process
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	dead := func(reason string) {
		if p == nil {
			return
		}
		p.kill()
		p = nil
		m.mu.Lock()
		vol, mute := m.st.Volume, m.st.Mute
		m.st = Status{Idle: true, Volume: vol, Mute: mute}
		m.mu.Unlock()
		m.opt.Log.Info(i18n.T("mpv 已退出", "mpv exited"), "reason", reason)
		m.emit(Event{Kind: EventExited, Detail: reason})
	}
	for {
		var exited <-chan struct{}
		if p != nil {
			exited = p.exited
		}
		select {
		case <-stop:
			if p != nil {
				p.kill()
			}
			return
		case c := <-m.calls:
			if p == nil && !c.spawn {
				m.mu.Lock()
				if c.apply != nil {
					c.apply()
				}
				m.mu.Unlock()
				c.reply <- nil
				continue
			}
			if p == nil {
				var err error
				if p, err = m.spawn(); err != nil {
					c.reply <- err
					continue
				}
			}
			var err error
			for _, cmd := range c.cmds {
				if _, err = p.command(cmd...); err != nil {
					break
				}
			}
			var ioErr *ipcError
			if errors.As(err, &ioErr) {
				dead(err.Error())
			} else if p != nil {
				m.poll(p)
			}
			c.reply <- err
		case <-tick.C:
			if p != nil {
				if err := m.poll(p); err != nil {
					dead(err.Error())
				}
			}
		case <-exited:
			dead(i18n.T("进程结束（窗口被关闭？）", "process ended (window closed?)"))
		}
	}
}

// poll refreshes Status and emits EventChanged when something other than the
// position changed.
func (m *MPV) poll(p *process) error {
	var st Status
	st.Running = true
	get := func(name string, dst any) error {
		data, err := p.command("get_property", name)
		var ioErr *ipcError
		if errors.As(err, &ioErr) {
			return err
		}
		if err == nil && len(data) > 0 {
			json.Unmarshal(data, dst)
		}
		return nil
	}
	var vol float64
	for _, x := range []struct {
		name string
		dst  any
	}{
		{"idle-active", &st.Idle}, {"pause", &st.Paused}, {"time-pos", &st.Position},
		{"duration", &st.Duration}, {"volume", &vol}, {"mute", &st.Mute},
	} {
		if err := get(x.name, x.dst); err != nil {
			return err
		}
	}
	st.Volume = int(vol + 0.5)
	if st.Idle {
		st.Position, st.Duration = 0, 0
	}

	m.mu.Lock()
	old := m.st
	m.st = st
	m.mu.Unlock()
	if old.Idle != st.Idle || old.Paused != st.Paused || old.Volume != st.Volume || old.Mute != st.Mute ||
		int(old.Duration) != int(st.Duration) || old.Running != st.Running {
		m.emit(Event{Kind: EventChanged})
	}
	return nil
}

var pipeSeq atomic.Int64

func (m *MPV) spawn() (*process, error) {
	name := ipcName(pipeSeq.Add(1))
	st := m.Status()
	mute := "no"
	if st.Mute {
		mute = "yes"
	}
	args := []string{
		"--idle=yes",        // stay alive between files, so the next cast starts fast
		"--force-window=no", // no window while idle: stopping a cast closes the window
		"--keep-open=no",    // reaching the end returns to idle -> we report STOPPED
		"--no-terminal",
		"--input-ipc-server=" + name,
		"--image-display-duration=inf", // pushed photos stay until the phone sends the next one
		"--title=${media-title} - " + m.opt.Title,
		"--volume=" + strconv.Itoa(st.Volume),
		"--mute=" + mute,
		// The OSC's audio-track button cycles 1 -> "no" on a click or scroll,
		// which silences the cast and is easy to hit by accident. Only the
		// right-click track menu is kept (mpv cannot hide a single button).
		"--script-opts-append=osc-audio_track_mbtn_left_command=",
		"--script-opts-append=osc-audio_track_mbtn_mid_command=",
		"--script-opts-append=osc-audio_track_wheel_down_command=",
		"--script-opts-append=osc-audio_track_wheel_up_command=",
	}
	args = append(args, m.opt.Args...)
	cmd := exec.Command(m.opt.Path, args...)
	if err := cmd.Start(); err != nil {
		return nil, i18n.E("启动 mpv 失败: %w", "cannot start mpv: %w", err)
	}
	p := &process{cmd: cmd, exited: make(chan struct{}), log: m.opt.Log, onEvent: m.handleEvent}
	go func() { cmd.Wait(); close(p.exited) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		conn, err := dialIPC(name)
		if err == nil {
			p.conn, p.r = conn, bufio.NewReader(conn)
			break
		}
		select {
		case <-p.exited:
			return nil, i18n.E("mpv 启动后立即退出（参数有误？）: %s %v", "mpv exited right after starting (bad arguments?): %s %v", m.opt.Path, args)
		default:
		}
		if time.Now().After(deadline) {
			p.kill()
			return nil, i18n.E("连接 mpv IPC 超时: %w", "timed out connecting to mpv IPC: %w", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	m.opt.Log.Info(i18n.T("mpv 已启动", "mpv started"), "pid", cmd.Process.Pid, "ipc", name)
	return p, nil
}

func (m *MPV) handleEvent(ev mpvMsg) {
	switch ev.Event {
	case "file-loaded":
		m.emit(Event{Kind: EventLoaded})
	case "end-file":
		switch ev.Reason {
		case "eof":
			m.emit(Event{Kind: EventEnded})
		case "error":
			m.opt.Log.Warn(i18n.T("mpv 无法播放", "mpv cannot play"), "err", ev.FileError)
			m.emit(Event{Kind: EventFailed, Detail: ev.FileError})
		}
	}
}

// process is one running mpv with its IPC connection.
type process struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	conn    io.ReadWriteCloser
	r       *bufio.Reader
	reqID   int
	log     *slog.Logger
	onEvent func(mpvMsg)
}

type mpvMsg struct {
	RequestID *int            `json:"request_id"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`
	Event     string          `json:"event"`
	Reason    string          `json:"reason"`
	FileError string          `json:"file_error"`
}

// ipcError is a broken connection (as opposed to mpv rejecting a command).
type ipcError struct{ err error }

func (e *ipcError) Error() string { return "mpv IPC: " + e.err.Error() }
func (e *ipcError) Unwrap() error { return e.err }

func (p *process) command(args ...any) (json.RawMessage, error) {
	p.reqID++
	id := p.reqID
	line, _ := json.Marshal(map[string]any{"command": args, "request_id": id})
	if _, err := p.conn.Write(append(line, '\n')); err != nil {
		return nil, &ipcError{err}
	}
	for {
		b, err := p.r.ReadBytes('\n')
		if err != nil {
			return nil, &ipcError{err}
		}
		var msg mpvMsg
		if json.Unmarshal(b, &msg) != nil {
			continue
		}
		if msg.Event != "" {
			p.onEvent(msg)
			continue
		}
		if msg.RequestID == nil || *msg.RequestID != id {
			continue
		}
		if msg.Error != "success" {
			return nil, fmt.Errorf("mpv %v: %s", args[0], msg.Error)
		}
		return msg.Data, nil
	}
}

func (p *process) kill() {
	if p.conn != nil {
		p.conn.Close()
	}
	select {
	case <-p.exited:
	default:
		p.cmd.Process.Kill()
		<-p.exited
	}
}

// mpvQuote protects a loadfile option value that may contain commas or
// percent signs: %N% says the next N bytes are the value.
func mpvQuote(v string) string {
	return fmt.Sprintf("%%%d%%%s", len(v), v)
}
