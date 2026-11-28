package permint

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// serveTemp starts an in-process Service on a fresh socket path — no
// spawn — and hands back the path and its log buffer. It waits for the
// bind, so the first dial never races the listener. The listener is
// not stopped: the suite's exit reaps the goroutine, and every test
// gets its own path.
func serveTemp(t *testing.T, repo string) (string, *bytes.Buffer) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), grantSockFile)
	buf := &bytes.Buffer{}
	go func() { _ = serveSocket(sock, repo, buf) }()
	waitFor(2*time.Second, func() bool { _, err := os.Stat(sock); return err == nil })
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("service never bound %s: %v", sock, err)
	}
	t.Cleanup(func() { os.Remove(sock) })
	return sock, buf
}

// rawFetch drives the protocol one line down and returns the one reply
// line, verbatim — the tests want the ERR lines, not fetchToken's
// rendering of them.
func rawFetch(t *testing.T, sock, send string) string {
	t.Helper()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatalf("dial %s: %v", sock, err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintf(conn, "%s\n", send); err != nil {
		t.Fatalf("send %q: %v", send, err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("read after %q: %v", send, err)
	}
	return line
}

// The _service command's own pid guard, one line, exit 0 — the v1
// _refresher shape.
func TestServiceCommandPidGuard(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	code, stdout, stderr := runCLI(t, "_service", "4242x", "/tmp/repo")
	assertOneLine(t, code, 0, stdout, stderr, "token: _service — pid 4242x is not a pid")
}

// The protocol is one verb and one line: FETCH answers `OK <token>`;
// anything else answers one ERR line. A Fetch rides to the Forge the
// first time only — the token is cached in memory, so the second Fetch
// never mints, never unlocks.
func TestServiceFetchProtocol(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, _ := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, log := serveTemp(t, repo)

	if reply := rawFetch(t, sock, "FETCH"); reply != "OK lgh-token\n" {
		t.Errorf("FETCH reply = %q, want %q", reply, "OK lgh-token\n")
	}
	if reply := rawFetch(t, sock, "PING"); !strings.HasPrefix(reply, "ERR ") {
		t.Errorf("PING reply = %q, want an ERR line", reply)
	}
	if reply := rawFetch(t, sock, ""); !strings.HasPrefix(reply, "ERR ") {
		t.Errorf("empty-verb reply = %q, want an ERR line", reply)
	}
	token, err := fetchToken(sock)
	if err != nil || token != "lgh-token" {
		t.Errorf("fetchToken = %q, %v; want the minted token", token, err)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1 — Mint exactly once", len(*got))
	}
	if calls := bwCalls(t, callLog); len(calls) != 1 || calls[0] != "get item permint/github.com" {
		t.Errorf("bw calls = %v, want exactly one lookup", calls)
	}
	if log.Len() != 0 {
		t.Errorf("service log = %q, want empty on a clean fetch", log.String())
	}
}

// Concurrent Fetches wait on the one Mint: every client gets the same
// token, and the Forge saw exactly one request.
func TestServiceFetchMintsOnceUnderLoad(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, _ := serveTemp(t, repo)

	const clients = 4
	tokens := make([]string, clients)
	errs := make([]error, clients)
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tokens[i], errs[i] = fetchToken(sock)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
		if tokens[i] != "lgh-token" {
			t.Errorf("client %d token = %q, want the one minted token", i, tokens[i])
		}
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1 across %d concurrent Fetches", len(*got), clients)
	}
}

// A Mint failure answers one ERR line, logs one loud line, and the next
// Fetch retries the Mint: nothing is cached until a mint succeeds.
func TestServiceFetchMintFailureRetries(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 {
			return http.StatusInternalServerError, `{"message":"nope"}`
		}
		return http.StatusCreated, mintSeqBody(n, time.Hour)
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, log := serveTemp(t, repo)

	reply := rawFetch(t, sock, "FETCH")
	if !strings.HasPrefix(reply, "ERR ") || strings.Count(reply, "\n") != 1 {
		t.Errorf("failed FETCH reply = %q, want one single-line ERR", reply)
	}
	if n := strings.Count(log.String(), "token: mint failed — "); n != 1 {
		t.Errorf("service log holds %d mint-failed lines, want one:\n%s", n, log.String())
	}
	// the retry wins: nothing is cached until a mint succeeds
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-2" {
		t.Errorf("fetchToken after the failure = %q, %v; want the retry's minted token", token, err)
	}
	if reply := rawFetch(t, sock, "FETCH"); reply != "OK lgh-token-2\n" {
		t.Errorf("repeat FETCH reply = %q, want the cached token", reply)
	}
	if n := strings.Count(log.String(), "token: mint failed — "); n != 1 {
		t.Errorf("service log holds %d mint-failed lines after the retry, want one:\n%s", n, log.String())
	}
}
