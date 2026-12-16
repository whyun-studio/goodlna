package settings

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/i18n"
)

type fakePlatform struct {
	autostart bool
	picked    string
}

func (f *fakePlatform) PickFolder(string) (string, bool, error) { return f.picked, f.picked != "", nil }
func (f *fakePlatform) Autostart() (bool, bool)                 { return f.autostart, false }
func (f *fakePlatform) SetAutostart(on bool) error              { f.autostart = on; return nil }
func (f *fakePlatform) OpenStartupSettings() error              { return nil }

// newTest returns a running settings server whose service has nothing enabled
// (so no sockets besides the HTTP test server are opened).
func newTest(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "goodlna.toml")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := app.New(app.Options{Version: "test", StatePath: filepath.Join(dir, "state.json"), Log: log})
	cfg := config.Default() // media server on but no shares, renderer off
	ctl := NewController(cfgPath, cfg, svc)
	if err := ctl.Start(); err != nil {
		t.Fatal(err)
	}
	s := NewServer(Options{Controller: ctl, Logs: app.NewLogBuffer(10), Platform: &fakePlatform{picked: dir},
		Version: "test", LogPath: "x.log", Log: log})
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	s.host = strings.TrimPrefix(ts.URL, "http://")
	return s, ts, cfgPath
}

func apiReq(t *testing.T, s *Server, ts *httptest.Server, method, path, body string) (*http.Response, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	req.Header.Set("X-Goodlna-Token", s.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func TestPageLogin(t *testing.T) {
	s, ts, _ := newTest(t)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}

	// No cookie: denied.
	res, _ := c.Get(ts.URL + "/")
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("no cookie: %d", res.StatusCode)
	}
	// Wrong token: denied.
	res, _ = c.Get(ts.URL + "/?t=bad")
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("bad token: %d", res.StatusCode)
	}
	// Token: cookie set, redirected to "/", page served with the token.
	res, err := c.Get(ts.URL + "/?t=" + s.token)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || res.Request.URL.RawQuery != "" {
		t.Fatalf("login: %d %s", res.StatusCode, res.Request.URL)
	}
	if !strings.Contains(string(body), `content="`+s.token+`"`) || strings.Contains(string(body), "{{TOKEN}}") {
		t.Fatal("token not substituted")
	}
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Fatalf("csp: %q", csp)
	}
	u, _ := url.Parse(ts.URL)
	if cs := jar.Cookies(u); len(cs) != 1 || cs[0].Value != s.token {
		t.Fatalf("cookies: %v", cs)
	}
	// Assets are public (no secrets in them).
	res, _ = http.Get(ts.URL + "/assets/app.js")
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("asset: %d", res.StatusCode)
	}
}

func TestHostCheck(t *testing.T) {
	s, ts, _ := newTest(t)
	req, _ := http.NewRequest("GET", ts.URL+"/api/state", nil)
	req.Host = "evil.example:80" // DNS rebinding
	req.Header.Set("X-Goodlna-Token", s.token)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("got %d", res.StatusCode)
	}
}

func TestAPIToken(t *testing.T) {
	_, ts, _ := newTest(t)
	res, err := http.Get(ts.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("no token: %d", res.StatusCode)
	}
}

