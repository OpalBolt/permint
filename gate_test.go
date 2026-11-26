package main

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
		{"other value", "token source: scm-token-x", "https://github.com/o/r.git", "token source 'scm-token-x' mints nothing"},
		{"empty value", "token source:", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"no token source line", "nothing here\nnor here", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"word not first on line", "see token source: scm-token", "https://github.com/o/r.git", "token source 'missing' mints nothing"},
		{"first line wins", "token source: none\ntoken source: scm-token", "https://github.com/o/r.git", "token source 'none' mints nothing"},
		{"no origin remote", "token source: scm-token", "", "no origin remote in %REPO%"},
		{"hostless url", "token source: scm-token", "file:///tmp/x", "no Host in origin url file:///tmp/x"},
		{"unknown host scp", "token source: scm-token", "git@gitlab.com:o/r.git", "no forge for Host gitlab.com"},
		{"unknown host url", "token source: scm-token", "https://gitlab.example.com/o/r.git", "no forge for Host gitlab.example.com"},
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

func TestGateOpen(t *testing.T) {
	marker := bwSentinel(t)
	xdg := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", xdg)
	for _, origin := range []string{"https://github.com/o/r.git", "git@github.com:o/r.git"} {
		t.Run(origin, func(t *testing.T) {
			repo := fixtureRepo(t, "token source: scm-token — a trailing comment is allowed", origin)
			code, stdout, stderr := runCLI(t, "session-start", "4242", repo)
			if code != 0 {
				t.Errorf("exit = %d, want 0", code)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty (the Grant path is slice 02's)", stdout)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty — the Gate is open", stderr)
			}
			rt := filepath.Join(xdg, "scm-token")
			if info, err := os.Stat(rt); err != nil {
				t.Errorf("no runtime dir: %v", err)
			} else if info.Mode().Perm() != 0o700 {
				t.Errorf("runtime dir mode = %o, want 700", info.Mode().Perm())
			}
			for _, p := range []string{filepath.Join(rt, "secrets"), filepath.Join(rt, "sessions", "4242")} {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("%s missing: %v", p, err)
				}
			}
			assertNoBW(t, marker)
		})
	}
}

func TestSessionStartRuntimeDir(t *testing.T) {
	marker := bwSentinel(t)
	repo := fixtureRepo(t, "token source: scm-token", "https://github.com/o/r.git")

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
			"token: gate closed — cannot create "+filepath.Join(xdg, "scm-token"))
		assertNoBW(t, marker)
	})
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
