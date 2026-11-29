package permint

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stopDir lays a Session dir with a token file into a fresh runtime.
func stopDir(t *testing.T, tokenFile string) string {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	dir := filepath.Join(xdg, "permint", "sessions", "4242")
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

// A live Session: session-start spawned a Service and a Fetch minted
// through it — the stop's revoke DELETE rides to the forge with the
// shipped token as Bearer, the Service process and the Session dir are
// gone, stdout and stderr empty, exit 0. A second stop is one stderr
// line, exit 0.
func TestSessionStopLiveSession(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// the sentinel keeps the spawned test child faithful to the tool,
	// pointed at this test's forge; stopService kills it after
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	grant := strings.TrimSuffix(stdout, "\n")
	dir := sessionDir("4242")
	child, err := readPid(filepath.Join(dir, servicePidFile))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(2*time.Second, func() bool { return !childGone(child) })
	if childGone(child) {
		t.Fatalf("service child %d is not alive", child)
	}
	// the Fetch mints: the Service holds a live token in memory
	t.Setenv("PERMINT_GRANT", grant)
	code, stdout, stderr = runCLI(t, "token")
	if code != 0 || stderr != "" || stdout != "lgh-token\n" {
		t.Fatalf("token: exit %d, stdout %q, stderr %q; want the minted token", code, stdout, stderr)
	}
	sessionToken := strings.TrimSuffix(stdout, "\n")

	code, stdout, stderr = runCLI(t, "session-stop", "4242")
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
		t.Errorf("service child %d survived session-stop", child)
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
		t.Errorf("revoke auth = %q, want the shipped token as Bearer", revoke.auth)
	}

	code, stdout, stderr = runCLI(t, "session-stop", "4242")
	assertOneLine(t, code, 0, stdout, stderr, "token: session-stop — no session for pid 4242, nothing to clean")
}

// A Session whose Service never Fetched holds no token: the stop
// revokes nothing — no forge request at all — and still removes the
// dir, silent, exit 0.
func TestSessionStopNoToken(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t)) // sets the runtime dir; nothing Fetches, so no bw call
	// the sentinel keeps the spawned test child faithful to the tool;
	// stopService kills it after
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	dir := sessionDir("4242")

	code, stdout, stderr = runCLI(t, "session-stop", "4242")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("stop = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
	}
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want none — nothing to revoke", len(*got))
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
}

