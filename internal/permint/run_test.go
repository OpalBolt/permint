package permint

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSessionStopClosed(t *testing.T) {
	marker := bwSentinel(t)

	t.Run("no runtime dir", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		code, stdout, stderr := runCLI(t, "session-stop", "4242")
		assertOneLine(t, code, 0, stdout, stderr, "token: session-stop — no session for pid 4242, nothing to clean")
	})
	t.Run("no session dir", func(t *testing.T) {
		xdg := t.TempDir()
		if err := os.MkdirAll(filepath.Join(xdg, "permint"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		code, stdout, stderr := runCLI(t, "session-stop", "4242")
		assertOneLine(t, code, 0, stdout, stderr, "token: session-stop — no session for pid 4242, nothing to clean")
	})
	for _, pid := range []string{"../../..", "42abc", ""} {
		t.Run("pid "+strconv.Quote(pid), func(t *testing.T) {
			t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
			code, stdout, stderr := runCLI(t, "session-stop", pid)
			assertOneLine(t, code, 0, stdout, stderr, "token: session-stop — pid "+pid+" is not a pid, nothing to clean")
		})
	}
	assertNoBW(t, marker)
}

func TestStatusClosed(t *testing.T) {
	marker := bwSentinel(t)

	t.Run("no runtime dir", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		code, stdout, stderr := runCLI(t, "status")
		assertOneLine(t, code, 1, stdout, stderr, "token: status — no session")
	})
	t.Run("no sessions", func(t *testing.T) {
		xdg := t.TempDir()
		if err := os.MkdirAll(filepath.Join(xdg, "permint"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		code, stdout, stderr := runCLI(t, "status")
		assertOneLine(t, code, 1, stdout, stderr, "token: status — no session")
	})
	t.Run("pid with no session", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		code, stdout, stderr := runCLI(t, "status", "999999")
		assertOneLine(t, code, 1, stdout, stderr, "token: status — no session for pid 999999")
	})
	t.Run("pid is not a pid", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		code, stdout, stderr := runCLI(t, "status", "../../..")
		assertOneLine(t, code, 1, stdout, stderr, "token: status — pid ../../.. is not a pid")
	})
	assertNoBW(t, marker)
}

