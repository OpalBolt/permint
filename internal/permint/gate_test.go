package permint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// fixtureRepo builds a repo with a token source line and an origin
// remote; an empty string leaves either out.
func fixtureRepo(t *testing.T, source, origin string) string {
	t.Helper()
	repo := t.TempDir()
	if source != "" {
		if err := os.MkdirAll(filepath.Join(repo, ".scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		info := filepath.Join(repo, ".scratch", "projectinfo.md")
		if err := os.WriteFile(info, []byte(source+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if origin != "" {
		for _, args := range [][]string{
			{"git", "-C", repo, "init", "-q"},
			{"git", "-C", repo, "remote", "add", "origin", origin},
		} {
			if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, out)
			}
		}
	}
	return repo
}

// bwSentinel puts a bw first on PATH that leaves a marker and exits 99: any
// Bitwarden call from a closed path fails the test.
func bwSentinel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	marker := filepath.Join(dir, "bw-ran")
	script := "#!/bin/sh\ntouch '" + marker + "'\nexit 99\n"
	if err := os.WriteFile(filepath.Join(dir, "bw"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return marker
}

// assertNoBW fails the test when the fake bw left its marker.
func assertNoBW(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); err == nil {
		t.Error("bw was invoked from a closed path")
	}
}

// assertBW fails the test when the fake bw did not leave its marker.
func assertBW(t *testing.T, marker string) {
	t.Helper()
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("bw was not invoked: %v", err)
	}
}

// runCLI drives run with args and returns its exit code, stdout, stderr.
func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// assertOneLine checks a closed path: empty stdout, exactly one stderr
// line, the wanted exit code.
func assertOneLine(t *testing.T, code, want int, stdout, stderr, line string) {
	t.Helper()
	if code != want {
		t.Errorf("exit = %d, want %d", code, want)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if stderr != line+"\n" {
		t.Errorf("stderr = %q, want %q", stderr, line+"\n")
	}
}

func TestGateClosed(t *testing.T) {
	marker := bwSentinel(t)
	cases := []struct {
		name, source, origin, want string
	}{
		{"no projectinfo", "", "https://github.com/o/r.git", "no token source line — no %INFO%"},
		{"none", "token source: none", "https://github.com/o/r.git", "token source 'none' mints nothing"},
		{"TODO placeholder", "token source: TODO(owner)", "https://github.com/o/r.git", "token source 'TODO(owner)' mints nothing"},
		{"other value", "token source: permint-x", "https://github.com/o/r.git", "token source 'permint-x' mints nothing"},
		{"empty value", "token source:", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"no token source line", "nothing here\nnor here", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"word not first on line", "see token source: permint", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"first line wins", "token source: none\ntoken source: permint", "https://github.com/o/r.git", "token source 'none' mints nothing"},
		{"no origin remote", "token source: permint", "", "no origin remote in %REPO%"},
		{"hostless url", "token source: permint", "file:///tmp/x", "no Host in origin url file:///tmp/x"},
		{"unknown host scp", "token source: permint", "git@gitlab.com:o/r.git", "no forge for Host gitlab.com"},
		{"unknown host url", "token source: permint", "https://gitlab.example.com/o/r.git", "no forge for Host gitlab.example.com"},
		{"host without a slug", "token source: permint", "https://github.com", "no owner/name in origin url https://github.com"},
		{"single path segment", "token source: permint", "https://github.com/o", "no owner/name in origin url https://github.com/o"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := fixtureRepo(t, tc.source, tc.origin)
			want := strings.NewReplacer(
				"%INFO%", filepath.Join(repo, ".scratch", "projectinfo.md"),
				"%REPO%", repo,
			).Replace(tc.want)
			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			assertOneLine(t, code, 0, stdout, stderr, "token: gate closed — "+want)
			assertNoBW(t, marker)
		})
	}
}

// A closed Gate also builds nothing: for a missing projectinfo, a
// missing origin remote, or an unknown Host, no permint layout may
// appear under XDG_RUNTIME_DIR at all — no secrets/, no sessions/.
func TestGateClosedBuildsNoLayout(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	cases := []struct {
		name, source, origin, want string
	}{
		{"no projectinfo", "", "https://github.com/o/r.git", "no token source line"},
		{"no origin remote", "token source: permint", "", "no origin remote"},
		{"unknown host", "token source: permint", "git@git.example.org:o/r.git", "no forge for Host git.example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			marker := bwSentinel(t)
			repo := fixtureRepo(t, tc.source, tc.origin)
			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			if code != 0 || stdout != "" || strings.Count(stderr, "\n") != 1 ||
				!strings.HasPrefix(stderr, "token: gate closed — ") {
				t.Errorf("session-start = exit %d, stdout %q, stderr %q; want a quiet closed gate", code, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr = %q, want it to name %q", stderr, tc.want)
			}
			assertNoBW(t, marker)
			if _, err := os.Stat(filepath.Join(xdg, "permint")); !os.IsNotExist(err) {
				t.Errorf("closed gate built the runtime layout: %v", err)
			}
		})
	}
}

// spill: pre-warm (session-start slice) — an open Gate now warms the
// Cache before the spawn, so the launch needs a bw that answers: the
// fake bw's one get is the pre-warm, and the launch stays quiet.
func TestGateOpen(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	// the sentinel keeps the spawned test child faithful to the tool
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1")
	for _, origin := range []string{"https://github.com/o/r.git", "git@github.com:o/r.git"} {
		t.Run(origin, func(t *testing.T) {
			repo := fixtureRepo(t, "token source: permint — a trailing comment is allowed", origin)
			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			stopService(t, "4242")
			if code != 0 || stderr != "" || stdout == "" {
				t.Errorf("session-start = exit %d, stdout %q, stderr %q; want a quiet launch", code, stdout, stderr)
			}
			if grant := strings.TrimSuffix(stdout, "\n"); grant != grantSocket("4242") || !filepath.IsAbs(grant) {
				t.Errorf("grant = %q, want the absolute socket path %q", grant, grantSocket("4242"))
			}
			if matches, _ := filepath.Glob(filepath.Join(sessionDir("4242"), "*.token")); len(matches) != 0 {
				t.Errorf("token files %v at launch, want none — an open Gate never mints", matches)
			}
		})
	}
}

func TestSessionStartRuntimeDir(t *testing.T) {
	marker := bwSentinel(t)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")

	t.Run("unset", func(t *testing.T) {
		saved, had := os.LookupEnv("XDG_RUNTIME_DIR")
		os.Unsetenv("XDG_RUNTIME_DIR")
		t.Cleanup(func() {
			if had {
				os.Setenv("XDG_RUNTIME_DIR", saved)
			}
		})
		code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
		assertOneLine(t, code, 0, stdout, stderr, "token: gate closed — XDG_RUNTIME_DIR is unset")
		assertNoBW(t, marker)
	})

	t.Run("empty reads as unset", func(t *testing.T) {
		t.Setenv("XDG_RUNTIME_DIR", "")
		code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
		assertOneLine(t, code, 0, stdout, stderr, "token: gate closed — XDG_RUNTIME_DIR is unset")
		assertNoBW(t, marker)
	})

	t.Run("unwritable", func(t *testing.T) {
		xdg := t.TempDir()
		if err := os.Chmod(xdg, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(xdg, 0o700) })
		t.Setenv("XDG_RUNTIME_DIR", xdg)
		code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
		assertOneLine(t, code, 0, stdout, stderr,
			"token: gate closed — cannot create "+filepath.Join(xdg, "permint"))
		assertNoBW(t, marker)
	})
}

// The slug parse: both remote forms, the .git suffix dropped, and the
// malformed shapes that close the Gate.
func TestHostAndSlugFromURL(t *testing.T) {
	cases := []struct{ url, host, slug string }{
		{"https://github.com/o/r", "github.com", "o/r"},
		{"https://github.com/o/r.git", "github.com", "o/r"},
		{"ssh://git@github.com/o/r.git", "github.com", "o/r"},
		{"git@github.com:o/r.git", "github.com", "o/r"},
		{"git@github.com:o/r", "github.com", "o/r"},
		{"https://user@github.com/o/r.git", "github.com", "o/r"},
		{"https://gitlab.com/o/r.git", "gitlab.com", "o/r"},
		{"https://github.com", "github.com", ""},
		{"https://github.com/", "github.com", ""},
		{"git@github.com:o", "github.com", ""},
		{"https://github.com/o/r/extra", "github.com", "o/r"},
	}
	for _, tc := range cases {
		if host, slug := hostAndSlugFromURL(tc.url); host != tc.host || slug != tc.slug {
			t.Errorf("hostAndSlugFromURL(%q) = %q, %q; want %q, %q", tc.url, host, slug, tc.host, tc.slug)
		}
	}
}

func TestSessionStartPidGuard(t *testing.T) {
	marker := bwSentinel(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	for _, pid := range []string{"../../..", "42abc", ""} {
		t.Run("pid "+strconv.Quote(pid), func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "nowhere") // the guard must win before any read
			code, stdout, stderr := runCLI(t, "session-start", pid, repo)
			assertOneLine(t, code, 0, stdout, stderr, "token: session-start — pid "+pid+" is not a pid")
		})
	}
	assertNoBW(t, marker)
}
