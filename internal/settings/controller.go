// Package settings is the tray app's brain: it owns the configuration and the
// running service, and serves the settings page on 127.0.0.1.
package settings

import (
	"sync"

	"github.com/whyun-studio/goodlna/internal/app"
	"github.com/whyun-studio/goodlna/internal/config"
	"github.com/whyun-studio/goodlna/internal/i18n"
)

// Controller serializes config changes from the tray menu and the settings
// page: each change is saved, then the service restarts with it.
type Controller struct {
	path string
	svc  *app.Service

	mu  sync.Mutex
	cfg config.Config
}

func NewController(path string, cfg config.Config, svc *app.Service) *Controller {
	return &Controller{path: path, cfg: cfg, svc: svc}
}

// Config returns a copy of the current configuration.
func (c *Controller) Config() config.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clone(c.cfg)
}

// Path is the config file location.
func (c *Controller) Path() string { return c.path }

// Service is the running service.
func (c *Controller) Service() *app.Service { return c.svc }

// Start runs the service with the current configuration.
func (c *Controller) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.svc.Restart(clone(c.cfg))
}

// Update applies fn to a copy of the config, saves it and restarts the
// service. The config is saved even if the restart fails (e.g. port in use),
// so the user can fix it on the settings page; the start error is returned.
func (c *Controller) Update(fn func(*config.Config) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := clone(c.cfg)
	if err := fn(&next); err != nil {
		return err
	}
	if err := config.Save(c.path, next); err != nil {
		return err
	}
	c.cfg = next
	i18n.Set(next.Language) // before the restart, so new messages use it
	return c.svc.Restart(clone(next))
}

func clone(c config.Config) config.Config {
	c.Shares = append([]config.Share(nil), c.Shares...)
	c.Interfaces = append([]string(nil), c.Interfaces...)
	c.Renderer.MPVArgs = append([]string(nil), c.Renderer.MPVArgs...)
	return c
}