func TestAIUsageClosed(t *testing.T) {
	marker := bwSentinel(t)

	t.Run("no runtime dir", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		code, stdout, stderr := runCLI(t, "ai-usage")
		assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — XDG_RUNTIME_DIR is unset, no Session can exist here")
	})
	t.Run("no sessions", func(t *testing.T) {
		xdg := t.TempDir()
		if err := os.MkdirAll(filepath.Join(xdg, "permint"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		code, stdout, stderr := runCLI(t, "ai-usage")
		assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — no session: this launch is tokenless (closed Gate or failed Mint)")
	})
	t.Run("pid with no session", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		code, stdout, stderr := runCLI(t, "ai-usage", "999999")
		assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — no session for pid 999999")
	})
	t.Run("pid is not a pid", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
		code, stdout, stderr := runCLI(t, "ai-usage", "../../..")
		assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — pid ../../.. is not a pid")
	})
	t.Run("session whose Grant socket is gone", func(t *testing.T) {
		xdg := t.TempDir()
		if err := os.MkdirAll(filepath.Join(xdg, "permint", "sessions", "4242"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		code, stdout, stderr := runCLI(t, "ai-usage", "4242")
		if code != 1 || stdout != "" || strings.Count(stderr, "\n") != 1 ||
			!strings.HasPrefix(stderr, "token: ai-usage — cannot connect to "+grantSocket("4242")) {
			t.Errorf("ai-usage 4242: exit %d, stdout %q, stderr %q; want one dead-socket line", code, stdout, stderr)
		}
	})
	assertNoBW(t, marker)
}

func TestUsageErrorsExit2(t *testing.T) {
	cases := [][]string{
		{},
		{"nonsense"},
		{"help"},
		{"completion"},
		{"--bogus"},
		{"status", "--bogus"},
		{"session-start", "1"},
		{"session-start", "1", "/tmp/repo", "extra"},
		{"session-stop"},
		{"session-stop", "1", "2"},
		{"status", "1", "2"},
		{"ai-usage", "1", "2"},
		{"token", "extra"},
		{"_service", "1"},
		{"_service", "1", "2", "3"},
		{"_credential"},
		{"_credential", "get", "extra"},
	}
	for _, args := range cases {
		name := strings.Join(args, " ")
		if name == "" {
			name = "(no arguments)"
		}
		t.Run(name, func(t *testing.T) {
			code, _, stderr := runCLI(t, args...)
			if code != 2 {
				t.Errorf("exit = %d, want 2 (stderr: %q)", code, stderr)
			}
			if !strings.Contains(stderr, "Error:") {
				t.Errorf("stderr = %q, want cobra's error line", stderr)
			}
		})
	}
}

func TestServiceHiddenFromUsage(t *testing.T) {
	for _, hidden := range []string{"_service", "_credential"} {
		usage := newRoot().UsageString()
		if strings.Contains(usage, hidden) {
			t.Errorf("usage text leaks %s:\n%s", hidden, usage)
		}
	}
}

// mintBody is the fake GitHub's mint response for expiry.
func mintBody(exp time.Time) string {
	return fmt.Sprintf(`{"token":"lgh-token","expires_at":%q}`, exp.Format(time.RFC3339))
}

// setForgeBase points the process Forge at an httptest URL for the test
// and restores it afterwards.
func setForgeBase(t *testing.T, url string) {
	t.Helper()
	saved := mintForge.baseURL
	mintForge.baseURL = url
	t.Cleanup(func() { mintForge.baseURL = saved })
}

// stopService kills the child a session-start spawned, so no test
// leaves a Service running after the suite.
func stopService(t *testing.T, pid string) {
	t.Helper()
	if child, err := readPid(filepath.Join(sessionDir(pid), servicePidFile)); err == nil {
		t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	}
}

// Happy path: open gate, launch — the Grant is the absolute socket path
// on stdout, stderr empty, exit 0, and the Session dir holds exactly
// socket, pid file, log: never a token, no Mint, no Bitwarden. The
// first Fetch Mints through the spawned child; the second reuses that
// Mint.
func TestSessionStartSpawnsService(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour).Truncate(time.Second).UTC()))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// the sentinel keeps the spawned test child faithful to the tool,
	// pointed at this test's forge; stopService kills it after.
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 {
		t.Errorf("exit = %d, want 0 (stderr %q)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	dir := filepath.Join(rt, "permint", "sessions", "4242")
	want := filepath.Join(dir, grantSockFile) + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	grant := strings.TrimSuffix(stdout, "\n")
	if !filepath.IsAbs(grant) {
		t.Errorf("grant = %q, want an absolute path", grant)
	}
	// the Session dir holds socket, pid file, log — never a token
	for _, name := range []string{grantSockFile, servicePidFile, serviceLogFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("session-start made no %s: %v", name, err)
		}
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.token")); len(matches) != 0 {
		t.Errorf("token files %v in the Session dir, want none", matches)
	}
	if _, err := os.Stat(filepath.Join(dir, "expiry")); !os.IsNotExist(err) {
		t.Errorf("expiry file written at launch: %v", err)
	}
	// no Mint before the first Fetch; the pre-warm did pull the Cache
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want 0 before the first Fetch", len(*got))
	}
	if calls := bwCalls(t, callLog); len(calls) != 1 || calls[0] != "get item permint/github.com" {
		t.Errorf("bw calls = %v, want exactly the pre-warm's one get", calls)
	}
	// the pid file is 0600 and names a live child on /dev/null + the log
	pidPath := filepath.Join(dir, servicePidFile)
	if fi, err := os.Stat(pidPath); err != nil {
		t.Fatal(err)
	} else if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Errorf("service pid file mode = %o, want 600", mode)
	}
	child, err := readPid(pidPath)
	if err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, serviceLogFile)
	waitFor(2*time.Second, func() bool { return !childGone(child) })
	if childGone(child) {
		t.Fatalf("service child %d is not alive", child)
	}
	if gotFD := fdTarget(child, "0"); gotFD != "/dev/null" {
		t.Errorf("child stdin = %q, want /dev/null", gotFD)
	}
	for _, fd := range []string{"1", "2"} {
		if gotFD := fdTarget(child, fd); gotFD != logPath {
			t.Errorf("child fd/%s = %q, want %q", fd, gotFD, logPath)
		}
	}
	// the first Fetch mints through the child, through the Grant
	t.Setenv("PERMINT_GRANT", grant)
	code, stdout, stderr = runCLI(t, "token")
	if code != 0 || stderr != "" || stdout != "lgh-token\n" {
		t.Errorf("token = exit %d, stdout %q, stderr %q; want the minted token", code, stdout, stderr)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1 after the first Fetch", len(*got))
	}
	if calls := bwCalls(t, callLog); len(calls) != 1 || calls[0] != "get item permint/github.com" {
		t.Errorf("bw calls = %v, want exactly one lookup", calls)
	}
	// the second Fetch reuses the Service's in-memory token
	code, stdout, stderr = runCLI(t, "token")
	if code != 0 || stderr != "" || stdout != "lgh-token\n" {
		t.Errorf("second token = exit %d, stdout %q, stderr %q; want the same token", code, stdout, stderr)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d after two Fetches, want 1 — the Mint is reused", len(*got))
	}
}

