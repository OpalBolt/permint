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

// grantFixture lays out one Session dir with a Grant, expiry, and
// refresher.pid under the temp XDG dir (sessions/4242), and returns
// the paths.
func grantFixture(t *testing.T) (xdg, dir, grant string) {
	t.Helper()
	return grantFixtureAt(t, t.TempDir())
}

// grantFixtureAt lays out the same files under root, wherever root
// lives: a standalone root outside the XDG dir lets a test prove the
// env var answers without any listing.
func grantFixtureAt(t *testing.T, root string) (xdg, dir, grant string) {
	t.Helper()
	xdg = root
	dir = filepath.Join(xdg, "permint", "sessions", "4242")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	grant = filepath.Join(dir, "github.com.token")
	if err := os.WriteFile(grant, []byte("t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	expiry := strconv.FormatInt(time.Now().Add(90*time.Minute).Unix(), 10) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "expiry"), []byte(expiry), 0o600); err != nil {
		t.Fatal(err)
	}
	pid := strconv.Itoa(os.Getpid()) + "\n"
	if err := os.WriteFile(filepath.Join(dir, "refresher.pid"), []byte(pid), 0o600); err != nil {
		t.Fatal(err)
	}
	return xdg, dir, grant
}

// the sandbox contract: PERMINT_GRANT answers ai-usage without listing,
// for the named pid and for none; other pids keep their own path. The
// no-pid case keeps its Grant outside the XDG dir — which holds no
// sessions at all — so only the env var can answer.
func TestAIUsageGrantEnv(t *testing.T) {
	_, _, grant := grantFixtureAt(t, t.TempDir())
	t.Setenv("PERMINT_GRANT", grant)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // empty: no sessions dir at all

	code, stdout, stderr := runCLI(t, "ai-usage")
	if code != 0 {
		t.Errorf("ai-usage: exit = %d, want 0", code)
	}
	if stderr != "" {
		t.Errorf("ai-usage: stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, grant) {
		t.Errorf("ai-usage: stdout missing the grant path %s", grant)
	}

	// the pid-match branch requires the Grant at sessions/<pid> under
	// the XDG dir, so this shape keeps the full fixture there
	xdg, _, pidGrant := grantFixture(t)
	t.Setenv("PERMINT_GRANT", pidGrant)
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	code, stdout, stderr = runCLI(t, "ai-usage", "4242")
	if code != 0 {
		t.Errorf("ai-usage 4242: exit = %d, want 0", code)
	}
	if stderr != "" {
		t.Errorf("ai-usage 4242: stderr = %q, want empty", stderr)
	}
	if !strings.Contains(stdout, pidGrant) {
		t.Errorf("ai-usage 4242: stdout missing the grant path %s", pidGrant)
	}

	// a pid naming a different Session still answers for itself
	code, stdout, stderr = runCLI(t, "ai-usage", "999999")
	assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — no session for pid 999999")
}

// a set but missing Grant must fail loud, never fall through to a
// misleading "no session".
func TestGrantEnvMissing(t *testing.T) {
	t.Setenv("PERMINT_GRANT", filepath.Join(t.TempDir(), "no-such.token"))

	code, stdout, stderr := runCLI(t, "ai-usage")
	assertOneLine(t, code, 1, stdout, stderr, "token: ai-usage — PERMINT_GRANT is set but its Grant is missing")

	code, stdout, stderr = runCLI(t, "status")
	assertOneLine(t, code, 1, stdout, stderr, "token: status — PERMINT_GRANT is set but its Grant is missing")
}

// the sandbox contract completes status from the socket Grant alone:
// the Grant sits outside the XDG dir — which holds no sessions at all —
// so only the env var can answer, and the Service reports Host, pid,
// liveness, Mints, and the countdown itself.
func TestStatusGrantEnv(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// the Grant outside any XDG tree: only PERMINT_GRANT can find it
	root := t.TempDir()
	sock, _ := serveTempAt(t, filepath.Join(root, grantSockFile), repo)
	if _, err := fetchToken(sock); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	t.Setenv("PERMINT_GRANT", sock)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // empty: no sessions dir at all
	assertStatusGrantEnv(t, []string{"status"})

	// the pid-match branch: the Grant at sessions/<pid> under the XDG dir
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if err := os.MkdirAll(sessionDir("4242"), 0o700); err != nil {
		t.Fatal(err)
	}
	pidSock, _ := serveTempAt(t, grantSocket("4242"), repo)
	if _, err := fetchToken(pidSock); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	t.Setenv("PERMINT_GRANT", pidSock)
	assertStatusGrantEnv(t, []string{"status", "4242"})
}

// assertStatusGrantEnv checks one status call over the granted socket:
// exit 0, clean stderr, and the five v2 lines with the countdown to the
// idle-kill — the default 15m, floored to whole minutes — since 04.
// The token value must never appear: the reply cannot carry one.
// spill: 04 swapped the countdown source to the idle-kill clock
func assertStatusGrantEnv(t *testing.T, args []string) {
	t.Helper()
	code, stdout, stderr := runCLI(t, args...)
	if code != 0 || stderr != "" {
		t.Errorf("%v: exit = %d, stderr = %q; want a clean report", args, code, stderr)
	}
	want := fmt.Sprintf("Host: github.com\nService PID: %d\nToken: live\nMints: 1\nTime left: ", os.Getpid())
	if !strings.HasPrefix(stdout, want) {
		t.Errorf("%v: stdout = %q, want prefix %q", args, stdout, want)
	}
	_, minutes, _ := strings.Cut(strings.TrimSuffix(stdout, "\n"), "Time left: ")
	if got, err := strconv.Atoi(strings.TrimSuffix(minutes, "m")); err != nil || got < 14 || got > 15 {
		t.Errorf("%v: Time left = %q, want about the 15m idle window in minutes", args, minutes)
	}
	if strings.Contains(stdout, "lgh-token") {
		t.Errorf("%v: stdout = %q, must never contain the token value", args, stdout)
	}
}

// a denied listing must fail loud as a permission error, not lie as
// "no session" (Glob would swallow it; ReadDir surfaces it).
func TestDiscoveryDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	xdg := t.TempDir()
	sessions := filepath.Join(xdg, "permint", "sessions")
	if err := os.MkdirAll(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sessions, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sessions, 0o700) }) // let TempDir clean up
	t.Setenv("XDG_RUNTIME_DIR", xdg)

	for _, name := range []string{"status", "ai-usage"} {
		code, _, stderr := runCLI(t, name)
		if code != 1 {
			t.Errorf("%s: exit = %d, want 1", name, code)
		}
		if prefix := "token: " + name + " — cannot list "; !strings.HasPrefix(stderr, prefix) {
			t.Errorf("%s: stderr = %q, want prefix %q", name, stderr, prefix)
		}
	}

	// a session dir that stats OK but cannot be read: ai-usage names the
	// pid path's own denial
	_ = os.Chmod(sessions, 0o700) // read the parent again to reach the child
	if err := os.MkdirAll(filepath.Join(sessions, "4242"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(sessions, "4242"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(sessions, "4242"), 0o700) })

	code, _, stderr := runCLI(t, "ai-usage", "4242")
	if code != 1 {
		t.Errorf("ai-usage 4242: exit = %d, want 1", code)
	}
	if !strings.HasPrefix(stderr, "token: ai-usage — cannot list ") {
		t.Errorf("ai-usage 4242: stderr = %q, want a cannot-list prefix", stderr)
	}
}
