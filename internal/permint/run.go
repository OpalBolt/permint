package permint

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

// Main is the process entry: it wires run to the real args and streams.
func Main() int { return run(os.Args[1:], os.Stdout, os.Stderr) }

// run is the testable entry point: cobra hangs off it and its return is
// the exit code. Usage errors — wrong argument counts, unknown commands —
// exit 2 with cobra's usage text; closed paths carry their own code.
func run(args []string, stdout, stderr io.Writer) int {
	root := newRoot()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.Execute()
	if err == nil {
		return 0
	}
	var usage usageError
	if errors.As(err, &usage) {
		fmt.Fprintln(stderr, "Error:", usage.Error())
		fmt.Fprintln(stdout, usage.cmd.UsageString())
		return 2
	}
	var code exitError
	if errors.As(err, &code) {
		return int(code)
	}
	fmt.Fprintln(stderr, "Error:", err)
	return 1
}

// usageError marks a usage error so run exits 2; cmd is the command whose
// usage text belongs with it.
type usageError struct {
	cmd *cobra.Command
	err error
}

func (e usageError) Error() string { return e.err.Error() }

// exitError is a closed path's exit code; its one line is already on
// stderr, so run returns the code without printing.
type exitError int

func (e exitError) Error() string { return fmt.Sprintf("exit %d", int(e)) }

// finish turns a command body's exit code into cobra's error.
func finish(code int) error {
	if code == 0 {
		return nil
	}
	return exitError(code)
}