// session-start on a pid that already has a Session kills the old
// Service before the new one takes the Grant — no orphan serves a dead
// Session: the pid file names the new child, the old one is gone, and
// a Fetch through the Grant answers.
// childEnv reads the child's environment from /proc, split on NUL —
// the same proc reads childGone uses.
func childEnv(t *testing.T, pid int) []string {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		t.Fatalf("cannot read the child's environ: %v", err)
	}
	var env []string
	for _, e := range strings.Split(string(data), "\x00") {
		if e != "" {
			env = append(env, e)
		}
	}
	return env
}

// The spawned Service's environment carries no BW_SESSION — the Service
// never holds the key — while the parent's pre-warm did use it.
func TestSessionStartScrubbsBWSession(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, _ := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242")
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	child, err := readPid(filepath.Join(sessionDir("4242"), servicePidFile))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(2*time.Second, func() bool { return !childGone(child) })
	if childGone(child) {
		t.Fatalf("service child %d is not alive", child)
	}
	for _, e := range childEnv(t, child) {
		if strings.HasPrefix(e, "BW_SESSION=") {
			t.Errorf("child env has %q — the Service must never hold the key", e)
		}
	}
	calls := bwCalls(t, callLog)
	if len(calls) != 1 || calls[0] != "get item permint/github.com" {
		t.Errorf("bw calls = %v, want the pre-warm's one get", calls)
	}
}

// Cold Cache + a key: session-start warms the Cache before the Service
// runs, prints the Grant, and the first Fetch Mints from the warm Cache
// — the call log holds only the pre-warm's get, never an unlock, and
// the Service never touches bw.
func TestSessionStartPreWarmsCache(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour).Truncate(time.Second).UTC()))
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
	// the Cache is warm before any Fetch
	for _, name := range []string{"github.com.secret", "github.com.params"} {
		if _, err := os.Stat(filepath.Join(rt, "permint", "secrets", name)); err != nil {
			t.Errorf("no %s after session-start: %v", name, err)
		}
	}
	grant := strings.TrimSuffix(stdout, "\n")
	t.Setenv("PERMINT_GRANT", grant)
	code, stdout, stderr = runCLI(t, "token")
	if code != 0 || stderr != "" || stdout != "lgh-token\n" {
		t.Errorf("token = exit %d, stdout %q, stderr %q; want the minted token", code, stdout, stderr)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1 — the Mint came from the warm Cache", len(*got))
	}
	calls := bwCalls(t, callLog)
	if want := []string{"get item permint/github.com"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("bw calls = %v, want exactly %v — the Service never unlocks", calls, want)
	}
}

