package scmtoken

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	fakeSessionKey = "test-session-key"
	// fakeBWScript is the fake bw first on PATH: it logs every argv
	// (plus the BW_SESSION it saw, for get) and serves fixture data.
	// Behaviour knobs are env vars so every test shares one script.
	fakeBWScript = `#!/bin/sh
printf '%s\n' "$*" >>"$BW_CALL_LOG"
case "$1" in
unlock)
	if [ -n "${BW_FAKE_UNLOCK_FAIL:-}" ]; then exit 1; fi
	if [ -n "${BW_FAKE_UNLOCK_EMPTY:-}" ]; then exit 0; fi
	printf '%s\n' ` + fakeSessionKey + `
	;;
get)
	printf '%s\n' "session=${BW_SESSION:-}" >>"$BW_SESSION_LOG"
	if [ -n "${BW_FAKE_LOOKUP_FAIL:-}" ]; then exit 3; fi
	cat "$BW_ITEM_FILE"
	;;
*)
	echo "fake bw: unexpected args: $*" >&2
	exit 9
	;;
esac
`
	itemJSON = `{
  "notes": "-----BEGIN RSA PRIVATE KEY-----\nMIIfake\n-----END RSA PRIVATE KEY-----\n",
  "fields": [
    {"name": "APP_ID", "value": "1234"},
    {"name": "INSTALLATION_ID", "value": "5678"}
  ]
}`
	wantPEM = "-----BEGIN RSA PRIVATE KEY-----\nMIIfake\n-----END RSA PRIVATE KEY-----\n"
)

// fakeBW puts a fake bw FIRST on PATH (the real bw exists on this
// machine; PATH ordering is what keeps the test offline) and points
// XDG_RUNTIME_DIR at a temp dir. It returns the call-log path and the
// runtime dir.
func fakeBW(t *testing.T, item string) (callLog, runtimeDir string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "bw"), []byte(fakeBWScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	log := filepath.Join(dir, "calls.log")
	t.Setenv("BW_CALL_LOG", log)
	t.Setenv("BW_SESSION_LOG", filepath.Join(dir, "sessions.log"))
	itemFile := filepath.Join(dir, "item.json")
	if err := os.WriteFile(itemFile, []byte(item), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BW_ITEM_FILE", itemFile)
	rt := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", rt)
	return log, rt
}

// bwCalls returns one entry per fake bw invocation so far.
func bwCalls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, line := range strings.Split(string(data), "\n") {
		if line != "" {
			calls = append(calls, line)
		}
	}
	return calls
}

func cachePath(rt, name string) string {
	return filepath.Join(rt, "scm-token", "secrets", name)
}

func assertModes(t *testing.T, rt string) {
	t.Helper()
	for _, dir := range []string{filepath.Join(rt, "scm-token"), filepath.Join(rt, "scm-token", "secrets")} {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Fatalf("%s mode = %o, want 700", dir, got)
		}
	}
	for _, name := range []string{"github.com.params", "github.com.secret"} {
		fi, err := os.Stat(cachePath(rt, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("%s mode = %o, want 600", name, got)
		}
	}
}