func TestStateAndConfig(t *testing.T) {
	s, ts, cfgPath := newTest(t)
	res, st := apiReq(t, s, ts, "GET", "/api/state", "")
	if res.StatusCode != 200 || st["version"] != "test" {
		t.Fatalf("state: %d %v", res.StatusCode, st)
	}

	// Invalid input is rejected and nothing is saved.
	res, out := apiReq(t, s, ts, "PUT", "/api/config",
		`{"mediaServer":true,"name":"","port":8200,"shares":[],"renderer":{"name":"r"}}`)
	if res.StatusCode != 400 || out["error"] == nil {
		t.Fatalf("invalid: %d %v", res.StatusCode, out)
	}
	if _, found, _ := config.Load(cfgPath); found {
		t.Fatal("invalid config was saved")
	}

	// A valid change is saved; the share list is trimmed and de-duplicated.
	share := t.TempDir()
	body := `{"mediaServer":false,"name":" 客厅 ","port":18200,
		"shares":[{"path":" ` + jsonEsc(share) + ` ","name":"视频"},{"path":"` + jsonEsc(strings.ToUpper(share)) + `"},{"path":""}],
		"renderer":{"enabled":false,"name":"书房","fullscreen":false,"volume":150,"mpv":"","mirror":true,"mirrorBufferMs":5000}}`
	res, out = apiReq(t, s, ts, "PUT", "/api/config", body)
	if res.StatusCode != 200 || out["error"] != nil {
		t.Fatalf("put: %d %v", res.StatusCode, out)
	}
	saved, found, err := config.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("load: %v %v", found, err)
	}
	if saved.Name != "客厅" || saved.Port != 18200 || saved.MediaServer || len(saved.Shares) != 1 ||
		saved.Shares[0].Name != "视频" || saved.Renderer.Name != "书房" || saved.Renderer.Volume != 100 ||
		!saved.Renderer.Mirror || saved.Renderer.MirrorBufferMS != 2000 {
		t.Fatalf("saved: %+v", saved)
	}
	if saved.NotifyInterval != 895 {
		t.Fatalf("hidden field lost: %d", saved.NotifyInterval)
	}
}

func TestPickFolderAndAutostart(t *testing.T) {
	s, ts, _ := newTest(t)
	_, out := apiReq(t, s, ts, "POST", "/api/pick-folder", `{"initial":""}`)
	if out["ok"] != true || out["path"] == "" {
		t.Fatalf("pick: %v", out)
	}
	_, out = apiReq(t, s, ts, "POST", "/api/autostart", `{"enabled":true}`)
	if as, _ := out["autostart"].(map[string]any); as["enabled"] != true {
		t.Fatalf("autostart: %v", out)
	}
}

func TestLogs(t *testing.T) {
	s, ts, _ := newTest(t)
	s.logs.Write([]byte("hello\n"))
	_, out := apiReq(t, s, ts, "GET", "/api/logs?since=0", "")
	lines, _ := out["lines"].([]any)
	if len(lines) != 1 || lines[0] != "hello" {
		t.Fatalf("logs: %v", out)
	}
	next := out["next"].(float64)
	_, out = apiReq(t, s, ts, "GET", "/api/logs?since="+jsonNum(next), "")
	if lines, _ := out["lines"].([]any); len(lines) != 0 {
		t.Fatalf("since next: %v", out)
	}
}

func jsonEsc(s string) string  { b, _ := json.Marshal(s); return string(b[1 : len(b)-1]) }
func jsonNum(f float64) string { b, _ := json.Marshal(f); return string(b) }

func TestLanguage(t *testing.T) {
	defer i18n.Set("")
	i18n.Set("en")
	s, ts, cfgPath := newTest(t)

	// The page is served in the language in effect.
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	res, err := c.Get(ts.URL + "/?t=" + s.token)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), `<html lang="en">`) {
		t.Fatal("page language not substituted")
	}

	const form = `{"mediaServer":false,"name":"n","port":18201,"shares":[],"renderer":{"name":"r"},"language":%q}`
	res, out := apiReq(t, s, ts, "PUT", "/api/config", fmt.Sprintf(form, "fr"))
	if res.StatusCode != 400 || out["error"] == nil {
		t.Fatalf("unsupported language accepted: %d %v", res.StatusCode, out)
	}

	res, out = apiReq(t, s, ts, "PUT", "/api/config", fmt.Sprintf(form, "zh-CN"))
	if res.StatusCode != 200 {
		t.Fatalf("save: %d %v", res.StatusCode, out)
	}
	if st, _ := out["state"].(map[string]any); st["lang"] != "zh-CN" {
		t.Fatalf("state lang: %v", st["lang"])
	}
	if i18n.Current() != i18n.Chinese {
		t.Fatal("language not switched")
	}
	if saved, _, _ := config.Load(cfgPath); saved.Language != "zh-CN" {
		t.Fatalf("saved language: %q", saved.Language)
	}
}
