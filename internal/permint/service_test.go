package permint

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// serveTemp starts an in-process Service on a fresh socket path — no
// spawn — and hands back the path and its log buffer. It waits for the
// bind, so the first dial never races the listener. The listener is
// not stopped: the suite's exit reaps the goroutine, and every test
// gets its own path.
func serveTemp(t *testing.T, repo string) (string, *bytes.Buffer) {
	return serveTempAt(t, filepath.Join(t.TempDir(), grantSockFile), repo)
}

// serveTempAt is serveTemp at an exact socket path — a Session dir's
// Grant for the CLI-level status tests.
func serveTempAt(t *testing.T, sock, repo string) (string, *bytes.Buffer) {
	t.Helper()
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

// STATUS before the first Fetch: Host "-", this pid, no live token,
// zero Mints, no countdown — and answering it minted nothing.
func TestServiceStatusBeforeFetch(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	sock, _ := serveTemp(t, "/tmp/repo") // no Fetch: the repo is never read

	want := fmt.Sprintf("OK - %d 0 0 -\n", os.Getpid())
	if reply := rawFetch(t, sock, "STATUS"); reply != want {
		t.Errorf("STATUS reply = %q, want %q", reply, want)
	}
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want none — STATUS never mints", len(*got))
	}
}

// STATUS after a Fetch: the Host as minted, live 1, one Mint, a
// countdown to the Mint's Expiry — and the reply line never carries
// the token value.
func TestServiceStatusAfterFetch(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, _ := serveTemp(t, repo)

	if _, err := fetchToken(sock); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	rep, err := sendStatus(sock)
	if err != nil {
		t.Fatalf("sendStatus: %v", err)
	}
	if rep.host != "github.com" || !rep.live || rep.mints != 1 || rep.pid != os.Getpid() {
		t.Errorf("status = %+v, want github.com, live, one Mint, this pid", rep)
	}
	if rep.left < 3500 || rep.left > 3600 {
		t.Errorf("status left = %d, want seconds to the hour's Expiry", rep.left)
	}
	reply := rawFetch(t, sock, "STATUS")
	if !strings.HasPrefix(reply, "OK github.com ") || strings.Contains(reply, "lgh-token") {
		t.Errorf("STATUS reply = %q, want the report line and never the token value", reply)
	}
	if len(*got) != 1 {
		t.Errorf("forge requests = %d, want 1 — STATUS never mints", len(*got))
	}
}

// dialGone waits until dialing the socket fails — the listener ended —
// and fails the test if it still answers. The socket file itself may
// outlive the listener: a clean close no longer unlinks the path, so
// the dial is the death signal.
func dialGone(t *testing.T, sock string) {
	t.Helper()
	waitFor(2*time.Second, func() bool {
		conn, err := net.Dial("unix", sock)
		if err == nil {
			conn.Close()
			return false
		}
		return true
	})
	if _, err := net.Dial("unix", sock); err == nil {
		t.Errorf("dial %s succeeded, want the listener ended", sock)
	}
}

// STOP with a live token: `OK stopped`, the revoke DELETE rides to the
// forge with the shipped token as Bearer — the reply landing means
// revoked — and the Service dies: a second Fetch cannot connect.
func TestServiceStopRevokesToken(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, log := serveTemp(t, repo)

	token, err := fetchToken(sock)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if reply := rawFetch(t, sock, "STOP"); reply != "OK stopped\n" {
		t.Errorf("STOP reply = %q, want %q", reply, "OK stopped\n")
	}
	dialGone(t, sock)
	if len(*got) != 2 {
		t.Fatalf("forge requests = %d (%v), want mint + revoke", len(*got), *got)
	}
	revoke := (*got)[1]
	if revoke.method != http.MethodDelete || revoke.path != "/installation/token" {
		t.Errorf("revoke request = %s %s, want DELETE /installation/token", revoke.method, revoke.path)
	}
	if revoke.auth != "Bearer "+token {
		t.Errorf("revoke auth = %q, want the shipped token as Bearer", revoke.auth)
	}
	if log.Len() != 0 {
		t.Errorf("service log = %q, want empty on a clean stop", log.String())
	}
}

// STOP with no live token — no Fetch ever minted: `OK stopped`, no
// forge request at all, and the Service still dies.
func TestServiceStopWithoutToken(t *testing.T) {
	srv, got := mintServer(t, http.StatusCreated, mintBody(time.Now().Add(time.Hour)))
	setForgeBase(t, srv.URL)
	sock, log := serveTemp(t, "/tmp/repo") // no Fetch: the repo is never read

	if reply := rawFetch(t, sock, "STOP"); reply != "OK stopped\n" {
		t.Errorf("STOP reply = %q, want %q", reply, "OK stopped\n")
	}
	dialGone(t, sock)
	if len(*got) != 0 {
		t.Errorf("forge requests = %d, want none — nothing to revoke", len(*got))
	}
	if log.Len() != 0 {
		t.Errorf("service log = %q, want empty", log.String())
	}
}

// A failed revoke still dies: one single-line ERR names the reason, and
// the listener ends anyway — cleanup always completes.
func TestServiceStopFailedRevoke(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 { // the Mint succeeds; the revoke it triggers fails
			return http.StatusCreated, mintSeqBody(1, time.Hour)
		}
		return http.StatusInternalServerError, `{"message":"nope"}`
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, _ := serveTemp(t, repo)

	if _, err := fetchToken(sock); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	reply := rawFetch(t, sock, "STOP")
	if !strings.HasPrefix(reply, "ERR ") || strings.Count(reply, "\n") != 1 {
		t.Errorf("STOP reply = %q, want one single-line ERR", reply)
	}
	dialGone(t, sock)
}

// The SIGTERM funnel: killing the Service runs the same revoke-and-die
// as STOP — the shipped token's DELETE reaches the forge and the
// listener ends. The self-signal also empties the earlier tests'
// leaked in-process Services; the assertion keys on this test's own
// distinct mint.
func TestServiceSigtermRevokes(t *testing.T) {
	var mu sync.Mutex
	var reqs []capturedRequest
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		i := n
		n++
		mu.Unlock()
		status, body := http.StatusNoContent, ""
		if i == 0 { // the first call is this test's Mint; every revoke answers 204
			status, body = http.StatusCreated, mintSeqBody(1, time.Hour)
		}
		mu.Lock()
		reqs = append(reqs, capturedRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	sock, _ := serveTemp(t, repo)

	token, err := fetchToken(sock)
	if err != nil || token != "lgh-token-1" {
		t.Fatalf("fetch = %q, %v; want this test's distinct mint", token, err)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	dialGone(t, sock)
	mu.Lock()
	defer mu.Unlock()
	for _, r := range reqs {
		if r.method == http.MethodDelete && r.auth == "Bearer "+token {
			return // the revoke reached the token, not just the process
		}
	}
	t.Errorf("no DELETE with the shipped token as Bearer among %v", reqs)
}
