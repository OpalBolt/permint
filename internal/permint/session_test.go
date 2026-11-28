package permint

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWriteSessionFiles(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	pid := "4242"
	if err := os.MkdirAll(filepath.Join(xdg, "permint", "sessions", pid), 0o700); err != nil {
		t.Fatal(err)
	}
	expiry := time.Unix(1795783200, 0)
	grant, err := writeSessionFiles(pid, "github.com", "lgh-token", expiry)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(xdg, "permint", "sessions", pid, "github.com.token"); grant != want {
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
	expiryData, err := os.ReadFile(filepath.Join(xdg, "permint", "sessions", pid, "expiry"))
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

// setExpiry writes the epoch the status reads; ttl before now.
func setExpiry(t *testing.T, dir string, ttl time.Duration) {
	t.Helper()
	expiry := time.Now().Add(ttl).Truncate(time.Second).Unix()
	if err := os.WriteFile(filepath.Join(dir, "expiry"), []byte(strconv.FormatInt(expiry, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A live Session from the sentinel harness: status prints the three
// lines — Host, the minutes from the expiry file, the live child's pid —
// and never the token value.
func TestStatusLiveSession(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	grant, _ := childSession(t, srv.URL, "4242", repo)
	dir := filepath.Dir(grant)
	child := childPid(t, dir)

	code, stdout, stderr := statusFrom(t, "4242")
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	if !strings.HasPrefix(stdout, "Host: github.com\nTime left: ") {
		t.Fatalf("status stdout = %q, want Host then Time left", stdout)
	}
	if !strings.HasSuffix(stdout, "\nRefresher PID: "+strconv.Itoa(child)+"\n") {
		t.Errorf("status stdout = %q, want Refresher PID %d", stdout, child)
	}
	// the minutes come from the expiry file; it aged a moment since the print
	_, rest, _ := strings.Cut(stdout, "Time left: ")
	minutes, _, _ := strings.Cut(rest, "m\n")
	data, err := os.ReadFile(grant)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSuffix(string(data), "\n")
	if strings.Contains(stdout, token) {
		t.Errorf("status stdout = %q, must never contain the token value", stdout)
	}
	// the minutes come from the expiry file; it aged a moment since the print
	data, err = os.ReadFile(filepath.Join(dir, "expiry"))
	if err != nil {
		t.Fatal(err)
	}
	exp, _ := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	want := (exp - time.Now().Unix()) / 60
	if got, _ := strconv.ParseInt(minutes, 10, 64); got != want && got != want+1 {
		t.Errorf("Time left = %sm, want %dm (from expiry %d)", minutes, want, exp)
	}

	// the same Session is also the newest one: status without a pid matches
	if _, noPid, _ := statusFrom(t); noPid != stdout {
		t.Errorf("status without a pid = %q, want the newest session's report %q", noPid, stdout)
	}
}

// A dead Refresher: the pid line is a dash, never a stale number.
func TestStatusDeadRefresher(t *testing.T) {
	dir := stopDir(t, "github.com.token")
	setExpiry(t, dir, 90*time.Second) // 1m
	// 999999999 is past any pid_max: dead by construction
	if err := os.WriteFile(filepath.Join(dir, "refresher.pid"), []byte("999999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := statusFrom(t, "4242")
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	if want := "Host: github.com\nTime left: 1m\nRefresher PID: -\n"; stdout != want {
		t.Errorf("status stdout = %q, want %q", stdout, want)
	}
}

// An expired Session reads 0m; a non-integer expiry keeps the dash
// instead of panicking.
func TestStatusExpired(t *testing.T) {
	t.Run("expired", func(t *testing.T) {
		dir := stopDir(t, "github.com.token")
		setExpiry(t, dir, -10*time.Second)
		_, stdout, _ := statusFrom(t, "4242")
		if want := "Host: github.com\nTime left: 0m\nRefresher PID: -\n"; stdout != want {
			t.Errorf("status stdout = %q, want %q", stdout, want)
		}
	})
	t.Run("non-integer expiry", func(t *testing.T) {
		dir := stopDir(t, "github.com.token")
		if err := os.WriteFile(filepath.Join(dir, "expiry"), []byte("soon\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stdout, _ := statusFrom(t, "4242")
		if want := "Host: github.com\nTime left: -\nRefresher PID: -\n"; stdout != want {
			t.Errorf("status stdout = %q, want %q", stdout, want)
		}
	})
}

// The fourth line appears only for a failed re-mint, and it is the last
// matching log line, verbatim. A clean log leaves three lines.
func TestStatusRemintFailureLine(t *testing.T) {
	t.Run("last failure wins", func(t *testing.T) {
		dir := stopDir(t, "github.com.token")
		log := "token: refresher started\n" +
			"token: re-mint failed — older\n" +
			"token: re-mint failed — boom\n"
		if err := os.WriteFile(filepath.Join(dir, "refresher.log"), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stdout, _ := statusFrom(t, "4242")
		if want := "Host: github.com\nTime left: -\nRefresher PID: -\ntoken: re-mint failed — boom\n"; stdout != want {
			t.Errorf("status stdout = %q, want %q", stdout, want)
		}
	})
	t.Run("no failure, three lines", func(t *testing.T) {
		dir := stopDir(t, "github.com.token")
		if err := os.WriteFile(filepath.Join(dir, "refresher.log"), []byte("token: refresher started\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, stdout, _ := statusFrom(t, "4242")
		if want := "Host: github.com\nTime left: -\nRefresher PID: -\n"; stdout != want {
			t.Errorf("status stdout = %q, want three lines only, got %q", stdout, want)
		}
	})
}

// Without a pid, status reports the newest Session dir by mtime.
func TestStatusNewestSession(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	oldDir := filepath.Join(xdg, "permint", "sessions", "1111")
	newDir := filepath.Join(xdg, "permint", "sessions", "2222")
	for _, dir := range []string{oldDir, newDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "github.com.token"), []byte("lgh-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	for dir, mod := range map[string]time.Time{oldDir: old, newDir: time.Now().Add(-time.Hour)} {
		if err := os.Chtimes(dir, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	// only the newest dir carries a live-ish expiry, so the minutes name it
	setExpiry(t, newDir, 45*time.Minute+30*time.Second)

	code, stdout, stderr := statusFrom(t)
	if code != 0 || stderr != "" {
		t.Fatalf("status = exit %d, stderr %q; want a clean report", code, stderr)
	}
	if want := "Host: github.com\nTime left: 45m\nRefresher PID: -\n"; stdout != want {
		t.Errorf("status stdout = %q, want the newest session's %q", stdout, want)
	}
	if strings.Contains(stdout, "lgh-token") {
		t.Errorf("status stdout = %q, must never contain the token value", stdout)
	}
}