// Cold Cache, no key, no TTY — the fake bw's unlock failure IS the
// no-TTY signal: one fix line, exit 0, nothing on stdout, no Service.
func TestSessionStartColdNoKeyTokenless(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	_, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", "")
	t.Setenv("BW_FAKE_UNLOCK_FAIL", "1")

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	assertOneLine(t, code, 0, stdout, stderr,
		"token: session-start — the Cache is cold and there is no Unlock key — run permint login")
	if _, err := os.Stat(filepath.Join(rt, "permint", "sessions", "4242", servicePidFile)); !os.IsNotExist(err) {
		t.Errorf("service pid file after a failed pre-warm: %v, want none", err)
	}
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want 0", len(*got))
	}
}

// A bw lookup failure at the pre-warm is the same tokenless launch:
// one fix line, exit 0, no Service.
func TestSessionStartPreWarmLookupFailTokenless(t *testing.T) {
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	_, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("BW_FAKE_LOOKUP_FAIL", "1")

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	assertOneLine(t, code, 0, stdout, stderr,
		"token: session-start — the Cache is cold and there is no Unlock key — run permint login")
	if _, err := os.Stat(filepath.Join(rt, "permint", "sessions", "4242", servicePidFile)); !os.IsNotExist(err) {
		t.Errorf("service pid file after a failed pre-warm: %v, want none", err)
	}
}

func TestSessionStartSamePidRestarts(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour).Truncate(time.Second).UTC()))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242") // the old child, in case the guard fails
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("first session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	old, err := readPid(filepath.Join(sessionDir("4242"), servicePidFile))
	if err != nil {
		t.Fatal(err)
	}
	waitFor(2*time.Second, func() bool { return !childGone(old) })
	if childGone(old) {
		t.Fatalf("old service %d is not alive", old)
	}

	code, stdout, stderr = runCLI(t, "session-start", "4242", repo)
	stopService(t, "4242") // the new child
	if code != 0 || stderr != "" || stdout == "" {
		t.Fatalf("second session-start: exit %d, stdout %q, stderr %q; want a clean grant", code, stdout, stderr)
	}
	grant := strings.TrimSuffix(stdout, "\n")
	fresh, err := readPid(filepath.Join(sessionDir("4242"), servicePidFile))
	if err != nil {
		t.Fatal(err)
	}
	if fresh == old {
		t.Fatalf("the pid file still names %d — the guard never spawned a new Service", old)
	}
	waitFor(2*time.Second, func() bool { return childGone(old) })
	if !childGone(old) {
		t.Errorf("old service %d survived the same-pid restart", old)
	}
	if childGone(fresh) {
		t.Errorf("new service %d is not alive", fresh)
	}
	// the new Service owns the Grant: a Fetch mints and answers. The
	// poll waits out the bind — the stale socket file of the first
	// Service can sit in the dir while the new one binds
	t.Setenv("PERMINT_GRANT", grant)
	var tokCode int
	var tokOut, tokErr string
	waitFor(2*time.Second, func() bool {
		tokCode, tokOut, tokErr = runCLI(t, "token")
		return tokCode == 0
	})
	if tokCode != 0 || tokErr != "" || tokOut != "lgh-token\n" {
		t.Errorf("token = exit %d, stdout %q, stderr %q; want the minted token", tokCode, tokOut, tokErr)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want the new Service's one Mint", len(*got))
	}
}

