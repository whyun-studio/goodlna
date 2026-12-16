// Package state persists the device identity across restarts.
//
// The UUID must stay the same forever, otherwise TVs treat every restart as a
// new device and pile up dead entries. BOOTID.UPNP.ORG must grow on every start
// so clients know to refetch the description.
package state

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/whyun-studio/goodlna/internal/i18n"
)

type State struct {
	UUID         string `json:"uuid"`          // MediaServer
	RendererUUID string `json:"renderer_uuid"` // MediaRenderer
	BootID       int    `json:"boot_id"`
	MirrorUDID   string `json:"mirror_udid"` // screen mirroring identity (64 hex digits)
}

// DefaultPath is %APPDATA%\goodlna\state.json (or the OS equivalent).
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "goodlna", "state.json")
}

// LoadAndBump reads the state file (creating it if needed), increments BootID
// and writes it back.
func LoadAndBump(path string) (State, error) {
	var st State
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &st); err != nil {
			return st, i18n.E("状态文件 %s 损坏: %w", "state file %s is corrupt: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist):
	default:
		return st, err
	}
	if st.UUID == "" {
		st.UUID = NewUUID()
	}
	if st.RendererUUID == "" {
		st.RendererUUID = NewUUID()
	}
	if st.MirrorUDID == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic(err)
		}
		st.MirrorUDID = fmt.Sprintf("%X", b[:])
	}
	st.BootID++
	if err := write(path, st); err != nil {
		return st, err
	}
	return st, nil
}

func write(path string, st State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// NewUUID returns a random RFC 4122 version 4 UUID.
func NewUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
