package client

import (
	"os"
	"path/filepath"
	"testing"
)

// The CLI was called kag: its settings and saved config keep working.
func TestFormerNameStillWorks(t *testing.T) {
	for _, n := range []string{"URL", "TOKEN", "TENANT", "CONFIG"} {
		t.Setenv("OPER8_"+n, "")
		t.Setenv("KAG_"+n, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	// Settings: the new name wins, the old one is the fallback.
	t.Setenv("KAG_URL", "https://old.example.com/api")
	if Env("URL") != "https://old.example.com/api" {
		t.Fatalf("KAG_URL ignored: %q", Env("URL"))
	}
	t.Setenv("OPER8_URL", "https://new.example.com/api")
	if Env("URL") != "https://new.example.com/api" {
		t.Fatalf("OPER8_URL does not win: %q", Env("URL"))
	}

	// Config: nothing saved yet is the new path.
	newPath, oldPath := filepath.Join(dir, "oper8", "config.json"), filepath.Join(dir, "kag", "config.json")
	if p, _ := ConfigPath(); p != newPath {
		t.Fatalf("fresh config path %s, want %s", p, newPath)
	}
	// A config saved by kag is read...
	must(t, os.MkdirAll(filepath.Dir(oldPath), 0o700))
	must(t, os.WriteFile(oldPath, []byte(`{"url":"https://old.example.com/api","token":"kap_old"}`), 0o600))
	t.Setenv("OPER8_URL", "")
	t.Setenv("KAG_URL", "")
	if c, err := Load(); err != nil || c.Token != "kap_old" || c.URL != "https://old.example.com/api" {
		t.Fatalf("old config not read: %+v %v", c, err)
	}
	// ...until a new one exists.
	must(t, os.MkdirAll(filepath.Dir(newPath), 0o700))
	must(t, os.WriteFile(newPath, []byte(`{"url":"https://new.example.com/api","token":"kap_new"}`), 0o600))
	if c, err := Load(); err != nil || c.Token != "kap_new" {
		t.Fatalf("new config not preferred: %+v %v", c, err)
	}
	// KAG_CONFIG still moves it.
	t.Setenv("KAG_CONFIG", "/somewhere/else.json")
	if p, _ := ConfigPath(); p != "/somewhere/else.json" {
		t.Fatalf("KAG_CONFIG ignored: %s", p)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
