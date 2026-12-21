package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsAndConfigPath(t *testing.T) {
	for _, n := range []string{"URL", "TOKEN", "TENANT", "CONFIG"} {
		t.Setenv("KOOPER8_"+n, "")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(dir, "kooper8", "config.json")
	if p, _ := ConfigPath(); p != path {
		t.Fatalf("config path %s, want %s", p, path)
	}
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, []byte(`{"url":"https://saved.example.com/api","token":"op8p_saved"}`), 0o600))
	if c, err := Load(); err != nil || c.Token != "op8p_saved" || c.URL != "https://saved.example.com/api" {
		t.Fatalf("saved config not read: %+v %v", c, err)
	}
	t.Setenv("KOOPER8_URL", "https://env.example.com/api")
	if c, err := Load(); err != nil || c.URL != "https://env.example.com/api" || c.Token != "op8p_saved" {
		t.Fatalf("KOOPER8_URL does not override: %+v %v", c, err)
	}
	t.Setenv("KOOPER8_CONFIG", "/somewhere/else.json")
	if p, _ := ConfigPath(); p != "/somewhere/else.json" {
		t.Fatalf("KOOPER8_CONFIG ignored: %s", p)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
