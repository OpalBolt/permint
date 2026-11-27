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

// writeSessionFiles writes the Session token file — the token plus one
// trailing newline at 0600, the only secret the sandbox ever reads — and
// the Expiry file (epoch seconds) under sessions/<pid>/, and returns
// the Grant: the token file path.
func writeSessionFiles(pid, host, token string, expiry time.Time) (string, error) {
	dir := sessionDir(pid)
	if !strings.HasSuffix(token, "\n") {
		token += "\n"
	}
	grant := filepath.Join(dir, host+".token")
	if err := writeCacheFile(grant, []byte(token)); err != nil {
		return "", fmt.Errorf("cannot write the token file: %w", err)
	}
	if err := writeCacheFile(filepath.Join(dir, "expiry"),
		[]byte(strconv.FormatInt(expiry.Unix(), 10)+"\n")); err != nil {
		return "", fmt.Errorf("cannot write the expiry file: %w", err)
	}
	return grant, nil
}

// printStatus writes the three report lines — Host, time left, Refresher
// PID — plus a fourth only when refresher.log holds a failed re-mint:
// the last such line, verbatim. It never reads the token file's content,
// only its name, so no token value can reach the output. Under the
// sandbox contract the Grant's name carries the Host, so no listing is
// needed.
func printStatus(dir, grant string, stdout io.Writer) {
	host := "-"
	if grant != "" {
		host = strings.TrimSuffix(filepath.Base(grant), ".token")
	} else if matches, _ := filepath.Glob(filepath.Join(dir, "*.token")); len(matches) > 0 {
		for _, m := range matches { // the first regular token file, as the shell's [ -f ]
			if info, err := os.Stat(m); err == nil && info.Mode().IsRegular() {
				host = strings.TrimSuffix(filepath.Base(m), ".token")
				break
			}
		}
	}
	left := "-"
	if data, err := os.ReadFile(filepath.Join(dir, "expiry")); err == nil {
		if line, _, _ := strings.Cut(string(data), "\n"); isPid(line) { // digits only, as the shell's expiry guard
			seconds, _ := strconv.ParseInt(line, 10, 64)
			remaining := seconds - time.Now().Unix()
			if remaining < 0 {
				remaining = 0 // expired reads 0m
			}
			left = strconv.FormatInt(remaining/60, 10) + "m"
		}
	}
	rpid := "-"
	if child, err := readPid(filepath.Join(dir, "refresher.pid")); err == nil && pidAlive(child) {
		rpid = strconv.Itoa(child)
	}
	fmt.Fprintf(stdout, "Host: %s\nTime left: %s\nRefresher PID: %s\n", host, left, rpid)
	if data, err := os.ReadFile(filepath.Join(dir, "refresher.log")); err == nil {
		last := ""
		for _, line := range strings.Split(string(data), "\n") {
			if strings.Contains(line, "re-mint failed") {
				last = line
			}
		}
		if last != "" {
			fmt.Fprintln(stdout, last)
		}
	}
}

// lookGh is the gh-on-PATH check; a seam so tests can show and hide
// the gh section of the agent guide.
var lookGh = exec.LookPath

// firstTokenFile is the first regular *.token file in a Session dir —
// the Grant. An empty name means the Session holds no token file. It
// reads with os.ReadDir, never filepath.Glob: a denied listing must
// surface, and Glob swallows I/O errors as empty matches.
func firstTokenFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("cannot list %s: %w", dir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".token") && e.Type().IsRegular() {
			return filepath.Join(dir, e.Name()), nil
		}
	}
	return "", nil
}

// printAIUsage writes the agent-facing guide: what the Session token
// is, where the Grant sits, and how to use it to make data in GitHub.
// It prints the Grant path, never the token value. gh on PATH picks
// the gh form; without gh, the raw API form.
func printAIUsage(grant string, stdout io.Writer) {
	var how string
	if _, err := lookGh("gh"); err == nil {
		how = fmt.Sprintf(`gh is on PATH — the token rides in GH_TOKEN:
  GH_TOKEN="$(cat %s)" gh issue create --repo <owner>/<repo> --title "..."
  GH_TOKEN="$(cat %s)" gh pr create --repo <owner>/<repo> --fill
`, grant, grant)
	} else {
		how = fmt.Sprintf(`GitHub API (Issues, Pull requests, Contents — read+write):
  curl -H "Authorization: Bearer $(cat %s)" \
    https://api.github.com/repos/<owner>/<repo>/issues \
    -d '{"title":"..."}'
`, grant)
	}
	fmt.Fprintf(stdout, `permint — GitHub session token, for this agent

What: a short-lived GitHub installation token,
      scoped to exactly one repo.
Where: %s
      (one line, the token, plus a trailing newline — strip it;
      a Refresher rotates the file, so re-read it before each use)

%s
git push:
  git push https://x-access-token:$(cat %s)@github.com/<owner>/<repo>.git HEAD
  (one push at a time; never store the token in a remote URL)

Rules: reaches only the repo the origin remote names.
       Never echo the token value.
       Time left: permint status.
`, grant, how, grant)
}

// killRefresher SIGTERMs the Session's Refresher — the same signal and
// guards the restart path uses. Best-effort: a missing pid file, a stale
// or dead pid, or a racing kill is silent.
func killRefresher(pid string) {
	if old, err := readPid(filepath.Join(sessionDir(pid), "refresher.pid")); err == nil &&
		old > 1 && old != os.Getpid() && pidAlive(old) {
		_ = syscall.Kill(old, syscall.SIGTERM)
	}
}

// revokeSessionToken revokes the Session token with the token itself as
// the credential: the first *.token file in the Session dir, whose name
// carries the Host, so the stop needs no repo. Best-effort by contract:
// no token file skips silently, a failed revoke is one stderr line, and
// the cleanup continues either way.
func revokeSessionToken(pid string, stderr io.Writer) {
	matches, _ := filepath.Glob(filepath.Join(sessionDir(pid), "*.token"))
	var tokenFile string
	for _, m := range matches {
		if info, err := os.Stat(m); err == nil && info.Mode().IsRegular() {
			tokenFile = m
			break
		}
	}
	if tokenFile == "" {
		return // no token file — nothing to revoke
	}
	host := strings.TrimSuffix(filepath.Base(tokenFile), ".token")
	if _, open := forges[host]; !open {
		fmt.Fprintf(stderr, "token: session-stop — no forge for Host %s, skipping the revoke\n", host)
		return
	}
	data, err := os.ReadFile(tokenFile)
	if err == nil {
		token, _, _ := strings.Cut(string(data), "\n") // the first line, as the shell reads it
		err = mintForge.Revoke(context.Background(), host, token)
	}
	if err != nil {
		fmt.Fprintf(stderr, "token: session-stop — revoke for %s failed, the session dir is deleted anyway\n", host)
	}
}
