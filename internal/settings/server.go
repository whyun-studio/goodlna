package settings

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/i18n"
)

//go:embed web
var webFS embed.FS

// Platform is what the page needs from the OS (Windows dialogs, registry...).
type Platform interface {
	// PickFolder shows the native folder picker. ok is false when cancelled.
	PickFolder(initial string) (path string, ok bool, err error)
	// Autostart reports the state of "start with Windows". managed means the
	// OS settings app controls it (MSIX StartupTask) and SetAutostart is not
	// available.
	Autostart() (enabled, managed bool)
	SetAutostart(enabled bool) error
	// OpenStartupSettings opens the OS page listing startup apps.
	OpenStartupSettings() error
}

// Server is the settings page, bound to 127.0.0.1 only.
//
// Access control: the page is only served with a cookie that the tray sets by
// opening "/?t=<token>"; API calls must send the token in a header, which a
// web page on another origin cannot do without a CORS preflight we never
// grant. The Host header must be our 127.0.0.1 address, which defeats DNS
// rebinding.
type Server struct {
	ctl      *Controller
	logs     *app.LogBuffer
	platform Platform
	version  string
	logPath  string
	onQuit   func()
	log      *slog.Logger

	token string
	host  string
	ln    net.Listener
}

type Options struct {
	Controller *Controller
	Logs       *app.LogBuffer
	Platform   Platform
	Version    string
	LogPath    string
	OnQuit     func()
	Log        *slog.Logger
}

func NewServer(o Options) *Server {
	var b [16]byte
	rand.Read(b[:])
	return &Server{
		ctl: o.Controller, logs: o.Logs, platform: o.Platform, version: o.Version,
		logPath: o.LogPath, onQuit: o.OnQuit, log: o.Log, token: hex.EncodeToString(b[:]),
	}
}

// Listen binds 127.0.0.1 on a random port and starts serving.
func (s *Server) Listen() error {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.ln = ln
	s.host = ln.Addr().String()
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return nil
}

// URL opens the page and logs the browser in.
func (s *Server) URL() string { return "http://" + s.host + "/?t=" + s.token }

// Handler is exposed for tests.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.Handle("GET /assets/", http.FileServerFS(webRoot)) // /assets/x -> web/assets/x
	mux.HandleFunc("GET /api/state", s.api(s.getState))
	mux.HandleFunc("PUT /api/config", s.api(s.putConfig))
	mux.HandleFunc("POST /api/pick-folder", s.api(s.pickFolder))
	mux.HandleFunc("POST /api/autostart", s.api(s.setAutostart))
	mux.HandleFunc("POST /api/open-startup-settings", s.api(s.openStartupSettings))
	mux.HandleFunc("GET /api/logs", s.api(s.getLogs))
	mux.HandleFunc("POST /api/quit", s.api(s.quit))
	return s.guard(mux)
}

var webRoot = func() fs.FS {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err)
	}
	return sub
}()

const cookieName = "goodlna_session"

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.host != "" && r.Host != s.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) validToken(t string) bool {
	return len(t) == len(s.token) && subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
}

func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if t := r.URL.Query().Get("t"); t != "" {
		if !s.validToken(t) {
			s.denied(w)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusSeeOther) // drop the token from the address bar
		return
	}
	c, err := r.Cookie(cookieName)
	if err != nil || !s.validToken(c.Value) {
		s.denied(w)
		return
	}
	body, err := webFS.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	page := strings.NewReplacer("{{TOKEN}}", html.EscapeString(s.token), "{{LANG}}", i18n.Current().Tag()).Replace(string(body))
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; form-action 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	w.Write([]byte(page))
}

func (s *Server) denied(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, `<!doctype html><html lang="`+i18n.Current().Tag()+`"><meta charset="utf-8"><title>GooDLNA</title>`+
		`<p style="font-family:system-ui;margin:3em;text-align:center">`+html.EscapeString(i18n.T("链接已失效。请右键点击任务栏通知区域的 GooDLNA 图标，选择“打开设置”。", "This link has expired. Right-click the GooDLNA icon in the notification area and choose “Open settings”."))+`</p>`)
}

type apiFunc func(r *http.Request) (any, error)

// apiError is returned to the page as {"error": msg} with a status code.
type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func (s *Server) api(fn apiFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.validToken(r.Header.Get("X-Goodlna-Token")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		out, err := fn(r)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			code := http.StatusBadRequest
			var ae *apiError
			if errors.As(err, &ae) {
				code = ae.code
			}
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(out)
	}
}

// The JSON shape of the editable settings.
type shareDTO struct {
	Path string `json:"path"`
	Name string `json:"name"`
}

type configDTO struct {
	MediaServer bool       `json:"mediaServer"`
	Name        string     `json:"name"`
	Port        int        `json:"port"`
	Shares      []shareDTO `json:"shares"`
	Renderer    struct {
		Enabled        bool   `json:"enabled"`
		Name           string `json:"name"`
		Fullscreen     bool   `json:"fullscreen"`
		Volume         int    `json:"volume"`
		MPV            string `json:"mpv"`
		Mirror         bool   `json:"mirror"`
		MirrorBufferMS int    `json:"mirrorBufferMs"`
	} `json:"renderer"`
	Language string `json:"language"` // "", "zh-CN" or "en"
}

// maxMirrorBufferMS is the largest screen mirroring buffer the page accepts.
const maxMirrorBufferMS = 2000

