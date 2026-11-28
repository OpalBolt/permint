package permint

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// credentialUsername is GitHub's installation-token username — the name
// v1's push recipe already used.
const credentialUsername = "x-access-token"

// credentialHelper is the hidden _credential verb: git's credential
// protocol against the Session. `get` answers a served host with the
// username and the Session token — fetched through the Service exactly
// like the token command, so the idle timer resets and the failure
// contract is shared: one stderr line, exit 1. `store` and `erase` are
// silent no-ops — the Service owns the token's life, nothing to persist.
func credentialHelper(verb string, stdin io.Reader, stdout, stderr io.Writer) int {
	switch verb {
	case "get":
	case "store", "erase": // nothing to persist
		return 0
	default:
		fmt.Fprintf(stderr, "token: credential — unknown verb %q, want get, store, or erase\n", verb)
		return 1
	}
	host := requestHost(stdin)
	if _, served := forges[host]; !served {
		// the Session token must never ride to a host the Forge does
		// not serve: no output, no Fetch
		return 0
	}
	grant := os.Getenv("PERMINT_GRANT")
	if grant == "" { // an empty value reads as unset
		fmt.Fprintln(stderr, "token: credential — PERMINT_GRANT is unset, no Grant to connect to")
		return 1
	}
	token, err := fetchToken(grant)
	if err != nil {
		fmt.Fprintf(stderr, "token: credential — %s\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "username=%s\npassword=%s\n", credentialUsername, token)
	return 0
}

// requestHost reads git's key=value request lines until the blank line
// that ends the request and returns the queried host, empty if absent.
func requestHost(stdin io.Reader) string {
	host := ""
	sc := bufio.NewScanner(stdin)
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok && k == "host" {
			host = v
		}
	}
	return host
}
