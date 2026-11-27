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
		{"_refresher", "1", "2"},
		{"_refresher", "1", "2", "3", "4"},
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

func TestRefresherHiddenFromUsage(t *testing.T) {
	if usage := newRoot().UsageString(); strings.Contains(usage, "_refresher") {
		t.Errorf("usage text leaks _refresher:\n%s", usage)
	}
}

// spill: _refresher is the real wake loop since slice 04 — its shape
// test moved to refresher_test.go, where the sleep seam keeps it instant.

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

// Happy path: gate open, fake bw, httptest forge — the Grant is one
// absolute path on stdout, stderr empty, exit 0, and the token file is
// one line at 0600 with the Expiry file beside it.
func TestSessionStartMintsGrant(t *testing.T) {
	exp := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
	srv, got := mintServer(t, http.StatusCreated, mintBody(exp))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// spill: session-start now spawns a Refresher — the sentinel keeps the
	// spawned test child faithful to the tool, stopRefresher kills it after.
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)
	rt := os.Getenv("XDG_RUNTIME_DIR")

	code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
	stopRefresher(t, "4242")
	if code != 0 {
		t.Errorf("exit = %d, want 0 (stderr %q)", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	want := filepath.Join(rt, "permint", "sessions", "4242", "github.com.token") + "\n"
	if stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	grant := strings.TrimSuffix(stdout, "\n")
	if !filepath.IsAbs(grant) {
		t.Errorf("grant = %q, want an absolute path", grant)
	}
	data, err := os.ReadFile(grant)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "lgh-token\n"; got != want {
		t.Errorf("token file = %q, want %q", got, want)
	}
	if fi, err := os.Stat(grant); err != nil {
		t.Fatal(err)
	} else if mode := fi.Mode().Perm(); mode != 0o600 {
		t.Errorf("token file mode = %o, want 600", mode)
	}
	// the runtime layout: the dir tree at 0700, secrets/ and sessions/<pid>/ in place
	rtDir := filepath.Join(rt, "permint")
	if fi, err := os.Stat(rtDir); err != nil {
		t.Fatal(err)
	} else if mode := fi.Mode().Perm(); mode != 0o700 {
		t.Errorf("runtime dir mode = %o, want 700", mode)
	}
	for _, name := range []string{"secrets", filepath.Join("sessions", "4242")} {
		if _, err := os.Stat(filepath.Join(rtDir, name)); err != nil {
			t.Errorf("session-start made no %s/: %v", name, err)
		}
	}
	expiryData, err := os.ReadFile(filepath.Join(rt, "permint", "sessions", "4242", "expiry"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(expiryData), strconv.FormatInt(exp.Unix(), 10)+"\n"; got != want {
		t.Errorf("expiry file = %q, want %q", got, want)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1", len(*got))
	}
}

// The Cache is shared across mints: two session-starts on the same Host
// fill it once, so bw runs exactly once across both.
func TestSessionStartFillsCacheOnce(t *testing.T) {
	srv, _ := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// spill: session-start now spawns a Refresher — the sentinel keeps the
	// spawned test children faithful to the tool, stopRefresher kills them.
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	t.Setenv("SCM_TOKEN_TEST_FORGE", srv.URL)

	for _, pid := range []string{"4242", "4243"} {
		if code, _, stderr := runCLI(t, "session-start", pid, repo); code != 0 {
			t.Fatalf("session-start %s: exit %d (stderr %q)", pid, code, stderr)
		}
		stopRefresher(t, pid)
	}
	calls := bwCalls(t, callLog)
	if want := []string{"get item permint/github.com"}; len(calls) != len(want) || calls[0] != want[0] {
		t.Errorf("bw calls = %v, want exactly %v across both mints", calls, want)
	}
	for _, pid := range []string{"4242", "4243"} {
		if _, err := os.Stat(filepath.Join(rt, "permint", "sessions", pid, "github.com.token")); err != nil {
			t.Errorf("pid %s: no token file: %v", pid, err)
		}
	}
}

// A failed mint: one stderr line, no session file written, nothing on
// stdout, exit 1.
func TestSessionStartFailedMint(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		setup  func(t *testing.T)
	}{
		{"server 500", http.StatusInternalServerError, `{"message":"nope"}`, nil},
		{"server 422 — repo outside the installation", http.StatusUnprocessableEntity,
			`{"message":"The repository was not found or is not accessible to the installation."}`, nil},
		{"corrupted expiry", http.StatusCreated, `{"token":"t","expires_at":"not-a-timestamp"}`, nil},
		{"missing expiry", http.StatusCreated, `{"token":"t"}`, nil},
		{"bw lookup fails", http.StatusCreated, `{"token":"t"}`, func(t *testing.T) { t.Setenv("BW_FAKE_LOOKUP_FAIL", "1") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := mintServer(t, tc.status, tc.body)
			setForgeBase(t, srv.URL)
			repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
			_, rt := fakeBW(t, mintItem(t))
			t.Setenv("BW_SESSION", fakeSessionKey)
			if tc.setup != nil {
				tc.setup(t)
			}
			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			if code != 1 {
				t.Errorf("exit = %d, want 1", code)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
			if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "token: mint failed — ") {
				t.Errorf("stderr = %q, want one line with the mint-failed prefix", stderr)
			}
			if _, err := os.Stat(filepath.Join(rt, "permint", "sessions", "4242", "github.com.token")); !os.IsNotExist(err) {
				t.Errorf("token file written after a failed mint: %v", err)
			}
			if tc.name == "bw lookup fails" && len(*got) != 0 {
				t.Errorf("forge requests = %d, want 0 — the Vault failed first", len(*got))
			}
		})
	}
}