// usageArgs wraps a cobra positional check so a wrong argument count is a
// usage error, not a runtime one.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError{cmd: cmd, err: err}
		}
		return nil
	}
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   "permint",
		Short: "Mint one short-lived, scoped GitHub Session token per agent launch",
		// run owns the printing and the exit codes.
		SilenceUsage:  true,
		SilenceErrors: true,
		// explicit Args: without it cobra's legacyArgs answers unknown
		// commands with an untyped error that would exit 1, not 2.
		Args: usageArgs(cobra.ArbitraryArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return usageError{cmd: cmd, err: errors.New(`unknown command for "permint"`)}
			}
			return usageError{cmd: cmd, err: fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
		},
	}
	// unknown words are usage errors, as in the shell: no completion or
	// help command of cobra's own.
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetHelpCommand(&cobra.Command{Use: "no-help", Hidden: true})
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return usageError{cmd: cmd, err: err}
	})

	root.AddCommand(&cobra.Command{
		Use:   "session-start <pid> <repo-dir>",
		Short: "open the Gate, spawn the Service, and print the one Grant path",
		Args:  usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(sessionStart(args[0], args[1], cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "session-stop <pid>",
		Short: "stop the Session: revoke the token, kill the Service, clean up",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(sessionStop(args[0], cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "forget",
		Short: "end the day: stop every Session and clear every Cache",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(forgetCommand(cmd.ErrOrStderr()))
		},
	})

	root.AddCommand(&cobra.Command{
		Use:   "login [<repo-dir>]",
		Short: "pre-warm the Cache for the Host of an enrolled repo",
		Args:  usageArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := "."
			if len(args) > 0 {
				dir = args[0]
			}
			return finish(loginCommand(dir, cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "status [<pid>]",
		Short: "report the newest Session or one pid's, never a token value",
		Args:  usageArgs(cobra.RangeArgs(0, 1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			pid := ""
			if len(args) > 0 {
				pid = args[0]
			}
			return finish(sessionStatus(pid, cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "ai-usage [<pid>]",
		Short: "tell the agent how to Fetch and use the token",
		Args:  usageArgs(cobra.RangeArgs(0, 1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			pid := ""
			if len(args) > 0 {
				pid = args[0]
			}
			return finish(aiUsage(pid, cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "token",
		Short: "Fetch the Session token from the Grant in PERMINT_GRANT",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(tokenFetch(cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:    "_service <pid> <repo-dir>",
		Short:  "the detached Grant Service, spawned by session-start",
		Hidden: true, // internal, absent from the usage text
		Args:   usageArgs(cobra.ExactArgs(2)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(serviceCommand(args[0], args[1], cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "_credential <get|store|erase>",
		Short: "git's credential helper, wired through the Launcher's env config",
		// internal, absent from the usage text
		Hidden: true,
		Args:   usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(credentialHelper(args[0], cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()))
		},
	})
	root.AddCommand(&cobra.Command{
		Use:    "_expire",
		Short:  "the expired-Cache sweep, run by the systemd user timer",
		Hidden: true, // internal, absent from the usage text
		Args:   usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, args []string) error {
			return finish(expireCommand(cmd.ErrOrStderr()))
		},
	})
	return root
}

// isPid is the shell's plain-integer pid: non-empty, digits only. A
// non-pid must never reach a path or the filesystem.
func isPid(pid string) bool {
	if pid == "" {
		return false
	}
	for _, r := range pid {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// mintVault is the one Vault per process: the Service's Fetch mints
// once per Session. mintForge is the Forge it mints through; tests
// swap baseURL for an httptest server.
var (
	mintVault = Vault{keyless: true}
	mintForge = &githubForge{vault: &mintVault}
)

// sessionStart is the launch path: the pid guard, the Gate, the runtime
// layout, the Cache pre-warm, then the detached Service — never a Mint;
// the first Fetch mints from the warm Cache. The pre-warm is the same
// LoadSecret login uses, so a Service is never born cold; the spawned
// child gets no BW_SESSION. Every closed path is one stderr line and a
// tokenless launch — exit 0, nothing on stdout, no Service. So is a
// spawn or socket that never comes up: v1's exit-1 mint failure at
// launch is dropped, Mint failures surface at Fetch time.
func sessionStart(pid, repo string, stdout, stderr io.Writer) int {
	if !isPid(pid) {
		fmt.Fprintf(stderr, "token: session-start — pid %s is not a pid\n", pid)
		return 0
	}
	// the Gate check derives Host and Repo scope once at launch; the
	// Service re-derives both from the repo at every Mint, so only the
	// Host survives — the pre-warm needs it
	host, _, reason, open := gate(repo)
	if !open {
		fmt.Fprintf(stderr, "token: gate closed — %s\n", reason)
		return 0
	}
	if !createRuntime(pid, stderr) {
		return 0
	}
	// pre-warm: the same LoadSecret login uses — BW_SESSION or one TTY
	// unlock, inside session-start's short life. A failed pre-warm is a
	// tokenless launch: one fix line, exit 0, no Service. The line is
	// fixed — the fix is the same whatever the bw failure was.
	if _, err := (&Vault{}).LoadSecret(host); err != nil {
		fmt.Fprintln(stderr, "token: session-start — the Cache is cold and there is no Unlock key — run permint login")
		return 0
	}
	grant := grantSocket(pid)
	if err := serviceStart(pid, repo); err != nil {
		fmt.Fprintf(stderr, "token: service failed to start — %s\n", err)
		return 0
	}
	// the child's Listen is async: poll until the Grant exists, so the
	// printed path answers a Fetch the moment it is read. A socket that
	// never comes up is a tokenless launch, not a failed launch.
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(grant); err == nil {
			fmt.Fprintln(stdout, grant)
			return 0
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(stderr, "token: service failed to start — no Grant socket at %s\n", grant)
			return 0
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// tokenFetch is the token command — the Fetch. It reads the Grant from
// PERMINT_GRANT, which the sandbox contract always carries, connects to
// the Service, and prints the Session token on stdout. An unset Grant,
// a dead socket, or an ERR reply is one stderr line, exit 1.
func tokenFetch(stdout, stderr io.Writer) int {
	grant := os.Getenv("PERMINT_GRANT")
	if grant == "" { // an empty value reads as unset
		fmt.Fprintln(stderr, "token: fetch — PERMINT_GRANT is unset, no Grant to connect to")
		return 1
	}
	token, err := fetchToken(grant)
	if err != nil {
		fmt.Fprintf(stderr, "token: fetch — %s\n", err)
		return 1
	}
	fmt.Fprintln(stdout, token)
	return 0
}

// serviceCommand is the _service command: guard the pid, listen on the
// Grant socket, answer Fetches until the listener dies. A bind failure
// is one stderr line — the service log, for a spawned Service — exit 1;
// the launch that spawned it went out long before.
func serviceCommand(pid, repo string, stderr io.Writer) int {
	if !isPid(pid) {
		fmt.Fprintf(stderr, "token: _service — pid %s is not a pid\n", pid)
		return 0
	}
	if err := serveSocket(grantSocket(pid), repo, stderr); err != nil {
		fmt.Fprintf(stderr, "token: service failed — %s\n", err)
		return 1
	}
	return 0
}

// createRuntime lays out $XDG_RUNTIME_DIR/permint with secrets/ and
// sessions/<pid>/: an unset XDG_RUNTIME_DIR or an unwritable dir is a
// tokenless launch, never a mint failure. The pid is already guarded.
func createRuntime(pid string, stderr io.Writer) bool {
	xdg := os.Getenv("XDG_RUNTIME_DIR")
	if xdg == "" { // an empty value reads as unset
		fmt.Fprintln(stderr, "token: gate closed — XDG_RUNTIME_DIR is unset")
		return false
	}
	runtime := filepath.Join(xdg, "permint")
	err := os.MkdirAll(filepath.Join(runtime, "secrets"), 0o700)
	if err == nil {
		err = os.MkdirAll(filepath.Join(runtime, "sessions", pid), 0o700)
	}
	if err == nil {
		err = os.Chmod(runtime, 0o700)
	}
	if err != nil {
		fmt.Fprintf(stderr, "token: gate closed — cannot create %s\n", runtime)
		return false
	}
	return true
}

// sessionStop is the exit cleanup, best-effort by contract: a pid that is
// not a pid or a Session that does not exist is one stderr line, exit 0 —
// cleanup never fails the launch. A live Session ends with the Service's
// own revoke — the STOP reply landing means revoked, dying — then the
// death is waited for, a SIGTERM fallback funnels through the same
// revoke-and-die, and the Session dir is removed.
func sessionStop(pid string, stderr io.Writer) int {
	if !isPid(pid) {
		fmt.Fprintf(stderr, "token: session-stop — pid %s is not a pid, nothing to clean\n", pid)
		return 0
	}
	if info, err := os.Stat(sessionDir(pid)); err != nil || !info.IsDir() {
		fmt.Fprintf(stderr, "token: session-stop — no session for pid %s, nothing to clean\n", pid)
		return 0
	}
	// 1. the Service itself revokes; only its own ERR reply is loud
	if err := sendStop(grantSocket(pid)); err != nil {
		var reply stopReplyError
		if errors.As(err, &reply) {
			fmt.Fprintf(stderr, "token: session-stop — %s, the session dir is deleted anyway\n", reply.err)
		}
		// a dead socket or a hung Service says nothing here — the
		// fallback kill below ends it
	}
	// 2. the OK reply only promises "revoked, dying" — wait for the
	// death; a zombie Service counts as gone (it can serve nothing)
	if child, ok := servicePid(pid); ok {
		if !waitPidGone(child, 2*time.Second) {
			// 3. still alive, or the dial never answered: SIGTERM
			// funnels into the same revoke-and-die
			_ = syscall.Kill(child, syscall.SIGTERM)
			if !waitPidGone(child, 2*time.Second) {
				// 4. a Service that survived everything is one stderr
				// line — never a failed launch
				fmt.Fprintf(stderr, "token: session-stop — service pid %d survived the stop, the session dir is deleted anyway\n", child)
			}
		}
	}
	_ = os.RemoveAll(sessionDir(pid))
	return 0
}

// forgetCommand ends the day: every Session runs the full stop sequence
// (revoke, kill the Service, remove the dir), then every Cache goes
// regardless of age. Best effort: a dead Service or a missing file is
// not an error and the exit is always 0; the Gate is repo-side, so it
// is untouched by construction.
func forgetCommand(stderr io.Writer) int {
	sessions := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "permint", "sessions")
	entries, err := os.ReadDir(sessions)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "token: forget — %v\n", err)
		}
	} else {
		for _, e := range entries {
			if info, err := e.Info(); err == nil && info.IsDir() && isPid(e.Name()) {
				sessionStop(e.Name(), stderr)
			}
		}
	}
	root, err := runtimeRoot()
	if err != nil {
		return 0 // no runtime dir: no Cache can exist
	}
	if err := os.RemoveAll(filepath.Join(root, "secrets")); err != nil {
		fmt.Fprintf(stderr, "token: forget — %v\n", err)
	}
	return 0
}

// loginCommand pre-warms the Cache for the Host of an enrolled repo —
// the pull is LoadSecret itself, the same path the session-start
// pre-warm reuses — so the next launch's first mint needs no bw. The
// process exits right after, so a TTY unlock key dies with it. A closed
// Gate answers one line and exits 0, the family's contract; a repo
// that cannot yield a Host is a real failure, one line, exit 1.
func loginCommand(repo string, stderr io.Writer) int {
	info := filepath.Join(repo, ".scratch", "projectinfo.md")
	data, err := os.ReadFile(info)
	if err != nil {
		fmt.Fprintf(stderr, "token: login — no token source line — no %s\n", info)
		return 0
	}
	if value := tokenSource(data); value != "permint" {
		if value == "" {
			value = "missing"
		}
		fmt.Fprintf(stderr, "token: login — token source '%s' mints nothing\n", value)
		return 0
	}
	host, _, err := hostAndSlugFromRepo(repo)
	if err != nil {
		fmt.Fprintf(stderr, "token: login — %s\n", err)
		return 1
	}
	if _, err := (&Vault{}).LoadSecret(host); err != nil { // spill: login keeps its own vault; mintVault is the Service's (keyless)
		fmt.Fprintf(stderr, "token: login — %s\n", err)
		return 1
	}
	return 0
}

// expireCommand sweeps every expired Cache: for each .secret in the
// Cache dir past its window, removeCache drops both files. Best effort
// and silent — no Gate, no Bitwarden, no Vault; nothing expired or no
// Cache dir is a quiet exit 0, an I/O failure is one stderr line.
func expireCommand(stderr io.Writer) int {
	root, err := runtimeRoot()
	if err != nil {
		return 0 // no runtime dir: no Cache can exist
	}
	secrets := filepath.Join(root, "secrets")
	entries, err := os.ReadDir(secrets)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "token: expire — %v\n", err)
		}
		return 0
	}
	window := loadCacheWindow()
	for _, e := range entries {
		host, ok := strings.CutSuffix(e.Name(), ".secret")
		if !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			fmt.Fprintf(stderr, "token: expire — %v\n", err)
			continue
		}
		if now().Sub(info.ModTime()) > window { // the same check as LoadSecret
			if err := removeCache(root, host); err != nil {
				fmt.Fprintf(stderr, "token: expire — %v\n", err)
			}
		}
	}
	return 0
}

// waitPidGone polls until the pid is gone — dead or a zombie — or the
// deadline passes.
func waitPidGone(child int, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for !pidGone(child) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	return pidGone(child)
}

// sessionStatus reports the newest Session or one pid's, over the
// Service socket; it never prints a token value. A missing Session, a
// non-pid, or a Service that does not answer is one stderr line,
// exit 1.
func sessionStatus(pid string, stdout, stderr io.Writer) int {
	// the sandbox contract: a granted Grant replaces the listing a
	// per-file sandbox cannot do. The dial is the missing-Grant check:
	// a dead socket is v1's loud line, exit 1.
	if grant := os.Getenv("PERMINT_GRANT"); grant != "" {
		if pid == "" || sessionDir(pid) == filepath.Dir(grant) {
			return statusOverSocket(grant, stdout, stderr, "PERMINT_GRANT is set but its Grant is missing")
		}
	}
	var grant string
	if pid != "" {
		if !isPid(pid) {
			fmt.Fprintf(stderr, "token: status — pid %s is not a pid\n", pid)
			return 1
		}
		if info, err := os.Stat(sessionDir(pid)); err != nil || !info.IsDir() {
			fmt.Fprintf(stderr, "token: status — no session for pid %s\n", pid)
			return 1
		}
		grant = grantSocket(pid)
	} else {
		dir, ok, err := newestSession()
		if err != nil {
			fmt.Fprintf(stderr, "token: status — %v\n", err)
			return 1
		}
		if !ok {
			fmt.Fprintln(stderr, "token: status — no session")
			return 1
		}
		grant = filepath.Join(dir, grantSockFile)
	}
	return statusOverSocket(grant, stdout, stderr, "")
}

// statusOverSocket dials one Grant, sends STATUS, and prints the
// report. A dial failure is one stderr line, exit 1 — same contract as
// a missing session; over the sandbox Grant the caller names it v1's
// loud line (dialLine), elsewhere the dial's own reason says it.
func statusOverSocket(grant string, stdout, stderr io.Writer, dialLine string) int {
	rep, err := sendStatus(grant)
	if err != nil {
		var dial statusDialError
		if errors.As(err, &dial) && dialLine != "" {
			fmt.Fprintf(stderr, "token: status — %s\n", dialLine)
		} else {
			fmt.Fprintf(stderr, "token: status — %v\n", err)
		}
		return 1
	}
	printStatusReport(rep, stdout)
	return 0
}

// printStatusReport writes the five report lines from the Service's
// STATUS reply — the client formats, the Service only reports. It
// cannot print a token value: the reply carries none.
func printStatusReport(rep statusReport, stdout io.Writer) {
	live, left := "none", "-"
	if rep.live {
		live = "live"
		left = strconv.Itoa(rep.left/60) + "m" // expired reads 0m, as v1
	}
	fmt.Fprintf(stdout, "Host: %s\nService PID: %d\nToken: %s\nMints: %d\nTime left: %s\n",
		rep.host, rep.pid, live, rep.mints, left)
}

// aiUsage answers the two questions a sandboxed agent asks: do I hold
// a Session token, and how do I use it. One guide on stdout, addressed
// to the agent, teaching the Fetch pattern but never a token value and
// never a file to cat. Every miss is one stderr line that names the
// cause, exit 1 — status's contract, with the why spelled out.
func aiUsage(pid string, stdout, stderr io.Writer) int {
	// the sandbox contract: a granted Grant replaces the listing a
	// per-file sandbox cannot do. The dial is the missing-Grant check:
	// a dead socket is v1's loud line, exit 1.
	if grant := os.Getenv("PERMINT_GRANT"); grant != "" {
		if pid == "" || sessionDir(pid) == filepath.Dir(grant) {
			return usageOverSocket(grant, stdout, stderr, "PERMINT_GRANT is set but its Grant is missing")
		}
	}
	var grant string
	if pid != "" {
		if !isPid(pid) {
			fmt.Fprintf(stderr, "token: ai-usage — pid %s is not a pid\n", pid)
			return 1
		}
		if info, err := os.Stat(sessionDir(pid)); err != nil || !info.IsDir() {
			fmt.Fprintf(stderr, "token: ai-usage — no session for pid %s\n", pid)
			return 1
		}
		grant = grantSocket(pid)
	} else {
		if os.Getenv("XDG_RUNTIME_DIR") == "" {
			fmt.Fprintln(stderr, "token: ai-usage — XDG_RUNTIME_DIR is unset, no Session can exist here")
			return 1
		}
		var err error
		var ok bool
		var dir string
		if dir, ok, err = newestSession(); err != nil {
			fmt.Fprintf(stderr, "token: ai-usage — %v\n", err)
			return 1
		} else if !ok {
			fmt.Fprintln(stderr, "token: ai-usage — no session: this launch is tokenless (closed Gate or failed Mint)")
			return 1
		}
		grant = filepath.Join(dir, grantSockFile)
	}
	return usageOverSocket(grant, stdout, stderr, "")
}

// usageOverSocket dials one Grant and prints the guide when a Service
// answers — the dial is the live-Session check; the guide needs
// nothing from the reply. A dial failure is one stderr line, exit 1 —
// same contract as a missing session; over the sandbox Grant the
// caller names it v1's loud line (dialLine), elsewhere the dial's own
// reason says it.
func usageOverSocket(grant string, stdout, stderr io.Writer, dialLine string) int {
	if _, err := sendStatus(grant); err != nil {
		var dial statusDialError
		if errors.As(err, &dial) && dialLine != "" {
			fmt.Fprintf(stderr, "token: ai-usage — %s\n", dialLine)
		} else {
			fmt.Fprintf(stderr, "token: ai-usage — %v\n", err)
		}
		return 1
	}
	printAIUsage(stdout)
	return 0
}

// newestSession picks the newest session directory by mtime — pids are
// not monotonic. An unreadable dir is an error, not "no session": a
// denied listing must fail loud, so this reads with os.ReadDir, never
// filepath.Glob (which swallows I/O errors).
func newestSession() (string, bool, error) {
	sessions := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "permint", "sessions")
	entries, err := os.ReadDir(sessions)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil // no sessions dir yet: no session, not a failure
		}
		return "", false, fmt.Errorf("cannot list %s: %w", sessions, err)
	}
	best, bestMod := "", time.Time{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.IsDir() {
			continue
		}
		if best == "" || info.ModTime().After(bestMod) {
			best, bestMod = filepath.Join(sessions, e.Name()), info.ModTime()
		}
	}
	return best, best != "", nil
}

// sessionDir is the session directory for a pid; the pid is already
// guarded. An unset XDG_RUNTIME_DIR leaves a relative path that does not
// exist, as in the shell.
func sessionDir(pid string) string {
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "permint", "sessions", pid)
}