// BW_SESSION set: the unlock branch never runs.
func TestLoadSecretWithSessionEnvSkipsUnlock(t *testing.T) {
	callLog, rt := fakeBW(t, itemJSON)
	t.Setenv("BW_SESSION", "env-session-key")
	s, err := (&Vault{}).LoadSecret("github.com")
	if err != nil {
		t.Fatal(err)
	}
	if s.PrivateKeyPEM != wantPEM || s.AppID != "1234" || s.InstallationID != "5678" {
		t.Fatalf("secret = %+v", s)
	}
	calls := bwCalls(t, callLog)
	if want := []string{"get item scm-token/github.com"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("bw calls = %v, want %v", calls, want)
	}
	params, err := os.ReadFile(cachePath(rt, "github.com.params"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "APP_ID=1234\nINSTALLATION_ID=5678\n"; string(params) != want {
		t.Fatalf("params = %q, want %q", params, want)
	}
	secret, err := os.ReadFile(cachePath(rt, "github.com.secret"))
	if err != nil {
		t.Fatal(err)
	}
	if string(secret) != wantPEM {
		t.Fatalf("secret = %q, want %q", secret, wantPEM)
	}
	assertModes(t, rt)
}

// BW_SESSION unset: exactly one unlock on the first mint; a warm Cache
// never invokes bw again.
func TestLoadSecretUnlocksOnceThenReadsWarmCache(t *testing.T) {
	callLog, rt := fakeBW(t, itemJSON)
	v := &Vault{}
	if _, err := v.LoadSecret("github.com"); err != nil {
		t.Fatal(err)
	}
	calls := bwCalls(t, callLog)
	if want := []string{"unlock --raw", "get item scm-token/github.com"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("bw calls = %v, want %v", calls, want)
	}
	sessions, err := os.ReadFile(filepath.Join(filepath.Dir(callLog), "sessions.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.TrimSpace(string(sessions)), "session="+fakeSessionKey; got != want {
		t.Fatalf("get item ran with %q, want %q", got, want)
	}
	s, err := v.LoadSecret("github.com")
	if err != nil {
		t.Fatal(err)
	}
	if s.PrivateKeyPEM != wantPEM || s.AppID != "1234" || s.InstallationID != "5678" {
		t.Fatalf("warm secret = %+v", s)
	}
	if calls := bwCalls(t, callLog); len(calls) != 2 {
		t.Fatalf("warm mint invoked bw again: %v", calls)
	}
	assertModes(t, rt)
}

// Params are written before the secret, so a crash between the writes
// leaves a cold Cache.
func TestFillWritesParamsBeforeSecret(t *testing.T) {
	_, rt := fakeBW(t, itemJSON)
	if _, err := (&Vault{}).LoadSecret("github.com"); err != nil {
		t.Fatal(err)
	}
	paramsFi, err := os.Stat(cachePath(rt, "github.com.params"))
	if err != nil {
		t.Fatal(err)
	}
	secretFi, err := os.Stat(cachePath(rt, "github.com.secret"))
	if err != nil {
		t.Fatal(err)
	}
	if paramsFi.ModTime().After(secretFi.ModTime()) {
		t.Fatalf("params mtime %v is after secret mtime %v", paramsFi.ModTime(), secretFi.ModTime())
	}
}

// Every fill failure fails the mint with one clear error and leaves
// neither cache file.
func TestFillFailuresLeaveNoCache(t *testing.T) {
	cases := []struct {
		name  string
		item  string
		setup func(t *testing.T)
		want  string
	}{
		{"unlock fails", itemJSON, func(t *testing.T) { t.Setenv("BW_FAKE_UNLOCK_FAIL", "1") },
			"no BW_SESSION and bw unlock failed"},
		{"unlock prints nothing", itemJSON, func(t *testing.T) { t.Setenv("BW_FAKE_UNLOCK_EMPTY", "1") },
			"no BW_SESSION and bw unlock failed"},
		{"lookup fails", itemJSON, func(t *testing.T) { t.Setenv("BW_FAKE_LOOKUP_FAIL", "1") },
			"bw lookup scm-token/github.com failed"},
		{"empty notes", `{"notes": ""}`, nil, "bw item scm-token/github.com has no notes"},
		{"missing notes", `{"fields": []}`, nil, "bw item scm-token/github.com has no notes"},
		{"unreadable fields", `{"notes": "x", "fields": "nope"}`, nil,
			"bw item scm-token/github.com has unreadable fields"},
		{"no APP_ID", `{"notes": "x", "fields": [{"name": "INSTALLATION_ID", "value": "5678"}]}`, nil,
			"bw item scm-token/github.com has no APP_ID field"},
		{"no INSTALLATION_ID", `{"notes": "x", "fields": [{"name": "APP_ID", "value": "1234"}]}`, nil,
			"bw item scm-token/github.com has no INSTALLATION_ID field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rt := fakeBW(t, tc.item)
			if tc.setup != nil {
				tc.setup(t)
			}
			if _, err := (&Vault{}).LoadSecret("github.com"); err == nil {
				t.Fatal("want error")
			} else if err.Error() != tc.want {
				t.Fatalf("err = %q, want %q", err, tc.want)
			}
			if _, err := os.Stat(filepath.Join(rt, "scm-token", "secrets")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("no cache dir expected after failed fill, got %v", err)
			}
		})
	}
}

// A failed write after the params file leaves no params behind, so the
// next mint sees a cold Cache.
func TestFailedSecretWriteRemovesParams(t *testing.T) {
	_, rt := fakeBW(t, itemJSON)
	if err := os.MkdirAll(filepath.Join(rt, "scm-token", "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	// a directory at the secret path makes the secret write fail while
	// remaining cold (the warm signal needs a regular file)
	if err := os.Mkdir(cachePath(rt, "github.com.secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Vault{}).LoadSecret("github.com"); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(cachePath(rt, "github.com.params")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("params left behind after failed fill: %v", err)
	}
}

// A partial write (params present, secret absent) heals: the next mint
// refills both files from bw.
func TestPartialWriteHeals(t *testing.T) {
	callLog, rt := fakeBW(t, itemJSON)
	v := &Vault{}
	if _, err := v.LoadSecret("github.com"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cachePath(rt, "github.com.secret")); err != nil {
		t.Fatal(err)
	}
	s, err := v.LoadSecret("github.com")
	if err != nil {
		t.Fatalf("heal failed: %v", err)
	}
	if s.PrivateKeyPEM != wantPEM {
		t.Fatalf("healed secret = %q", s.PrivateKeyPEM)
	}
	if _, err := os.Stat(cachePath(rt, "github.com.secret")); err != nil {
		t.Fatalf("secret not refilled: %v", err)
	}
	// the heal re-runs `bw get item`; the session key is already held
	// for the process, so unlock does not run twice
	calls := bwCalls(t, callLog)
	if want := []string{"unlock --raw", "get item scm-token/github.com",
		"get item scm-token/github.com"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("bw calls = %v, want %v", calls, want)
	}
}

// An unset XDG_RUNTIME_DIR fails before any bw process starts.
func TestRuntimeDirUnsetFails(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", "")
	_, err := (&Vault{}).LoadSecret("github.com")
	if err == nil || err.Error() != "XDG_RUNTIME_DIR is not set" {
		t.Fatalf("err = %v, want XDG_RUNTIME_DIR is not set", err)
	}
}