// A failed revoke: the Service's ERR becomes exactly one stderr line,
// and the cleanup completes anyway — the Service dies, the dir is
// gone, exit 0.
func TestSessionStopFailedRevoke(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 { // the Mint succeeds; the revoke it triggers fails
			return http.StatusCreated, mintSeqBody(1, time.Hour)
		}
		return http.StatusInternalServerError, `{"message":"nope"}`
	})
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	t.Setenv("PERMINT_GRANT", strings.TrimSuffix(stdout, "\n"))
	if code, stdout, stderr := runCLI(t, "token"); code != 0 {
		t.Fatalf("token: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	dir := sessionDir("4242")

	code, stdout, stderr = runCLI(t, "session-stop", "4242")
	if code != 0 || stdout != "" {
		t.Errorf("stop = exit %d, stdout %q; want exit 0, no stdout", code, stdout)
	}
	if strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "revoke failed") ||
		!strings.Contains(stderr, "the session dir is deleted anyway") {
		t.Errorf("stop stderr = %q, want one revoke-failed line ending in the deleted-anyway promise", stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone anyway", err)
	}
}

// A stale pid in service.pid — a Service that died long ago — is
// skipped without a word about it: the dial fails, the fallback finds
// the pid dead, and the cleanup completes silently.
func TestSessionStopStaleServicePid(t *testing.T) {
	srv, got := mintServer(t, http.StatusNoContent, "")
	setForgeBase(t, srv.URL)
	dir := stopDir(t, "")
	// 999999999 is past any pid_max: dead by construction
	if err := os.WriteFile(filepath.Join(dir, servicePidFile), []byte("999999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI(t, "session-stop", "4242")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("stop = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("session dir after stop: %v, want gone", err)
	}
	if len(*got) != 0 {
		t.Errorf("forge requests = %v, want none — no live Service, nothing to revoke", *got)
	}
}

// NoForge (v1) is gone with the token file: the Service remembers the
// Mint's own Host, so a Host with no forge fails the Mint at Fetch
// time and can never hold a token to revoke.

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

// statusFrom runs status on a laid-out Session dir and returns the
// report, so each test asserts on one expected shape.
func statusFrom(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	if len(args) == 0 {
		return runCLI(t, "status")
	}
	return runCLI(t, append([]string{"status"}, args...)...)
}

// A live Session from the sentinel harness: status reports the five
// lines — Host, the Service's own pid, live, one Mint, minutes to the
// Mint's Expiry — and never the token value. The Grant env, the pid
// arg, and the newest-session listing all reach the same Service.
func TestStatusLiveSession(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// the sentinel keeps the spawned test child faithful to the tool;
	// stopService kills it after
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	dir := sessionDir("4242")
	child, err := readPid(filepath.Join(dir, servicePidFile))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(2*time.Second, func() bool { return !childGone(child) })

	// the Fetch mints: the Service holds a live token in memory
	t.Setenv("PERMINT_GRANT", filepath.Join(dir, grantSockFile))
	if code, _, stderr := runCLI(t, "token"); code != 0 || stderr != "" {
		t.Fatalf("token: exit %d, stderr %q; want the minted token", code, stderr)
	}

	code, stdout, stderr = statusFrom(t, "4242")
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	if !strings.HasPrefix(stdout, "Host: github.com\nService PID: "+strconv.Itoa(child)+"\nToken: live\nMints: 1\nTime left: ") {
		t.Errorf("status stdout = %q, want the five v2 lines with the child's pid %d", stdout, child)
	}
	if strings.Contains(stdout, "lgh-token") {
		t.Errorf("status stdout = %q, must never contain the token value", stdout)
	}
	// the minutes count to the idle-kill since 04 — the default 15m,
	// aged a moment since the mint; the Mint's own hour no longer shows
	// spill: 04 swapped the countdown source to the idle-kill clock
	_, minutes, _ := strings.Cut(strings.TrimSuffix(stdout, "\n"), "Time left: ")
	if got, err := strconv.Atoi(strings.TrimSuffix(minutes, "m")); err != nil || got < 14 || got > 15 {
		t.Errorf("Time left = %q, want about the 15m idle window in minutes", minutes)
	}

	// the same report reaches the host-side paths: the pid arg and the
	// newest-session listing, no Grant env needed
	t.Setenv("PERMINT_GRANT", "")
	if _, byPid, _ := statusFrom(t, "4242"); byPid != stdout {
		t.Errorf("status 4242 without the Grant env = %q, want %q", byPid, stdout)
	}
	if _, noPid, _ := statusFrom(t); noPid != stdout {
		t.Errorf("status without a pid = %q, want the newest session's report %q", noPid, stdout)
	}
}

// An already-expired Mint still reads live — the idle clock decides
// now, not the Expiry — and keeps counting the idle window: with the
// cap pinning Mints at one, the monitor's re-Mint is refused and the
// expired token stays the served one.
// spill: 04 swapped the countdown source to the idle-kill clock
func TestStatusExpired(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(-time.Minute)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("PERMINT_MINT_CAP", "1")
	if err := os.MkdirAll(sessionDir("4242"), 0o700); err != nil {
		t.Fatal(err)
	}
	sock, _ := serveTempAt(t, grantSocket("4242"), repo)
	if _, err := fetchToken(sock); err != nil {
		t.Fatalf("fetch: %v", err)
	}

	code, stdout, stderr := statusFrom(t, "4242")
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	want := fmt.Sprintf("Host: github.com\nService PID: %d\nToken: live\nMints: 1\nTime left: ", os.Getpid())
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("status stdout = %q, want %q", stdout, want)
	}
	_, minutes, _ := strings.Cut(strings.TrimSuffix(stdout, "\n"), "Time left: ")
	if got, err := strconv.Atoi(strings.TrimSuffix(minutes, "m")); err != nil || got < 14 || got > 15 {
		t.Errorf("Time left = %q, want about the 15m idle window, not the expired Expiry", minutes)
	}
}

// Without a pid, status reports the newest Session dir by mtime — only
// that dir holds a live Service socket, so only dialing it can answer.
func TestStatusNewestSession(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	oldDir := filepath.Join(xdg, "permint", "sessions", "1111")
	newDir := filepath.Join(xdg, "permint", "sessions", "2222")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	for dir, mod := range map[string]time.Time{oldDir: old, newDir: time.Now().Add(-time.Hour)} {
		if err := os.Chtimes(dir, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	serveTempAt(t, filepath.Join(newDir, grantSockFile), "/tmp/repo")

	code, stdout, stderr := statusFrom(t)
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	want := fmt.Sprintf("Host: -\nService PID: %d\nToken: none\nMints: 0\nTime left: -\n", os.Getpid())
	if stdout != want {
		t.Errorf("status stdout = %q, want the newest session's %q", stdout, want)
	}
}

// forget ends the day: with a live Session holding a minted token and
// Cache files on disk, forget revokes, kills the Service, removes the
// Session dir and every Cache — no Bitwarden, the Gate's repo file
// untouched, exit 0. The dead-Service session and the empty runtime
// are cleaned, not failed.
func TestForget(t *testing.T) {
	t.Run("live session and caches", func(t *testing.T) {
		srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
		setForgeBase(t, srv.URL)
		repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
		callLog, rt := fakeBW(t, mintItem(t))
		t.Setenv("BW_SESSION", fakeSessionKey)
		t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
		t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

		code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
		stopService(t, "4242")
		if code != 0 || stderr != "" || stdout == "" {
			t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
		}
		grant := strings.TrimSuffix(stdout, "\n")
		dir := sessionDir("4242")
		child, err := readPid(filepath.Join(dir, servicePidFile))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(2*time.Second, func() bool { return !childGone(child) })
		// the Fetch mints: the Service holds a live token
		t.Setenv("PERMINT_GRANT", grant)
		code, stdout, stderr = runCLI(t, "token")
		if code != 0 || stdout != "lgh-token\n" {
			t.Fatalf("token: exit %d, stdout %q, stderr %q; want the minted token", code, stdout, stderr)
		}
		sessionToken := strings.TrimSuffix(stdout, "\n")
		// from here on, any Bitwarden call is a sentinel failure
		marker := bwSentinel(t)
		// fake Cache files, one backdated and one fresh
		secrets := filepath.Join(rt, "permint", "secrets")
		if err := os.MkdirAll(secrets, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"github.com.params", "github.com.secret"} {
			if err := os.WriteFile(filepath.Join(secrets, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		old := time.Now().Add(-48 * time.Hour)
		if err := os.Chtimes(filepath.Join(secrets, "github.com.params"), old, old); err != nil {
			t.Fatal(err)
		}
		repoFile := filepath.Join(repo, ".scratch", "projectinfo.md")
		before, err := os.ReadFile(repoFile)
		if err != nil {
			t.Fatal(err)
		}

		code, stdout, stderr = runCLI(t, "forget")
		if code != 0 {
			t.Errorf("forget exit = %d, want 0 (stderr %q)", code, stderr)
		}
		if stdout != "" {
			t.Errorf("forget stdout = %q, want empty", stdout)
		}
		waitFor(2*time.Second, func() bool { return childGone(child) })
		if !childGone(child) {
			t.Errorf("service child %d survived forget", child)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("session dir after forget: %v, want gone", err)
		}
		if len(*got) != 2 {
			t.Fatalf("forge requests = %d (%v), want mint + revoke", len(*got), *got)
		}
		revoke := (*got)[1]
		if revoke.method != http.MethodDelete || revoke.path != "/installation/token" || revoke.auth != "Bearer "+sessionToken {
			t.Errorf("revoke = %s %s (%s), want DELETE /installation/token with the shipped token", revoke.method, revoke.path, revoke.auth)
		}
		if matches, _ := filepath.Glob(filepath.Join(secrets, "*")); len(matches) != 0 {
			t.Errorf("cache files %v after forget, want none", matches)
		}
		assertNoBW(t, marker)
		if calls := bwCalls(t, callLog); len(calls) != 1 {
			t.Errorf("bw calls = %v, want only the Mint's lookup", calls)
		}
		after, err := os.ReadFile(repoFile)
		if err != nil || string(after) != string(before) {
			t.Errorf("repo file changed: %v", err)
		}
	})
	t.Run("dead service is cleaned", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		dir := sessionDir("4242")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		dead := filepath.Join(dir, servicePidFile)
		if err := os.WriteFile(dead, []byte("999999999\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := runCLI(t, "forget")
		if code != 0 || stdout != "" || stderr != "" {
			t.Errorf("forget = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("session dir after forget: %v, want gone", err)
		}
	})
	t.Run("quiet empty", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		if code, stdout, stderr := runCLI(t, "forget"); code != 0 || stdout != "" || stderr != "" {
			t.Errorf("forget = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
		}
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		if code, stdout, stderr := runCLI(t, "forget"); code != 0 || stdout != "" || stderr != "" {
			t.Errorf("forget = exit %d, stdout %q, stderr %q; want a silent exit 0", code, stdout, stderr)
		}
	})
	t.Run("arg is a usage error", func(t *testing.T) {
		if code, _, stderr := runCLI(t, "forget", "extra"); code != 2 || !strings.Contains(stderr, "Error:") {
			t.Errorf("forget extra = exit %d, stderr %q; want a usage error, exit 2", code, stderr)
		}
	})
}
