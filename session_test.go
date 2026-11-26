package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWriteSessionFiles(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	pid := "4242"
	if err := os.MkdirAll(filepath.Join(xdg, "scm-token", "sessions", pid), 0o700); err != nil {
		t.Fatal(err)
	}
	expiry := time.Unix(1795783200, 0)
	grant, err := writeSessionFiles(pid, "github.com", "lgh-token", expiry)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "scm-token", "sessions", pid, "github.com.token"); grant != want {
		t.Fatalf("grant = %s, want %s", grant, want)
	}
	data, err := os.ReadFile(grant)
	if err != nil {
		t.Fatal(err)
	}
	// the token plus one trailing newline
	if got := string(data); got != "lgh-token\n" {
		t.Errorf("token file = %q, want %q", got, "lgh-token\n")
	}
	if fi, err := os.Stat(grant); err != nil {
		t.Fatal(err)
	} else if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("token file mode = %o, want 600", got)
	}
	expiryData, err := os.ReadFile(filepath.Join(xdg, "scm-token", "sessions", pid, "expiry"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(expiryData), "1795783200\n"; got != want {
		t.Errorf("expiry file = %q, want %q", got, want)
	}
}
