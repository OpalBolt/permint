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

// withGh pins the gh seam so a guide's variant is deterministic
// regardless of the host's PATH.
func withGh(t *testing.T) {
	t.Helper()
	saved := lookGh
	lookGh = func(string) (string, error) { return "/usr/bin/gh", nil }
	t.Cleanup(func() { lookGh = saved })
}

// the sandbox contract: a Service that answers over PERMINT_GRANT is
// the live Session, and the guide answers without listing, for no pid
// and for the named pid; other pids keep their own path. The no-pid
// case keeps its Grant outside the XDG dir — which holds no sessions
// at all — so only the env var can answer.
func TestAIUsageGrantEnv(t *testing.T) {
	withGh(t)
	want := `GH_TOKEN="$(permint token)" gh issue create`

	// only-the-Grant proof: the socket outside any XDG tree, the XDG
	// dir empty
	sock, _ := serveTempAt(t, filepath.Join(t.TempDir(), grantSockFile), "/tmp/repo")
	t.Setenv("PERMINT_GRANT", sock)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // empty: no sessions dir at all
	code, stdout, stderr := runCLI(t, "ai-usage")
	if code != 0 || stderr != "" {
		t.Errorf("ai-usage: exit = %d, stderr = %q; want the guide", code, stderr)
	}
	assertAIUsageGuide(t, stdout, want, "curl ")

	// the pid-match branch: the Grant at sessions/<pid> under the XDG dir
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	if err := os.MkdirAll(sessionDir("4242"), 0o700); err != nil {
		t.Fatal(err)
	}
	pidSock, _ := serveTempAt(t, grantSocket("4242"), "/tmp/repo")
	t.Setenv("PERMINT_GRANT", pidSock)
	code, stdout, stderr = runCLI(t, "ai-usage", "4242")
	if code != 0 || stderr != "" {
		t.Errorf("ai-usage 4242: exit = %d, stderr = %q; want the guide", code, stderr)
	}
	assertAIUsageGuide(t, stdout, want, "curl ")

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

	// a session dir that stats OK but cannot be read: the pid path
	// dials the socket inside it, and the denial surfaces loud — v1's
	// cannot-list contract, over the v2 dial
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
	if !strings.HasPrefix(stderr, "token: ai-usage — cannot connect to ") ||
		!strings.Contains(stderr, "permission denied") {
		t.Errorf("ai-usage 4242: stderr = %q, want a loud permission-denied dial line", stderr)
	}
}
