package permint

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Secret is the per-Host Minting secret: the App private key PEM and
// the App / Installation ids.
type Secret struct {
	PrivateKeyPEM  string
	AppID          string
	InstallationID string
}

// Vault serves LoadSecret from the per-Host Cache. The zero value is
// ready to use. keyless forbids the interactive unlock: only BW_SESSION
// counts as a key, so the fill path never runs bw without one.
type Vault struct {
	keyless bool
}

// LoadSecret returns the Host's Minting secret: a warm Cache (the
// secret file exists) reads back the cached files and Bitwarden is
// never touched; a cold Cache fills the files first, then reads them.
func (v *Vault) LoadSecret(host string) (Secret, error) {
	root, err := runtimeRoot()
	if err != nil {
		return Secret{}, err
	}
	secretPath := filepath.Join(root, "secrets", host+".secret")
	if fi, err := os.Stat(secretPath); err == nil && fi.Mode().IsRegular() {
		if now().Sub(fi.ModTime()) <= loadCacheWindow() {
			return readCache(root, host)
		}
		removeCache(root, host)
	}
	if err := v.fill(root, host); err != nil {
		return Secret{}, err
	}
	return readCache(root, host)
}

// errKeylessCold is the keyless Vault's cold-Cache signal: no
// BW_SESSION and no permission to unlock. errors.Is-able, so the
// Service maps it to the one fix line.
var errKeylessCold = errors.New("no BW_SESSION and the Vault must not unlock")

