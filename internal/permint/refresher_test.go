package permint

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestMain doubles as the Refresher-child entry: os.Executable() inside
// a test is this test binary, so a child spawned by session-start would
// re-run the whole suite. The sentinel env — set by tests that spawn,
// inherited by the child — makes the binary run the tool faithfully
// instead; production never sets it. SCM_TOKEN_TEST_FORGE points the
// child's Forge at the test's httptest server, the way setForgeBase
// does for the parent process. After the child branch, a launcher
// following the sandbox contract may have exported PERMINT_GRANT into
// this process; the discovery tests pin the env-unset world, so clear
// it once before the suite runs.
func TestMain(m *testing.M) {
	if os.Getenv("SCM_TOKEN_TEST_CHILD") != "" {
		if url := os.Getenv("SCM_TOKEN_TEST_FORGE"); url != "" {
			mintForge.baseURL = url
		}
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Unsetenv("PERMINT_GRANT")
	os.Exit(m.Run())
}

// stubSleep records every duration the loop asks to sleep and returns at
// once; onSleep, when set, runs at each sleep — the retry test uses it
// to end the session mid-loop. A stubbed sleep never waits, so a seam
// test must always arrange a dir-gone exit.
func stubSleep(t *testing.T, onSleep func(time.Duration)) *[]time.Duration {
	t.Helper()
	saved := sleep
	t.Cleanup(func() { sleep = saved })
	var got []time.Duration
	sleep = func(d time.Duration) {
		got = append(got, d)
		if onSleep != nil {
			onSleep(d)
		}
	}
	return &got
}

// seqServer is a mint forge that answers call n with fn(n)'s status and
// body, so tests can vary the token, the expiry, or failure per mint.
func seqServer(t *testing.T, fn func(n int) (int, string)) *httptest.Server {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		status, body := fn(n)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// mintSeqBody is call n's mint response: a distinct token and an expiry
// ttl seconds out.
func mintSeqBody(n int, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Truncate(time.Second).UTC()
	return fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`, n, exp.Format(time.RFC3339))
}

// childEnv arms the child sentinel and points it at the test forge —
// call before any session-start whose Refresher the test inspects.
func childEnv(t *testing.T, srvURL string) {
	t.Helper()
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srvURL)
}

// childSession lays down one live v1-style Session — a minted token
// file and a detached Refresher child — and returns the Grant (the
// token file path) and the bw call log.
// spill: session-start now spawns the Service, not the Refresher
// (slice 01); these tests drive _refresher directly until 04 deletes it.
func childSession(t *testing.T, srvURL, pid, repo string) (grant, callLog string) {
	t.Helper()
	childEnv(t, srvURL)
	callLog, _ = fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	setForgeBase(t, srvURL)
	if err := os.MkdirAll(sessionDir(pid), 0o700); err != nil {
		t.Fatal(err)
	}
	host, slug, err := hostAndSlugFromRepo(repo)
	if err != nil {
		t.Fatal(err)
	}
	token, expiry, err := mintForge.Mint(context.Background(), host, slug)
	if err != nil {
		t.Fatal(err)
	}
	grant, err = writeSessionFiles(pid, host, token, expiry)
	if err != nil {
		t.Fatal(err)
	}
	if err := refresherStart(pid, repo, expiry); err != nil {
		t.Fatal(err)
	}
	return grant, callLog
}

// stopRefresher kills the child a session-start spawned, so no test
// leaves a Refresher running after the suite.
func stopRefresher(t *testing.T, pid string) {
	t.Helper()
	if child, err := readPid(filepath.Join(sessionDir(pid), "refresher.pid")); err == nil {
		t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	}
}

// childPid reads the pid the spawn recorded.
func childPid(t *testing.T, dir string) int {
	t.Helper()
	pid, err := readPid(filepath.Join(dir, "refresher.pid"))
	if err != nil {
		t.Fatalf("refresher.pid: %v", err)
	}
	return pid
}

// childGone reports the child as gone: no /proc entry, or a zombie —
// the test process never Waits its children, so a dead child lingers
// as Z until the suite exits.
func childGone(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	if i := bytes.LastIndexByte(data, ')'); i >= 0 && i+2 < len(data) {
		return data[i+2] == 'Z'
	}
	return false
}

// fdTarget is where a process's file descriptor points, empty on error.
func fdTarget(pid int, fd string) string {
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd))
	if err != nil {
		return ""
	}
	return target
}

// waitFor polls until check holds or the deadline passes.
func waitFor(deadline time.Duration, check func() bool) {
	dead := time.Now().Add(deadline)
	for time.Now().Before(dead) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The wake is one absolute deadline — Expiry−600s in a single sleep,
// floored at 1s inside the margin — never a loop of one-second sleeps.
func TestRefresherDeadline(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // no session dir: one sleep, then the gone-dir exit
	cases := []struct {
		name string
		in   time.Duration
		want time.Duration
	}{
		{"far expiry sleeps the exact absolute deadline once", 7000 * time.Second, 6400 * time.Second},
		{"expiry inside the margin floors at one second", 2 * time.Second, refresherFloor},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sleeps := stubSleep(t, nil)
			expiry := strconv.FormatInt(time.Now().Add(tc.in).Unix(), 10)
			var stderr bytes.Buffer
			if code := refresher("4242", "/tmp/repo", expiry, &stderr); code != 0 {
				t.Errorf("exit = %d, want 0 (stderr %q)", code, stderr.String())
			}
			if len(*sleeps) != 1 {
				t.Fatalf("sleep calls = %d (%v), want one absolute deadline", len(*sleeps), *sleeps)
			}
			diff := (*sleeps)[0] - tc.want
			if diff < 0 {
				diff = -diff
			}
			if diff > 2*time.Second {
				t.Errorf("slept %v, want ~%v", (*sleeps)[0], tc.want)
			}
		})
	}
}

// A failed re-mint keeps the old token, logs exactly one line per
// attempt, retries after 60s — and the retry after the failure wins:
// the new token lands, and a session dir removed during a later sleep
// ends the loop with exit 0.
func TestRefresherLoopRetries(t *testing.T) {
	_, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 {
			return http.StatusInternalServerError, `{"message":"nope"}`
		}
		// a long expiry keeps the post-retry deadline sleep longer than
		// the retry sleep, so the stub can tell the two apart
		return http.StatusCreated, mintSeqBody(n, 1206*time.Second)
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	dir := filepath.Join(rt, "permint", "sessions", "4242")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(dir, "github.com.token")
	if err := os.WriteFile(tokenPath, []byte("old-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sleeps := stubSleep(t, func(d time.Duration) {
		if d == refresherRetry {
			// attempt 1 failed: the old token must be untouched
			data, err := os.ReadFile(tokenPath)
			if err != nil || string(data) != "old-token\n" {
				t.Errorf("token file = %q (%v), want the old token untouched after the failed attempt", data, err)
			}
			return
		}
		if d > refresherRetry { // the successful re-mint's deadline sleep: end the session here
			data, err := os.ReadFile(tokenPath)
			if err != nil || string(data) != "lgh-token-2\n" {
				t.Errorf("token file = %q (%v), want the retry's token", data, err)
			}
			os.RemoveAll(dir)
		}
	})
	expiry := strconv.FormatInt(time.Now().Add(2*time.Second).Unix(), 10)
	var stderr bytes.Buffer
	if code := refresher("4242", repo, expiry, &stderr); code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if len(*sleeps) != 3 || (*sleeps)[0] != refresherFloor || (*sleeps)[1] != refresherRetry {
		t.Fatalf("sleeps = %v, want [floor retry deadline]", *sleeps)
	}
	if past := (*sleeps)[2] - 600*time.Second; past < 0 || past > 12*time.Second {
		t.Errorf("deadline sleep = %v, want ~606s from the re-minted expiry", (*sleeps)[2])
	}
	if n := strings.Count(stderr.String(), "\n"); n != 1 ||
		!strings.HasPrefix(stderr.String(), "token: re-mint failed — ") {
		t.Errorf("stderr = %q, want exactly one re-mint-failed line", stderr.String())
	}
}

// (moved from main_test.go — spill: _refresher is the real wake loop
// since this slice; the sleep seam keeps the shape test instant.)
func TestRefresherShape(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	stubSleep(t, nil)
	code, stdout, stderr := runCLI(t, "_refresher", "4242", "/tmp/repo", "9999999999")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("code %d, stdout %q, stderr %q; want all quiet", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "_refresher", "4242x", "/tmp/repo", "9999999999")
	assertOneLine(t, code, 0, stdout, stderr, "token: _refresher — pid 4242x is not a pid")
}

// The spawn contract: the pid file is written, the child is alive with
// stdin on /dev/null and stdout+stderr on the log — and a failed
// re-mint leaves the old token and exactly one log line per attempt.
func TestRefresherChildSpawnAndFailedRemint(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 {
			return http.StatusCreated, mintSeqBody(n, 2*time.Second) // inside the margin: the child wakes at once
		}
		return http.StatusInternalServerError, `{"message":"nope"}`
	})
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	grant, callLog := childSession(t, srv.URL, "4242", repo)
	dir := filepath.Dir(grant)
	child := childPid(t, dir)
	logPath := filepath.Join(dir, "refresher.log")
	waitFor(2*time.Second, func() bool { return !childGone(child) })
	if childGone(child) {
		t.Fatalf("refresher child %d is not alive", child)
	}
	if got := fdTarget(child, "0"); got != "/dev/null" {
		t.Errorf("child stdin = %q, want /dev/null", got)
	}
	for _, fd := range []string{"1", "2"} {
		if got := fdTarget(child, fd); got != logPath {
			t.Errorf("child fd/%s = %q, want %q", fd, got, logPath)
		}
	}
	waitFor(6*time.Second, func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(data), "token: re-mint failed — ")
	})
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("refresher.log: %v", err)
	}
	if n := strings.Count(string(data), "token: re-mint failed — "); n != 1 {
		t.Errorf("log holds %d re-mint-failed lines, want exactly one:\n%s", n, data)
	}
	tokenData, err := os.ReadFile(grant)
	if err != nil || string(tokenData) != "lgh-token-1\n" {
		t.Errorf("token file = %q (%v), want the old token untouched", tokenData, err)
	}
	if fi, err := os.Stat(grant); err != nil {
		t.Errorf("token file mode: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, want 600", fi.Mode().Perm())
	}
	// every re-mint reads the warm Cache: bw ran once, at the first mint
	calls := bwCalls(t, callLog)
	if len(calls) != 1 || calls[0] != "get item permint/github.com" {
		t.Errorf("bw calls across the re-mints = %v, want exactly one warm-cache lookup", calls)
	}
}

// An expiry inside the margin re-mints on the next wake — the token
// file content changes, the Expiry file updates, the mode stays 0600 —
// and removing the Session directory ends the Refresher.
func TestRefresherChildLifecycle(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 {
			return http.StatusCreated, mintSeqBody(n, 2*time.Second) // inside the margin
		}
		return http.StatusCreated, mintSeqBody(n, 606*time.Second) // the next wake a few seconds out
	})
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	start := time.Now()
	grant, _ := childSession(t, srv.URL, "4242", repo)
	dir := filepath.Dir(grant)
	waitFor(6*time.Second, func() bool {
		data, err := os.ReadFile(grant)
		return err == nil && string(data) == "lgh-token-2\n"
	})
	data, err := os.ReadFile(grant)
	if err != nil || string(data) != "lgh-token-2\n" {
		t.Fatalf("token file = %q (%v), want the re-minted token", data, err)
	}
	if fi, err := os.Stat(grant); err != nil {
		t.Errorf("token file mode: %v", err)
	} else if fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode = %v, want 600", fi.Mode().Perm())
	}
	expiryData, err := os.ReadFile(filepath.Join(dir, "expiry"))
	if err != nil {
		t.Fatal(err)
	}
	sec, err := strconv.ParseInt(strings.TrimSpace(string(expiryData)), 10, 64)
	if err != nil {
		t.Fatalf("expiry file = %q, want epoch seconds", expiryData)
	}
	if left := time.Unix(sec, 0).Sub(start); left < 600*time.Second || left > 612*time.Second {
		t.Errorf("expiry = %v after start, want the re-minted ~606s, not the minted-in-margin 2s", left)
	}
	child := childPid(t, dir)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	waitFor(10*time.Second, func() bool { return childGone(child) })
	if !childGone(child) {
		t.Errorf("refresher child %d outlived its session directory", child)
	}
}

// Each wake re-derives the Host from the repo, so a remote that changed
// mid-session is honoured: the first wake minted for github.com, the
// next one acts on gitlab.com — the forge map has no gitlab forge, so
// the re-derived Host shows up verbatim in the re-mint failure line
// and the old Host's token is never re-minted.
func TestRefresherChildRemoteChanged(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 {
			return http.StatusCreated, mintSeqBody(n, 2*time.Second) // inside the margin
		}
		return http.StatusCreated, mintSeqBody(n, 900*time.Second) // the child sleeps long after its re-mint
	})
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	grant, _ := childSession(t, srv.URL, "4242", repo)
	logPath := filepath.Join(filepath.Dir(grant), "refresher.log")
	if out, err := exec.Command("git", "-C", repo, "remote", "set-url", "origin",
		"https://gitlab.com/o/r.git").CombinedOutput(); err != nil {
		t.Fatalf("remote set-url: %v\n%s", err, out)
	}
	waitFor(6*time.Second, func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(data),
			"token: re-mint failed — no forge for Host gitlab.com")
	})
	data, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(data),
		"token: re-mint failed — no forge for Host gitlab.com") {
		t.Fatalf("log = %q (%v), want the wake to re-derive and reject the new Host", data, err)
	}
	tokenData, err := os.ReadFile(grant)
	if err != nil || string(tokenData) != "lgh-token-1\n" {
		t.Errorf("token file = %q (%v), want the github.com token untouched", tokenData, err)
	}
}

// A second session-start on a live pid kills the old Refresher first:
// the pid file holds the new child, and none is orphaned.
func TestRefresherChildRestart(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		return http.StatusCreated, mintSeqBody(n, 602*time.Second) // everyone wakes every ~2s until killed
	})
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	_, _ = fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	setForgeBase(t, srv.URL)
	childEnv(t, srv.URL)
	// spill: session-start no longer spawns the Refresher (slice 01) —
	// mint and start one directly, always in the SAME runtime dir.
	start := func() string {
		host, slug, err := hostAndSlugFromRepo(repo)
		if err != nil {
			t.Fatal(err)
		}
		token, expiry, err := mintForge.Mint(context.Background(), host, slug)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(sessionDir("4242"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := writeSessionFiles("4242", host, token, expiry); err != nil {
			t.Fatal(err)
		}
		if err := refresherStart("4242", repo, expiry); err != nil {
			t.Fatal(err)
		}
		stopRefresher(t, "4242")
		return filepath.Join(sessionDir("4242"), "github.com.token")
	}
	grant := start()
	dir := filepath.Dir(grant)
	old := childPid(t, dir)
	waitFor(2*time.Second, func() bool { return !childGone(old) })
	if childGone(old) {
		t.Fatalf("first refresher child %d never came alive", old)
	}
	start()
	fresh := childPid(t, dir)
	waitFor(5*time.Second, func() bool { return childGone(old) })
	if !childGone(old) {
		t.Errorf("old refresher child %d survived the second session-start", old)
	}
	if fresh == old {
		t.Fatalf("pid file still holds the old child %d", old)
	}
	waitFor(2*time.Second, func() bool { return !childGone(fresh) })
	if childGone(fresh) {
		t.Errorf("new refresher child %d is not alive", fresh)
	}
}