// The Cache is per-Host and shared across Services: two session-starts
// (two detached Services) and a Fetch through each run bw exactly once,
// while every Service mints and holds its own token.
func TestTokenFetchMintsOnceAcrossServices(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, _ := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	grants := map[string]string{}
	for _, pid := range []string{"4242", "4243"} {
		code, stdout, stderr := runCLI(t, "session-start", pid, repo)
		stopService(t, pid)
		if code != 0 || stderr != "" || stdout == "" {
			t.Fatalf("session-start %s: exit %d, stdout %q, stderr %q; want a clean grant", pid, code, stdout, stderr)
		}
		grants[pid] = strings.TrimSuffix(stdout, "\n")
	}
	if len(*got) != 0 {
		t.Fatalf("forge requests = %d at launch, want 0 — session-start never mints", len(*got))
	}
	for _, pid := range []string{"4242", "4243"} {
		t.Setenv("PERMINT_GRANT", grants[pid])
		code, stdout, stderr := runCLI(t, "token")
		if code != 0 || stderr != "" || stdout != "lgh-token\n" {
			t.Errorf("pid %s: token = exit %d, stdout %q, stderr %q; want the minted token", pid, code, stdout, stderr)
		}
	}
	if len(*got) != 2 {
		t.Errorf("forge requests = %d, want 2 — one Mint per Service", len(*got))
	}
	calls := bwCalls(t, callLog)
	if want := []string{"get item permint/github.com"}; len(calls) != len(want) || calls[0] != want[0] {
		t.Errorf("bw calls = %v, want exactly %v across both Services", calls, want)
	}
	// a second Fetch through the first Service reuses its Mint
	t.Setenv("PERMINT_GRANT", grants["4242"])
	if code, stdout, stderr := runCLI(t, "token"); code != 0 || stdout != "lgh-token\n" {
		t.Errorf("repeat token = exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if len(*got) != 2 {
		t.Errorf("forge requests = %d after the repeat, want 2 — the Mint is reused", len(*got))
	}
}

// A Mint or vault failure surfaces at Fetch time: the launch stayed
// clean — exit 0, the Grant on stdout, empty stderr — the Fetch is one
// loud stderr line, exit 1, no token anywhere on disk, and the Service
// logged the same failure once.
func TestTokenFetchFailedMint(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		setup  func(t *testing.T)
	}{
		{"server 500", http.StatusInternalServerError, `{"message":"nope"}`, nil},
		// the subtest name keeps the socket path under the unix 108-byte
		// bind limit
		{"server 422 — repo outside", http.StatusUnprocessableEntity,
			`{"message":"The repository was not found or is not accessible to the installation."}`, nil},
		{"corrupted expiry", http.StatusCreated, `{"token":"t","expires_at":"not-a-timestamp"}`, nil},
		{"missing expiry", http.StatusCreated, `{"token":"t"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := mintServer(t, tc.status, tc.body)
			setForgeBase(t, srv.URL)
			repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
			fakeBW(t, mintItem(t))
			t.Setenv("BW_SESSION", fakeSessionKey)
			if tc.setup != nil {
				tc.setup(t)
			}
			t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
			t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			stopService(t, "4242")
			// the launch never died on the coming failure
			if code != 0 {
				t.Fatalf("launch exit = %d, want 0", code)
			}
			if stderr != "" {
				t.Errorf("launch stderr = %q, want empty", stderr)
			}
			grant := strings.TrimSuffix(stdout, "\n")
			if grant == "" {
				t.Fatal("launch printed no Grant")
			}
			t.Setenv("PERMINT_GRANT", grant)
			code, stdout, stderr = runCLI(t, "token")
			if code != 1 {
				t.Errorf("token exit = %d, want 1", code)
			}
			if stdout != "" {
				t.Errorf("token stdout = %q, want empty", stdout)
			}
			if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "token: fetch — ") {
				t.Errorf("token stderr = %q, want one line with the fetch-failed prefix", stderr)
			}
			if matches, _ := filepath.Glob(filepath.Join(sessionDir("4242"), "*.token")); len(matches) != 0 {
				t.Errorf("token files %v after a failed mint, want none", matches)
			}
			logData, err := os.ReadFile(filepath.Join(sessionDir("4242"), serviceLogFile))
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(string(logData), "token: mint failed — "); n != 1 {
				t.Errorf("service log holds %d mint-failed lines, want one:\n%s", n, logData)
			}
		})
	}
}

// The Fetch's closed paths: no PERMINT_GRANT, or a Grant no Service
// serves — one stderr line, exit 1, nothing on stdout.
func TestTokenCommandClosed(t *testing.T) {
	t.Run("grant unset", func(t *testing.T) {
		t.Setenv("PERMINT_GRANT", "")
		code, stdout, stderr := runCLI(t, "token")
		assertOneLine(t, code, 1, stdout, stderr, "token: fetch — PERMINT_GRANT is unset, no Grant to connect to")
	})
	t.Run("grant serves nothing", func(t *testing.T) {
		t.Setenv("PERMINT_GRANT", filepath.Join(t.TempDir(), "absent.sock"))
		code, stdout, stderr := runCLI(t, "token")
		if code != 1 || stdout != "" {
			t.Errorf("token = exit %d, stdout %q; want exit 1, no stdout", code, stdout)
		}
		if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "token: fetch — ") {
			t.Errorf("stderr = %q, want one fetch-failed line", stderr)
		}
	})
}

// assertAIUsageGuide checks the v2 guide on stdout: the Fetch pattern,
// the free push, and the failure rule — never a token value, never a
// file to cat. The gh variant's want and ban come from the caller.
func assertAIUsageGuide(t *testing.T, stdout, want, ban string) {
	t.Helper()
	for _, s := range []string{
		want,
		"permint token",
		"git push",
		"the credential helper is already wired",
		"flag it to the operator",
		"do not retry in a loop",
		"Never echo the token value",
		"permint status",
	} {
		if !strings.Contains(stdout, s) {
			t.Errorf("guide missing %q\n%s", s, stdout)
		}
	}
	for _, banned := range []string{"$(cat", "lgh-token", "x-access-token", ban} {
		if strings.Contains(stdout, banned) {
			t.Errorf("guide must not contain %q\n%s", banned, stdout)
		}
	}
}

// The guide in a live Session: a Service that answers is the live
// Session, and ai-usage prints the Fetch pattern — how to Fetch, the
// free push, the failure rule — never a token value, never a file to
// cat. gh on PATH picks the gh form; without it, the raw API form —
// never both. The pid arg and the newest-session listing reach the
// same guide.
func TestAIUsageGuide(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("PERMINT_GRANT", "") // the host-side reach: the pid arg and the newest session
	if err := os.MkdirAll(sessionDir("4242"), 0o700); err != nil {
		t.Fatal(err)
	}
	serveTempAt(t, grantSocket("4242"), "/tmp/repo")

	for _, tc := range []struct {
		name string
		gh   bool
		want string
		ban  string
	}{
		{"gh on PATH", true, `GH_TOKEN="$(permint token)" gh issue create`, "curl "},
		{"no gh", false, `"Authorization: Bearer $(permint token)"`, "GH_TOKEN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withGh(t)
			if !tc.gh {
				saved := lookGh
				lookGh = func(string) (string, error) { return "", exec.ErrNotFound }
				t.Cleanup(func() { lookGh = saved })
			}

			for _, args := range [][]string{{"ai-usage", "4242"}, {"ai-usage"}} {
				code, stdout, stderr := runCLI(t, args...)
				if code != 0 {
					t.Errorf("%v: exit = %d (stderr %q)", args, code, stderr)
				}
				if stderr != "" {
					t.Errorf("%v: stderr = %q, want empty", args, stderr)
				}
				assertAIUsageGuide(t, stdout, tc.want, tc.ban)
			}
		})
	}
}

// resetVault gives login a fresh Vault: mintVault is shared across
// the test binary, and a keyless flag from another test would change
// login's pull.
func resetVault(t *testing.T) {
	t.Helper()
	old := mintVault
	mintVault = Vault{}
	t.Cleanup(func() { mintVault = old })
}

// login pre-warms the Cache for the Host of an enrolled repo — the
// checkboxes, in the spec's order.

func TestLoginWarmCacheTouchesNoBW(t *testing.T) {
	callLog, rt := fakeBW(t, itemJSON)
	writeCache(t, rt, "github.com")
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	code, stdout, stderr := runCLI(t, "login", repo)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("login = %d, stdout %q, stderr %q, want silent 0", code, stdout, stderr)
	}
	if calls := bwCalls(t, callLog); len(calls) != 0 {
		t.Fatalf("bw calls = %v, want none", calls)
	}
}

func TestLoginColdCachePullsAndExits(t *testing.T) {
	t.Run("BW_SESSION unset runs unlock", func(t *testing.T) {
		callLog, rt := fakeBW(t, itemJSON)
		resetVault(t)
		t.Setenv("BW_SESSION", "")
		repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
		code, stdout, stderr := runCLI(t, "login", repo)
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("login = %d, stdout %q, stderr %q, want silent 0", code, stdout, stderr)
		}
		calls := bwCalls(t, callLog)
		if want := []string{"unlock --raw", "get item permint/github.com"}; !reflect.DeepEqual(calls, want) {
			t.Fatalf("bw calls = %v, want %v", calls, want)
		}
		if _, err := os.Stat(cachePath(rt, "github.com.secret")); err != nil {
			t.Errorf("secret not cached: %v", err)
		}
		if _, err := os.Stat(cachePath(rt, "github.com.params")); err != nil {
			t.Errorf("params not cached: %v", err)
		}
	})
	t.Run("BW_SESSION set runs get only", func(t *testing.T) {
		callLog, _ := fakeBW(t, itemJSON)
		t.Setenv("BW_SESSION", "env-session-key")
		repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
		code, _, _ := runCLI(t, "login", repo)
		if code != 0 {
			t.Fatalf("login exit = %d", code)
		}
		calls := bwCalls(t, callLog)
		if want := []string{"get item permint/github.com"}; !reflect.DeepEqual(calls, want) {
			t.Fatalf("bw calls = %v, want %v", calls, want)
		}
	})
}

func TestLoginExpiredCacheRefills(t *testing.T) {
	callLog, rt := fakeBW(t, itemJSON)
	resetVault(t)
	t.Setenv("BW_SESSION", "")
	writeCache(t, rt, "github.com")
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	shiftNow(t, 13*time.Hour)
	code, stdout, stderr := runCLI(t, "login", repo)
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("login = %d, stdout %q, stderr %q, want silent 0", code, stdout, stderr)
	}
	calls := bwCalls(t, callLog)
	if want := []string{"unlock --raw", "get item permint/github.com"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("bw calls = %v, want %v", calls, want)
	}
	if _, err := os.Stat(cachePath(rt, "github.com.secret")); err != nil {
		t.Errorf("secret not refilled: %v", err)
	}
	if _, err := os.Stat(cachePath(rt, "github.com.params")); err != nil {
		t.Errorf("params not refilled: %v", err)
	}
}

func TestLoginClosedGate(t *testing.T) {
	marker := bwSentinel(t)
	cases := []struct{ name, source, origin, line string }{
		{"none", "token source: none", "https://github.com/o/r.git", "token: login — token source 'none' mints nothing"},
		{"no projectinfo", "", "https://github.com/o/r.git", "token: login — no token source line — no %INFO%"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := fixtureRepo(t, tc.source, tc.origin)
			code, stdout, stderr := runCLI(t, "login", repo)
			line := strings.ReplaceAll(tc.line, "%INFO%", filepath.Join(repo, ".scratch", "projectinfo.md"))
			assertOneLine(t, code, 0, stdout, stderr, line)
			assertNoBW(t, marker)
		})
	}
}

func TestLoginBadRepo(t *testing.T) {
	marker := bwSentinel(t)
	cases := []struct{ name, source, origin, line string }{
		{"no origin", "token source: permint", "", "token: login — no origin remote in %REPO%"},
		{"other host", "token source: permint", "https://gitlab.com/o/r.git", "token: login — no forge for Host gitlab.com"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := fixtureRepo(t, tc.source, tc.origin)
			code, stdout, stderr := runCLI(t, "login", repo)
			line := strings.ReplaceAll(tc.line, "%REPO%", repo)
			assertOneLine(t, code, 1, stdout, stderr, line)
			assertNoBW(t, marker)
		})
	}
}

// The sweep removes an aged Cache (both files) and leaves a warm one.
func TestExpireSweepRemovesAgedKeepsWarm(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	rt := os.Getenv("XDG_RUNTIME_DIR")
	writeCache(t, rt, "aged.example.com")
	writeCache(t, rt, "warm.example.com")
	if err := os.Chtimes(cachePath(rt, "aged.example.com.secret"), time.Now().Add(-13*time.Hour), time.Now().Add(-13*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// the fresh Cache stays warm; no clock shift needed past the Chtimes
	code, stdout, stderr := runCLI(t, "_expire")
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q, want quiet 0", code, stdout, stderr)
	}
	for _, name := range []string{"aged.example.com.secret", "aged.example.com.params"} {
		if _, err := os.Stat(cachePath(rt, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s = %v, want gone", name, err)
		}
	}
	for _, name := range []string{"warm.example.com.secret", "warm.example.com.params"} {
		if _, err := os.Stat(cachePath(rt, name)); err != nil {
			t.Errorf("%s = %v, want present", name, err)
		}
	}
}

// A Cache exactly at the window is still warm — strictly past it expires.
func TestExpireSweepBoundary(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	rt := os.Getenv("XDG_RUNTIME_DIR")
	writeCache(t, rt, "edge.example.com")
	at := time.Now()
	if err := os.Chtimes(cachePath(rt, "edge.example.com.secret"), at, at); err != nil {
		t.Fatal(err)
	}
	fakeNow(t, at.Add(12*time.Hour)) // the default window, exactly
	code, stdout, stderr := runCLI(t, "_expire")
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q, want quiet 0", code, stdout, stderr)
	}
	if _, err := os.Stat(cachePath(rt, "edge.example.com.secret")); err != nil {
		t.Errorf("cache at the window was swept: %v", err)
	}
}

// The sweep never touches Bitwarden and ignores the Gate: no repo, only
// the Cache dir; the sentinel bw must stay cold.
func TestExpireSweepNoBW(t *testing.T) {
	marker := bwSentinel(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	rt := os.Getenv("XDG_RUNTIME_DIR")
	writeCache(t, rt, "github.com")
	at := time.Now().Add(-13 * time.Hour)
	if err := os.Chtimes(cachePath(rt, "github.com.secret"), at, at); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI(t, "_expire"); code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q, want quiet 0", code, stderr)
	}
	assertNoBW(t, marker)
}

// Nothing expired — warm Caches only, or no secrets dir at all — is a
// quiet exit 0.
func TestExpireSweepQuietWhenNothingExpired(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "permint")
	t.Setenv("XDG_RUNTIME_DIR", filepath.Dir(rt)) // no secrets dir at all
	if code, stdout, stderr := runCLI(t, "_expire"); code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("no-dir: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	writeCache(t, rt, "warm.example.com")
	if code, stdout, stderr := runCLI(t, "_expire"); code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("warm: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}