// removeCache unlinks the Host's Cache files — secret first, then
// params, the mirror of fill's order, so a crash mid-removal leaves a
// cold Cache. Unlink only: never a Bitwarden call. The error is for the
// sweep's stderr line; the cold-path caller ignores it (best effort).
func removeCache(root, host string) error {
	err := os.Remove(filepath.Join(root, "secrets", host+".secret"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err = os.Remove(filepath.Join(root, "secrets", host+".params"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// sessionKey returns BW_SESSION from the environment when set;
// otherwise it runs ONE `bw unlock --raw` — the key dies with the
// call, so a later cold fill unlocks again. The Service is keyless and
// never reaches the unlock.
func (v *Vault) sessionKey() (string, error) {
	if key := os.Getenv("BW_SESSION"); key != "" {
		return key, nil
	}
	if v.keyless {
		return "", errKeylessCold
	}
	cmd := exec.Command("bw", "unlock", "--raw")
	// bw asks for the master password on stderr and reads it from
	// stdin, so the child needs both from this process: inherited from
	// exec's defaults, stdin is /dev/null and the prompt dies unseen.
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	key := strings.TrimSpace(string(out))
	if err != nil || key == "" {
		return "", fmt.Errorf("no BW_SESSION and bw unlock failed")
	}
	return key, nil
}

const cacheWindowDefault = 720 * time.Minute

// loadCacheWindow reads PERMINT_CACHE_WINDOW — cache minutes, default
// 720. An unparsable or non-positive value logs one line to stderr and
// falls back to the default; an empty value reads as unset.
func loadCacheWindow() time.Duration {
	if v := os.Getenv("PERMINT_CACHE_WINDOW"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Minute
		}
		fmt.Fprintf(os.Stderr, "token: PERMINT_CACHE_WINDOW=%q is not minutes — using the default 720\n", v)
	}
	return cacheWindowDefault
}

// fill fetches the item from Bitwarden and writes the Cache: params
// first, secret last — the secret file is the warm signal, so a crash
// between the writes leaves a cold Cache that heals on the next mint.
func (v *Vault) fill(root, host string) error {
	key, err := v.sessionKey()
	if err != nil {
		return err
	}
	s, err := v.lookup(key, host)
	if err != nil {
		return err
	}
	for _, dir := range []string{root, filepath.Join(root, "secrets")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("cannot create the cache dir %s: %w", dir, err)
		}
		// explicit Chmod: never rely on umask
		if err := os.Chmod(dir, 0700); err != nil {
			return fmt.Errorf("cannot set the cache dir mode for %s: %w", dir, err)
		}
	}
	params := fmt.Sprintf("APP_ID=%s\nINSTALLATION_ID=%s\n", s.AppID, s.InstallationID)
	if err := writeCacheFile(filepath.Join(root, "secrets", host+".params"), []byte(params)); err != nil {
		return fmt.Errorf("cannot write the cache for %s: %w", host, err)
	}
	secretPEM := s.PrivateKeyPEM
	if !strings.HasSuffix(secretPEM, "\n") {
		secretPEM += "\n"
	}
	if err := writeCacheFile(filepath.Join(root, "secrets", host+".secret"), []byte(secretPEM)); err != nil {
		os.Remove(filepath.Join(root, "secrets", host+".params")) // best effort: a failed fill leaves neither file
		return fmt.Errorf("cannot write the secret cache for %s: %w", host, err)
	}
	return nil
}

// lookup runs `bw get item` for the Host with the session key in the
// child's environment. The item's notes hold the private key PEM
// verbatim; the APP_ID and INSTALLATION_ID fields hold the ids.
func (v *Vault) lookup(key, host string) (Secret, error) {
	item := "permint/" + host
	cmd := exec.Command("bw", "get", "item", item)
	cmd.Env = append(os.Environ(), "BW_SESSION="+key)
	out, err := cmd.Output()
	if err != nil {
		return Secret{}, fmt.Errorf("bw lookup %s failed", item)
	}
	// notes are checked first, matching the shell's jq order: a broken
	// item reports "has no notes" before "has unreadable fields"
	var notes struct {
		Notes string `json:"notes"`
	}
	if err := json.Unmarshal(out, &notes); err != nil || notes.Notes == "" {
		return Secret{}, fmt.Errorf("bw item %s has no notes", item)
	}
	var fields struct {
		Fields []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(out, &fields); err != nil {
		return Secret{}, fmt.Errorf("bw item %s has unreadable fields", item)
	}
	ids := map[string]string{}
	for _, f := range fields.Fields {
		ids[f.Name] = f.Value
	}
	for _, id := range []string{"APP_ID", "INSTALLATION_ID"} {
		if ids[id] == "" {
			return Secret{}, fmt.Errorf("bw item %s has no %s field", item, id)
		}
	}
	return Secret{
		PrivateKeyPEM:  notes.Notes,
		AppID:          ids["APP_ID"],
		InstallationID: ids["INSTALLATION_ID"],
	}, nil
}

// readCache loads the Minting secret back from the Cache files.
func readCache(root, host string) (Secret, error) {
	paramsData, err := os.ReadFile(filepath.Join(root, "secrets", host+".params"))
	if err != nil {
		return Secret{}, fmt.Errorf("cannot read the params cache for %s: %w", host, err)
	}
	ids := map[string]string{}
	for _, line := range strings.Split(string(paramsData), "\n") {
		if name, value, found := strings.Cut(line, "="); found && name != "" {
			ids[name] = value
		}
	}
	secretPEM, err := os.ReadFile(filepath.Join(root, "secrets", host+".secret"))
	if err != nil {
		return Secret{}, fmt.Errorf("cannot read the secret cache for %s: %w", host, err)
	}
	for _, id := range []string{"APP_ID", "INSTALLATION_ID"} {
		if ids[id] == "" {
			return Secret{}, fmt.Errorf("cache params for %s have no %s", host, id)
		}
	}
	return Secret{
		PrivateKeyPEM:  string(secretPEM),
		AppID:          ids["APP_ID"],
		InstallationID: ids["INSTALLATION_ID"],
	}, nil
}

// runtimeRoot is $XDG_RUNTIME_DIR/permint, the Cache root.
func runtimeRoot() (string, error) {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		return "", fmt.Errorf("XDG_RUNTIME_DIR is not set")
	}
	return filepath.Join(dir, "permint"), nil
}

// writeCacheFile creates path with data at 0600; the explicit Chmod
// keeps the mode regardless of umask.
func writeCacheFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return os.Chmod(path, 0600)
}
