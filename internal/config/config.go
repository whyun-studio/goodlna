// Package config loads and saves goodlna's TOML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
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
}

// Renderer configures the "cast to this PC" receiver.
type Renderer struct {
	Enabled    bool     `toml:"enabled"`
	Name       string   `toml:"name"`       // name shown in the phone's cast list
	MPV        string   `toml:"mpv"`        // path to mpv; default: next to goodlna.exe, then PATH
	Fullscreen bool     `toml:"fullscreen"` // open the player full screen
	Volume     int      `toml:"volume"`     // initial volume 0-100
	MPVArgs    []string `toml:"mpv_args"`   // extra mpv arguments
}

// Default returns the built-in defaults.
func Default() Config {
	name, rname := "goodlna", "goodlna 投屏"
	if h, err := os.Hostname(); err == nil && h != "" {
		name = "goodlna (" + h + ")"
		rname = "goodlna 投屏 (" + h + ")"
	}
	return Config{
		MediaServer: true,
		Name:        name, Port: 8200, NotifyInterval: 895,
		Renderer: Renderer{Name: rname, Fullscreen: true, Volume: 80},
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
		return cfg, true, fmt.Errorf("解析 %s: %w", path, err)
	}
	return cfg, true, nil
}

// Save writes the configuration atomically.
func Save(path string, cfg Config) error {
	var b bytes.Buffer
	b.WriteString("# goodlna 配置文件。可以在设置页里修改，也可以手动编辑。\n\n")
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
		return errors.New("媒体库名称不能为空")
	}
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("端口无效: %d", c.Port)
	}
	if c.NotifyInterval < 30 {
		c.NotifyInterval = 30
	}
	if c.Renderer.Enabled && c.Renderer.Name == "" {
		return errors.New("投屏名称不能为空")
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
		return errors.New("既没有共享目录也没有开启投屏：在配置文件里加 [[share]] 或 [renderer] enabled = true，或用 -dir / -renderer 指定")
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
// reported as warnings instead of preventing startup.
func (c *Config) Prepare() (warnings []string, err error) {
	if err := c.checkBasics(); err != nil {
		return nil, err
	}
	kept := c.Shares[:0:0]
	for _, s := range c.Shares {
		if err := normalizeShare(&s); err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		kept = append(kept, s)
	}
	c.Shares = kept
	return warnings, nil
}

func normalizeShare(s *Share) error {
	abs, err := filepath.Abs(s.Path)
	if err != nil {
		return fmt.Errorf("共享目录 %q: %w", s.Path, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return fmt.Errorf("共享目录 %q 不可用: %w", s.Path, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("共享目录 %q 不是文件夹", s.Path)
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