func toDTO(c config.Config) configDTO {
	var d configDTO
	d.MediaServer, d.Name, d.Port = c.MediaServer, c.Name, c.Port
	d.Shares = []shareDTO{}
	for _, s := range c.Shares {
		d.Shares = append(d.Shares, shareDTO{s.Path, s.Name})
	}
	d.Renderer.Enabled, d.Renderer.Name = c.Renderer.Enabled, c.Renderer.Name
	d.Renderer.Fullscreen, d.Renderer.Volume, d.Renderer.MPV = c.Renderer.Fullscreen, c.Renderer.Volume, c.Renderer.MPV
	d.Renderer.Mirror, d.Renderer.MirrorBufferMS = c.Renderer.Mirror, c.Renderer.MirrorBufferMS
	d.Language = c.Language
	if d.Language == "auto" {
		d.Language = ""
	}
	return d
}

// apply copies the editable fields onto c, keeping the ones the page does not
// show (interfaces, notify interval, extra mpv arguments).
func (d configDTO) apply(c *config.Config) error {
	name := strings.TrimSpace(d.Name)
	rname := strings.TrimSpace(d.Renderer.Name)
	if name == "" {
		return errors.New(i18n.T("媒体库名称不能为空", "The media library name cannot be empty"))
	}
	if rname == "" {
		return errors.New(i18n.T("投屏名称不能为空", "The cast receiver name cannot be empty"))
	}
	lang := strings.TrimSpace(d.Language)
	if !i18n.Valid(lang) {
		return i18n.E("不支持的语言: %q", "unsupported language: %q", lang)
	}
	if d.Port < 1024 || d.Port > 65535 {
		return errors.New(i18n.T("端口需要在 1024–65535 之间", "The port must be between 1024 and 65535"))
	}
	seen := map[string]bool{}
	var shares []config.Share
	for _, sh := range d.Shares {
		p := strings.TrimSpace(sh.Path)
		if p == "" {
			continue
		}
		key := strings.ToLower(p)
		if seen[key] {
			continue
		}
		seen[key] = true
		shares = append(shares, config.Share{Path: p, Name: strings.TrimSpace(sh.Name)})
	}
	c.MediaServer, c.Name, c.Port, c.Shares = d.MediaServer, name, d.Port, shares
	c.Renderer.Enabled, c.Renderer.Name = d.Renderer.Enabled, rname
	c.Renderer.Fullscreen, c.Renderer.Volume = d.Renderer.Fullscreen, max(0, min(d.Renderer.Volume, 100))
	c.Renderer.MPV = strings.TrimSpace(d.Renderer.MPV)
	c.Renderer.Mirror = d.Renderer.Mirror
	c.Renderer.MirrorBufferMS = max(0, min(d.Renderer.MirrorBufferMS, maxMirrorBufferMS))
	c.Language = lang
	return nil
}

type stateDTO struct {
	Version      string     `json:"version"`
	Lang         string     `json:"lang"` // language in effect: "zh-CN" or "en"
	Config       configDTO  `json:"config"`
	Status       app.Status `json:"status"`
	ConfigPath   string     `json:"configPath"`
	LogPath      string     `json:"logPath"`
	FirewallHint string     `json:"firewallHint"`
	Autostart    struct {
		Enabled bool `json:"enabled"`
		Managed bool `json:"managed"`
	} `json:"autostart"`
}

func (s *Server) state() stateDTO {
	cfg := s.ctl.Config()
	st := stateDTO{
		Version: s.version, Lang: i18n.Current().Tag(), Config: toDTO(cfg), Status: s.ctl.Service().Status(),
		ConfigPath: s.ctl.Path(), LogPath: s.logPath, FirewallHint: app.FirewallHint(cfg.Port),
	}
	st.Autostart.Enabled, st.Autostart.Managed = s.platform.Autostart()
	return st
}

func (s *Server) getState(*http.Request) (any, error) { return s.state(), nil }

func (s *Server) putConfig(r *http.Request) (any, error) {
	var d configDTO
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(&d); err != nil {
		return nil, i18n.E("请求格式错误: %w", "malformed request: %w", err)
	}
	if err := d.apply(&config.Config{}); err != nil {
		return nil, err // invalid input: nothing saved
	}
	err := s.ctl.Update(d.apply)
	st := s.state()
	if err != nil {
		// Saved but could not start (or invalid): report it with the new state.
		return map[string]any{"state": st, "error": err.Error()}, nil
	}
	return map[string]any{"state": st}, nil
}

func (s *Server) pickFolder(r *http.Request) (any, error) {
	var req struct {
		Initial string `json:"initial"`
	}
	json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(&req)
	p, ok, err := s.platform.PickFolder(req.Initial)
	if err != nil {
		return nil, err
	}
	return map[string]any{"path": p, "ok": ok}, nil
}

func (s *Server) setAutostart(r *http.Request) (any, error) {
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(&req); err != nil {
		return nil, err
	}
	if err := s.platform.SetAutostart(req.Enabled); err != nil {
		return nil, err
	}
	return s.state(), nil
}

func (s *Server) openStartupSettings(*http.Request) (any, error) {
	return map[string]bool{"ok": true}, s.platform.OpenStartupSettings()
}

func (s *Server) getLogs(r *http.Request) (any, error) {
	since, _ := strconv.Atoi(r.URL.Query().Get("since"))
	lines, next := s.logs.Since(since)
	if lines == nil {
		lines = []string{}
	}
	return map[string]any{"lines": lines, "next": next}, nil
}

func (s *Server) quit(*http.Request) (any, error) {
	if s.onQuit != nil {
		go func() {
			time.Sleep(200 * time.Millisecond) // let the response go out
			s.onQuit()
		}()
	}
	return map[string]bool{"ok": true}, nil
}
