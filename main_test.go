package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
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
		if err := os.MkdirAll(filepath.Join(xdg, "scm-token"), 0o700); err != nil {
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
		if err := os.MkdirAll(filepath.Join(xdg, "scm-token"), 0o700); err != nil {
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

func TestRefresherShape(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	code, stdout, stderr := runCLI(t, "_refresher", "4242", "/tmp/repo", "9999999999")
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("code %d, stdout %q, stderr %q; want all quiet", code, stdout, stderr)
	}
	code, stdout, stderr = runCLI(t, "_refresher", "4242x", "/tmp/repo", "9999999999")
	assertOneLine(t, code, 0, stdout, stderr, "token: _refresher — pid 4242x is not a pid")
}
