package permint

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Time seams: the wake loop reads the clock and sleeps through these
// package vars so tests record durations instead of waiting.
var (
	now   = time.Now
	sleep = time.Sleep
)

const (
	// refresherMargin is how long before Expiry the Refresher wakes.
	refresherMargin = 600 * time.Second
	// refresherRetry is the sleep between failed re-mint attempts.
	refresherRetry = 60 * time.Second
	// refresherFloor keeps an Expiry already inside the margin waking on
	// the next wake instead of spinning.
	refresherFloor = time.Second
)

// refresher is the detached wake loop: one absolute deadline per wake —
// Expiry−600s with a 1s floor — then the session check, the Host and
// Repo scope re-derive from the repo, the re-mint, the rewrite. A gone
// Session dir ends the process with exit 0; a failed re-mint keeps the
// old token, logs one line, and retries after 60s. Nothing here may
// reach the TTY: the spawn redirects stdout and stderr to the refresher
// log.
func refresher(pid, repo, expiry string, stderr io.Writer) int {
	if !isPid(pid) {
		fmt.Fprintf(stderr, "token: _refresher — pid %s is not a pid\n", pid)
		return 0
	}
	sec, err := strconv.ParseInt(expiry, 10, 64)
	if err != nil {
		fmt.Fprintf(stderr, "token: _refresher — expiry %s is not an epoch second\n", expiry)
		return 0
	}
	next := time.Unix(sec, 0)
	for {
		delay := next.Add(-refresherMargin).Sub(now())
		if delay < refresherFloor {
			delay = refresherFloor
		}
		sleep(delay)
		for {
			if info, err := os.Stat(sessionDir(pid)); err != nil || !info.IsDir() {
				return 0 // the Session is gone — that is the whole process
			}
			host, slug, err := hostAndSlugFromRepo(repo)
			if err != nil {
				refresherFailed(stderr, err)
				sleep(refresherRetry)
				continue
			}
			token, minted, err := mintForge.Mint(context.Background(), host, slug)
			if err != nil {
				refresherFailed(stderr, err)
				sleep(refresherRetry)
				continue
			}
			if _, err := writeSessionFiles(pid, host, token, minted); err != nil {
				refresherFailed(stderr, err)
				sleep(refresherRetry)
				continue
			}
			next = minted
			break
		}
	}
}

// refresherFailed is the one line per failed attempt; status greps it
// verbatim from the refresher log.
func refresherFailed(stderr io.Writer, err error) {
	fmt.Fprintf(stderr, "token: re-mint failed — %s\n", err)
}

// refresherStart spawns the _refresher loop as a detached child: own
// session (Setsid), stdin from the null device, stdout and stderr
// appended to the refresher log; then the child's pid lands in the pid
// file at 0600. A live Refresher from an earlier session-start on the
// same pid is killed first, so a restart never orphans one; a stale or
// dead pid is simply overwritten.
func refresherStart(pid, repo string, expiry time.Time) error {
	dir := sessionDir(pid)
	if old, err := readPid(filepath.Join(dir, "refresher.pid")); err == nil &&
		old > 1 && old != os.Getpid() && pidAlive(old) {
		_ = syscall.Kill(old, syscall.SIGTERM) // best effort — the new spawn proceeds either way
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "refresher.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "_refresher", pid, repo, strconv.FormatInt(expiry.Unix(), 10))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // own session: outlives the launcher, off the TTY
	// cmd.Stdin stays nil: os/exec reads /dev/null for the child.
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return err
	}
	child := cmd.Process.Pid
	_ = cmd.Process.Release() // nobody Waits the Refresher; it outlives session-start
	return writeCacheFile(filepath.Join(dir, "refresher.pid"), []byte(strconv.Itoa(child)+"\n"))
}

// pidAlive is the signal-0 probe: only a live pid answers nil.
func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// readPid reads one plain-integer pid from a pid file.
func readPid(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}
