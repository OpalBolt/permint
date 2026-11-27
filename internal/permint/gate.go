package permint

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// forges is the one Host→Forge map: adding a Forge is one map line and
// its forge file.
var forges = map[string]string{
	"github.com": "github",
}

// gate checks the repo's token source line and derives the Host and
// Repo scope from the origin remote. ok is false when the Gate is
// closed; reason is the one-line why, in the shell's order of checks.
// A closed Gate never touches Bitwarden.
func gate(repo string) (host, slug, reason string, ok bool) {
	info := filepath.Join(repo, ".scratch", "projectinfo.md")
	data, err := os.ReadFile(info)
	if err != nil {
		return "", "", "no token source line — no " + info, false
	}
	if value := tokenSource(data); value != "permint" {
		if value == "" {
			value = "missing"
		}
		return "", "", fmt.Sprintf("token source '%s' mints nothing", value), false
	}
	host, slug, err = hostAndSlugFromRepo(repo)
	if err != nil {
		return "", "", err.Error(), false
	}
	return host, slug, "", true
}

// hostAndSlugFromRepo derives the Host and Repo scope from the repo's
// origin remote alone — the token-source line is the Gate's business,
// checked once at launch, while the Refresher re-runs exactly this on
// every wake so a remote that changed mid-session is honoured.
func hostAndSlugFromRepo(repo string) (string, string, error) {
	out, err := exec.Command("git", "-C", repo, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", "", errors.New("no origin remote in " + repo)
	}
	url := strings.TrimSpace(string(out))
	host, slug := hostAndSlugFromURL(url)
	if host == "" {
		return "", "", errors.New("no Host in origin url " + url)
	}
	if _, open := forges[host]; !open {
		return "", "", errors.New("no forge for Host " + host)
	}
	if slug == "" {
		return "", "", errors.New("no owner/name in origin url " + url)
	}
	return host, slug, nil
}

// tokenSource is the first word after `token source:` on the first
// matching line of the projectinfo; a trailing comment is allowed and an
// empty value reads as missing.
func tokenSource(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		rest, found := strings.CutPrefix(line, "token source:")
		if !found {
			continue
		}
		if words := strings.Fields(rest); len(words) > 0 {
			return words[0]
		}
		return ""
	}
	return ""
}

// hostAndSlugFromURL is the Host hostname and the owner/name slug from
// a git remote url, scp and url forms: strip the scheme up to the first
// / or the part after the first :, then a user@; the slug is the first
// two path segments, a trailing .git dropped.
func hostAndSlugFromURL(url string) (host, slug string) {
	var path string
	if i := strings.Index(url, "://"); i >= 0 {
		rest := url[i+len("://"):]
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			host, path = rest[:j], rest[j+1:]
		} else {
			host = rest
		}
	} else {
		host = url
		if j := strings.IndexByte(host, ':'); j >= 0 {
			host, path = host[:j], host[j+1:]
		}
	}
	if j := strings.IndexByte(host, '@'); j >= 0 {
		host = host[j+1:]
	}
	return host, slugFromPath(path)
}

// slugFromPath is the owner/name in the first two path segments of a
// remote url path; a .git suffix on the name is not part of the slug.
func slugFromPath(path string) string {
	words := strings.Split(strings.Trim(path, "/"), "/")
	if len(words) < 2 || words[0] == "" || words[1] == "" {
		return ""
	}
	return words[0] + "/" + strings.TrimSuffix(words[1], ".git")
}
