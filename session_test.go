package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

// stopDir lays a Session dir with a token file into a fresh runtime.
func stopDir(t *testing.T, tokenFile string) string {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	dir := filepath.Join(xdg, "scm-token", "sessions", "4242")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if tokenFile != "" {
		if err := os.WriteFile(filepath.Join(dir, tokenFile), []byte("lgh-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A live session: the Refresher child dies, the revoke DELETE rides to
// the forge with the session token as Bearer, the directory is gone,
// stdout empty, exit 0 — and a second stop is one stderr line, exit 0.
func TestSessionStopLiveSession(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	repo := fixtureRepo(t, "token source: scm-token", "https://github.com/o/r.git")
	grant, _ := childSession(t, srv.URL, "4242", repo)
	dir := filepath.Dir(grant)
	child := childPid(t, dir)
	waitFor(2*time.Second, func() bool { return !childGone(child) })
	if childGone(child) {
		t.Fatalf("refresher child %d never came alive", child)
	}
	data, err := os.ReadFile(grant)
	if err != nil {
		t.Fatal(err)
	}
	sessionToken := strings.TrimSuffix(string(data), "\n")

	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	if code != 0 {
		t.Errorf("exit = %d, want 0 (stderr %q)", code, stderr)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	waitFor(2*time.Second, func() bool { return childGone(child) })
	if !childGone(child) {
		t.Errorf("refresher child %d survived session-stop", child)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
	if len(*got) != 2 {
		t.Fatalf("forge requests = %d (%v), want mint + revoke", len(*got), *got)
	}
	revoke := (*got)[1]
	if revoke.method != http.MethodDelete || revoke.path != "/installation/token" {
		t.Errorf("revoke request = %s %s, want DELETE /installation/token", revoke.method, revoke.path)
	}
	if revoke.auth != "Bearer "+sessionToken {
		t.Errorf("revoke auth = %q, want the session token as Bearer", revoke.auth)
	}

	code, stdout, stderr = runCLI(t, "session-stop", "4242")
	assertOneLine(t, code, 0, stdout, stderr, "token: session-stop — no session for pid 4242, nothing to clean")
}

// A Session dir without a token file: the stop skips the revoke
// silently and still removes the directory, exit 0.
func TestSessionStopNoTokenFile(t *testing.T) {
	dir := stopDir(t, "")
	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("stop = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
}

// A failed revoke: exactly one stderr line, and the cleanup completes
// anyway — the directory is gone, exit 0.
func TestSessionStopFailedRevoke(t *testing.T) {
	srv, got := mintServer(t, http.StatusInternalServerError, `{"message":"nope"}`)
	setForgeBase(t, srv.URL)
	dir := stopDir(t, "github.com.token")
	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	assertOneLine(t, code, 0, stdout, stderr,
		"token: session-stop — revoke for github.com failed, the session dir is deleted anyway")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone anyway", err)
	}
	if len(*got) != 1 || (*got)[0].method != http.MethodDelete {
		t.Errorf("forge requests = %v, want one DELETE", *got)
	}
}

// A stale pid in refresher.pid is skipped without a word about it; the
// revoke still runs and the cleanup completes silently.
func TestSessionStopStaleRefresherPid(t *testing.T) {
	srv, got := mintServer(t, http.StatusNoContent, "")
	setForgeBase(t, srv.URL)
	dir := stopDir(t, "github.com.token")
	// 999999999 is past any pid_max: dead by construction
	if err := os.WriteFile(filepath.Join(dir, "refresher.pid"), []byte("999999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("stop = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
	if len(*got) != 1 || (*got)[0].method != http.MethodDelete {
		t.Errorf("forge requests = %v, want the revoke DELETE", *got)
	}
}

// A token file whose Host maps to no forge: one stderr line, no revoke
// attempt, the cleanup completes.
func TestSessionStopNoForge(t *testing.T) {
	dir := stopDir(t, "gitlab.com.token")
	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	assertOneLine(t, code, 0, stdout, stderr,
		"token: session-stop — no forge for Host gitlab.com, skipping the revoke")
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
}

// A non-numeric pid never touches the runtime: one stderr line, exit 0,
// the Session dir and its files intact.
func TestSessionStopBadPidUntouched(t *testing.T) {
	dir := stopDir(t, "github.com.token")
	code, stdout, stderr := runCLI(t, "session-stop", "42abc")
	assertOneLine(t, code, 0, stdout, stderr,
		"token: session-stop — pid 42abc is not a pid, nothing to clean")
	if _, err := os.Stat(filepath.Join(dir, "github.com.token")); err != nil {
		t.Errorf("runtime touched by a non-pid stop: %v", err)
	}
}
