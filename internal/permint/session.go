package permint

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
