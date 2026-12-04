package config

import (
	"path/filepath"
	"testing"
)

func TestExampleConfigParses(t *testing.T) {
	cfg, found, err := Load(filepath.Join("..", "..", "goodlna.example.toml"))
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if cfg.Name != "客厅媒体库" || cfg.Port != 8200 || len(cfg.Shares) != 2 ||
		cfg.Shares[0].Path != `D:\Videos` || cfg.Shares[1].Name != "音乐" || cfg.NotifyInterval != 895 {
		t.Fatalf("%+v", cfg)
	}
}

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Fatal("no shares should be an error")
	}
	cfg.Shares = []Share{{Path: dir}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Shares[0].Name != filepath.Base(dir) {
		t.Fatalf("default name: %q", cfg.Shares[0].Name)
	}
	cfg.Shares = []Share{{Path: filepath.Join(dir, "missing")}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("missing dir should be an error")
	}
}

func TestPrepareMissingShare(t *testing.T) {
	dir := t.TempDir()
	gone := filepath.Join(dir, "unplugged")
	cfg := Default()
	cfg.Shares = []Share{{Path: dir}, {Path: gone}}
	warnings, missing, err := cfg.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || len(missing) != 1 || missing[0] != gone {
		t.Fatalf("warnings=%q missing=%q", warnings, missing)
	}
	if len(cfg.Shares) != 1 || cfg.Shares[0].Path != dir {
		t.Fatalf("kept: %+v", cfg.Shares)
	}
}
