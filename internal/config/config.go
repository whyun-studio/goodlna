// Package config loads and saves goodlna's TOML configuration.
package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Share is one directory exposed to DLNA clients.
type Share struct {
	Path string `toml:"path"`
	Name string `toml:"name"` // shown as the top-level folder name; defaults to the directory name
}

// Config is the full configuration file.
type Config struct {
	MediaServer    bool     `toml:"media_server"`    // share the directories below (default true)
	Name           string   `toml:"name"`            // friendlyName shown on TVs
	Port           int      `toml:"port"`            // HTTP port
	Shares         []Share  `toml:"share"`           // shared directories
	Interfaces     []string `toml:"interfaces"`      // optional allow-list of interface names or IPv4 addresses
	NotifyInterval int      `toml:"notify_interval"` // seconds between ssdp:alive rounds
	Renderer       Renderer `toml:"renderer"`
	// Language of the tray menu, settings page and logs: "zh-CN", "en", or
	// "" / "auto" to follow the Windows display language.
	Language string `toml:"language"`
}

// Renderer configures the "cast to this PC" receiver.
type Renderer struct {
	Enabled    bool     `toml:"enabled"`
	Name       string   `toml:"name"`       // name shown in the phone's cast list
	MPV        string   `toml:"mpv"`        // path to mpv; default: next to goodlna.exe, then PATH
	Fullscreen bool     `toml:"fullscreen"` // open the player full screen
	Volume     int      `toml:"volume"`     // initial volume 0-100
	MPVArgs    []string `toml:"mpv_args"`   // extra mpv arguments
	// Mirror receives screen mirroring from Huawei/Honor phones (Cast+).
	// Experimental, off by default.
	Mirror bool `toml:"mirror"`
	// MirrorBufferMS delays mirrored playback by this many milliseconds to
	// ride out Wi-Fi pauses shorter than it (they freeze the picture and cut
	// the sound otherwise). 0 gives the lowest latency.
	MirrorBufferMS int `toml:"mirror_buffer_ms"`
}

// Default returns the built-in defaults.
func Default() Config {
	cast := i18n.T("投屏", "Cast")
	name, rname := "GooDLNA", "GooDLNA "+cast
	if h, err := os.Hostname(); err == nil && h != "" {
		name = "GooDLNA (" + h + ")"
		rname = "GooDLNA " + cast + " (" + h + ")"
	}
	return Config{
		MediaServer: true,
		Name:        name, Port: 8200, NotifyInterval: 895,
		Renderer: Renderer{Name: rname, Fullscreen: true, Volume: 80, MirrorBufferMS: 400},
	}
}

// ServerActive reports whether the media server should run.
func (c *Config) ServerActive() bool { return c.MediaServer && len(c.Shares) > 0 }

// Load reads path on top of the defaults. A missing file is not an error:
// found reports whether the file existed.
func Load(path string) (cfg Config, found bool, err error) {
	cfg = Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, false, nil
	}
	if err != nil {
		return cfg, false, err
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, true, i18n.E("解析 %s: %w", "parsing %s: %w", path, err)
	}
	return cfg, true, nil
}

// Save writes the configuration atomically.
func Save(path string, cfg Config) error {
	var b bytes.Buffer
	b.WriteString(i18n.T("# GooDLNA 配置文件。可以在设置页里修改，也可以手动编辑。\n\n", "# GooDLNA configuration. Edit it on the settings page or by hand.\n\n"))
	if err := toml.NewEncoder(&b).Encode(cfg); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b.Bytes(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// checkBasics validates the fields that have no sensible fallback.
func (c *Config) checkBasics() error {
	if c.Name == "" {
		return errors.New(i18n.T("媒体库名称不能为空", "The media library name cannot be empty"))
	}
	if c.Port <= 0 || c.Port > 65535 {
		return i18n.E("端口无效: %d", "invalid port: %d", c.Port)
	}
	if c.NotifyInterval < 30 {
		c.NotifyInterval = 30
	}
	if c.Renderer.Enabled && c.Renderer.Name == "" {
		return errors.New(i18n.T("投屏名称不能为空", "The cast receiver name cannot be empty"))
	}
	c.Renderer.Volume = max(0, min(c.Renderer.Volume, 100))
	return nil
}

// Validate is the strict check used on the command line: every share must
// exist and at least one feature must be enabled.
func (c *Config) Validate() error {
	if err := c.checkBasics(); err != nil {
		return err
	}
	if !c.ServerActive() && !c.Renderer.Enabled {
		return errors.New(i18n.T("既没有共享目录也没有开启投屏：在配置文件里加 [[share]] 或 [renderer] enabled = true，或用 -dir / -renderer 指定", "no shared folders and casting is off: add [[share]] or [renderer] enabled = true to the config file, or pass -dir / -renderer"))
	}
	for i := range c.Shares {
		if err := normalizeShare(&c.Shares[i]); err != nil {
			return err
		}
	}
	return nil
}

// Prepare is the lenient check used by the tray app: shares that are missing
// right now (an unplugged drive) are left out of the running config and
// reported as warnings instead of preventing startup. missing lists their
// paths as written in the config.
func (c *Config) Prepare() (warnings, missing []string, err error) {
	if err := c.checkBasics(); err != nil {
		return nil, nil, err
	}
	kept := c.Shares[:0:0]
	for _, s := range c.Shares {
		if err := normalizeShare(&s); err != nil {
			warnings = append(warnings, err.Error())
			missing = append(missing, s.Path)
			continue
		}
		kept = append(kept, s)
	}
	c.Shares = kept
	return warnings, missing, nil
}

func normalizeShare(s *Share) error {
	abs, err := filepath.Abs(s.Path)
	if err != nil {
		return i18n.E("共享目录 %q: %w", "shared folder %q: %w", s.Path, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return i18n.E("共享目录 %q 不可用: %w", "shared folder %q is unavailable: %w", s.Path, err)
	}
	if !st.IsDir() {
		return i18n.E("共享目录 %q 不是文件夹", "shared folder %q is not a folder", s.Path)
	}
	s.Path = abs
	if s.Name == "" {
		s.Name = filepath.Base(abs)
		if s.Name == "" || s.Name == string(filepath.Separator) || filepath.VolumeName(abs)+`\` == abs {
			s.Name = abs
		}
	}
	return nil
}
