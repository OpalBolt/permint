package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// writeSessionFiles writes the Session token file — the token plus one
// trailing newline at 0600, the only file the sandbox ever reads — and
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
