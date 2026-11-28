package permint

import (
	"fmt"
	"io"
	"os/exec"
)

// lookGh is the gh-on-PATH check; a seam so tests can show and hide
// the gh section of the agent guide.
var lookGh = exec.LookPath

// printAIUsage writes the agent-facing guide: what the Session token
// covers and how to use it. The token crosses to the sandbox only on a
// Fetch — the Grant is a socket, there is no file to cat — so the
// guide teaches the Fetch pattern and names no path. gh on PATH picks
// the gh form; without gh, the raw API form. It prints no token value:
// every recipe reads the token from permint token at use time.
func printAIUsage(stdout io.Writer) {
	var how string
	if _, err := lookGh("gh"); err == nil {
		how = `gh is on PATH — the token rides in GH_TOKEN, fetched fresh:
  GH_TOKEN="$(permint token)" gh issue create --repo <owner>/<repo> --title "..."
  GH_TOKEN="$(permint token)" gh pr create --repo <owner>/<repo> --fill
`
	} else {
		how = `GitHub API (Issues, Pull requests, Contents — read+write):
  curl -H "Authorization: Bearer $(permint token)" \
    https://api.github.com/repos/<owner>/<repo>/issues \
    -d '{"title":"..."}'
`
	}
	fmt.Fprintf(stdout, `permint — GitHub session token, for this agent

What: one short-lived GitHub installation token, the Repo scope:
      it reaches exactly one repo — the one this Session was opened
      for — and nothing else.
Fetch: permint token
      prints the live token on stdout. Fetch again before each use;
      an idle token is revoked, the next Fetch mints a fresh one.

%s
git push:
  git push
  (needs nothing — the credential helper is already wired)

Rules: a Fetch that fails prints one loud line:
       flag it to the operator; do not retry in a loop.
       Never echo the token value.
       Time left and mints: permint status.
`, how)
}
