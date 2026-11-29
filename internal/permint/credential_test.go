package permint

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// happyMint is the fake forge setup a served-host helper test needs:
// the forge, the vault item, a repo the Gate serves, and a Service.
func happyMint(t *testing.T) (got *[]capturedRequest) {
	t.Helper()
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour).Truncate(time.Second).UTC()))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey) // spill: the Service's vault is keyless; the cold fill needs a session key
	grant, _ := serveTemp(t, repo)
	t.Setenv("PERMINT_GRANT", grant)
	return got
}

// A `get` for a served host Fetches through the Service exactly like the
// token command: the credential pair on stdout, exit 0, exactly one mint.
func TestCredentialGetThroughService(t *testing.T) {
	got := happyMint(t)
	var stdout, stderr bytes.Buffer
	code := credentialHelper("get", strings.NewReader("protocol=https\nhost=github.com\n\n"), &stdout, &stderr)
	if code != 0 || stderr.String() != "" {
		t.Fatalf("exit = %d, stderr %q; want 0, empty", code, stderr.String())
	}
	if stdout.String() != "username=x-access-token\npassword=lgh-token\n" {
		t.Errorf("stdout = %q, want the credential pair", stdout.String())
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want exactly one mint", len(*got))
	}
}

// A foreign host gets no output, exit 0, and no Fetch at all — the
// Session token must never ride to a host the Forge does not serve.
func TestCredentialForeignHostAnswersNothing(t *testing.T) {
	got := happyMint(t)
	grant, log := serveTemp(t, fixtureRepo(t, "token source: permint", "https://github.com/o/r.git"))
	t.Setenv("PERMINT_GRANT", grant)
	var stdout, stderr bytes.Buffer
	code := credentialHelper("get", strings.NewReader("protocol=https\nhost=gitlab.com\n\n"), &stdout, &stderr)
	if code != 0 || stdout.String() != "" || stderr.String() != "" {
		t.Errorf("exit = %d, stdout %q, stderr %q; want silent 0", code, stdout.String(), stderr.String())
	}
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want 0 for a foreign host", len(*got))
	}
	if log.Len() != 0 {
		t.Errorf("service log = %q, want no Fetch at all", log.String())
	}
}

// store and erase are silent no-ops: the Grant here is dead, so any
// Fetch would fail loudly.
func TestCredentialStoreEraseAreNoOps(t *testing.T) {
	t.Setenv("PERMINT_GRANT", filepath.Join(t.TempDir(), "gone.sock"))
	for _, verb := range []string{"store", "erase"} {
		var stdout, stderr bytes.Buffer
		code := credentialHelper(verb, strings.NewReader("protocol=https\nhost=github.com\n\n"), &stdout, &stderr)
		if code != 0 || stdout.String() != "" || stderr.String() != "" {
			t.Errorf("%s = exit %d, stdout %q, stderr %q; want a silent no-op", verb, code, stdout.String(), stderr.String())
		}
	}
}

// Fetch failure — a dead Grant, or none at all — is one stderr line,
// exit 1, empty stdout: tokenFetch's exact contract.
func TestCredentialGetFailsLoud(t *testing.T) {
	cases := []struct{ name, grant, line string }{
		{"dead grant", filepath.Join(t.TempDir(), "gone.sock"), ""},
		{"unset grant", "", "token: credential — PERMINT_GRANT is unset, no Grant to connect to"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PERMINT_GRANT", tc.grant)
			var stdout, stderr bytes.Buffer
			code := credentialHelper("get", strings.NewReader("protocol=https\nhost=github.com\n\n"), &stdout, &stderr)
			line := tc.line
			if line == "" {
				sock := tc.grant
				line = "token: credential — cannot connect to " + sock + ": dial unix " + sock + ": connect: no such file or directory"
			}
			assertOneLine(t, code, 1, stdout.String(), stderr.String(), line)
		})
	}
}

// An unknown verb is one stderr line, non-zero, never silent.
func TestCredentialUnknownVerbFailsLoud(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := credentialHelper("list", strings.NewReader(""), &stdout, &stderr)
	assertOneLine(t, code, 1, stdout.String(), stderr.String(), `token: credential — unknown verb "list", want get, store, or erase`)
}

// Through REAL git: `git credential fill` runs the helper through the
// env-only wiring — the same protocol a push uses, no config file.
func TestCredentialThroughGitFill(t *testing.T) {
	got := happyMint(t)
	t.Setenv("SCM_TOKEN_TEST_CHILD", "1") // the spawned test binary runs the CLI faithfully
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "credential", "fill")
	cmd.Dir = t.TempDir() // anywhere: the helper never looks at the repo
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\n")
	// Hermetic: a URL-scoped helper in the host's global gitconfig (gh's
	// for github.com) answers the fill before the env-wired helper under
	// test. Neutralize the file configs and strip ambient GIT_* wiring,
	// so only this test's helper can answer.
	env := make([]string, 0, len(os.Environ())+6)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=!"+exe+" _credential",
		"GIT_TERMINAL_PROMPT=0", // a failing helper must fail fast, not prompt
	)
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("git credential fill: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("git credential fill: %v", err)
	}
	if !strings.Contains(string(out), "username=x-access-token\n") {
		t.Errorf("fill stdout = %q, want username=x-access-token", string(out))
	}
	if !strings.Contains(string(out), "password=lgh-token\n") {
		t.Errorf("fill stdout = %q, want the minted token", string(out))
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want exactly one mint", len(*got))
	}
}
