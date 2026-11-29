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

// TestMain doubles as the Service-child entry: os.Executable() inside
// a test is this test binary, so a child spawned by session-start would
// re-run the whole suite. The sentinel env — set by tests that spawn,
// inherited by the child — makes the binary run the tool faithfully
// instead; production never sets it. SCM_TOKEN_TEST_FORGE points the
// child's Forge at the test's httptest server, the way setForgeBase
// does for the parent process. After the child branch, a launcher
// following the sandbox contract may have exported PERMINT_GRANT into
// this process; the discovery tests pin the env-unset world, so clear
// it once before the suite runs.
func TestMain(m *testing.M) {
	if os.Getenv("SCM_TOKEN_TEST_CHILD") != "" {
		if url := os.Getenv("SCM_TOKEN_TEST_FORGE"); url != "" {
			mintForge.baseURL = url
		}
		os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
	}
	os.Unsetenv("PERMINT_GRANT")
	os.Exit(m.Run())
}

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

// waitFor polls until check holds or the deadline passes.
func waitFor(deadline time.Duration, check func() bool) {
	dead := time.Now().Add(deadline)
	for time.Now().Before(dead) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// childGone reports a spawned child as gone: no /proc entry, or a
// zombie — the test process never Waits its children, so a dead child
// lingers as Z until the suite exits.
func childGone(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	if i := bytes.LastIndexByte(data, ')'); i >= 0 && i+2 < len(data) {
		return data[i+2] == 'Z'
	}
	return false
}

// fdTarget is where a process's file descriptor points, empty on error.
func fdTarget(pid int, fd string) string {
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd))
	if err != nil {
		return ""
	}
	return target
}

// seqServer is a mint forge that answers call n with fn(n)'s status and
// body, so tests can vary the token, the expiry, or failure per mint.
func seqServer(t *testing.T, fn func(n int) (int, string)) *httptest.Server {
	t.Helper()
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		status, body := fn(n)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// mintSeqBody is call n's mint response: a distinct token and an expiry
// ttl seconds out.
func mintSeqBody(n int, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Truncate(time.Second).UTC()
	return fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`, n, exp.Format(time.RFC3339))
}

// stepClock swaps the now/sleep seams for a clock the test drives: the
// monitor's every sleep records its duration and blocks until the test
// steps, then the clock jumps by exactly that duration — no monitor
// wake ever happens without the test's say-so, so lifecycle states are
// asserted between steps, never raced. A monitor left blocked in a
// sleep at test's end stays parked: the seams are restored, the
// goroutine touches nothing again.
func stepClock(t *testing.T) func() time.Duration {
	t.Helper()
	savedNow, savedSleep := now, sleep
	var mu sync.Mutex
	cur := time.Now()
	now = func() time.Time { mu.Lock(); defer mu.Unlock(); return cur }
	woken := make(chan struct{})
	slept := make(chan time.Duration, 1)
	sleep = func(d time.Duration) {
		slept <- d
		<-woken
	}
	t.Cleanup(func() { now, sleep = savedNow, savedSleep })
	return func() time.Duration {
		d := <-slept
		mu.Lock()
		cur = cur.Add(d)
		mu.Unlock()
		woken <- struct{}{}
		return d
	}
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
// countdown to the idle-kill — 15m by default, distinct from the Mint's
// hour — and the reply line never carries the token value.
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
	if rep.left < 850 || rep.left > 900 {
		t.Errorf("status left = %d, want seconds to the default 15m idle-kill", rep.left)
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

// idleForge is a mint forge that captures every request and mints
// distinct tokens: mint calls get lgh-token-N, the revoke DELETE gets
// 204. The mutex keeps the handler and the assertions off each other.
func idleForge(t *testing.T) (*httptest.Server, *sync.Mutex, *[]capturedRequest) {
	t.Helper()
	var mu sync.Mutex
	var reqs []capturedRequest
	mintN := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, capturedRequest{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization")})
		status, body := http.StatusNoContent, ""
		if r.Method != http.MethodDelete {
			mintN++
			status, body = http.StatusCreated, mintSeqBody(mintN, time.Hour)
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &reqs
}

// forgeReqs snapshots the captured requests.
func forgeReqs(mu *sync.Mutex, reqs *[]capturedRequest) []capturedRequest {
	mu.Lock()
	defer mu.Unlock()
	return append([]capturedRequest(nil), *reqs...)
}

// The idle-kill: PERMINT_IDLE_KILL=1 gives a one-minute idle window;
// no Fetch while it passes and the monitor revokes — the DELETE rides
// to the forge with the shipped token, the in-build meaning of "the
// token 401s" — and STATUS reads no live token. The next Fetch Mints
// fresh with no operator action.
func TestServiceIdleKillThenFreshMint(t *testing.T) {
	srv, reqsMu, reqsPtr := idleForge(t)
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("PERMINT_IDLE_KILL", "1")
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	token, err := fetchToken(sock)
	if err != nil || token != "lgh-token-1" {
		t.Fatalf("fetch = %q, %v; want the first mint", token, err)
	}
	if d := step(); d > time.Minute+2*time.Second || d < time.Minute-2*time.Second {
		t.Errorf("monitor slept %v, want the one-minute idle deadline", d)
	}
	var revoked bool
	waitFor(2*time.Second, func() bool {
		for _, r := range forgeReqs(reqsMu, reqsPtr) {
			if r.method == http.MethodDelete && r.auth == "Bearer "+token {
				revoked = true
			}
		}
		return revoked
	})
	if !revoked {
		t.Fatalf("no revoke DELETE with the shipped token among %v — the idle-kill never fired", forgeReqs(reqsMu, reqsPtr))
	}
	if rep, err := sendStatus(sock); err != nil || rep.live || rep.left != -1 {
		t.Errorf("status after the idle-kill = %+v, %v; want live 0, left -", rep, err)
	}
	if fresh, err := fetchToken(sock); err != nil || fresh != "lgh-token-2" {
		t.Errorf("fetch after the idle-kill = %q, %v; want a fresh mint, no operator action", fresh, err)
	}
	if rep, err := sendStatus(sock); err != nil || rep.mints != 2 {
		t.Errorf("status after the refetch = %+v, %v; want two Mints", rep, err)
	}
	if log.Len() != 0 {
		t.Errorf("service log = %q, want quiet on a clean idle cycle", log.String())
	}
}

// An idle-kill revoke that fails is not silent: the monitor fires the
// idle-kill, the forge 500s the DELETE, one loud line lands in the log
// — the token may still be live at the forge, bounded by its Expiry —
// and the token still leaves memory: STATUS reads no live token.
func TestServiceIdleKillRevokeFailureLogs(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 1 { // the Mint succeeds; the idle-kill revoke it triggers fails
			return http.StatusCreated, mintSeqBody(1, time.Hour)
		}
		return http.StatusInternalServerError, `{"message":"nope"}`
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("PERMINT_IDLE_KILL", "1")
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("fetch = %q, %v; want the mint", token, err)
	}
	step() // the idle deadline: the monitor fires the idle-kill, the revoke 500s
	var logged, dead bool
	var rep statusReport
	var statusErr error
	waitFor(2*time.Second, func() bool {
		logged = strings.Count(log.String(), "token: idle kill — revoke failed") == 1
		rep, statusErr = sendStatus(sock)
		dead = statusErr == nil && !rep.live && rep.left == -1
		return logged && dead
	})
	if !logged {
		t.Errorf("service log = %q, want exactly one idle-kill revoke-failed line", log.String())
	}
	if !dead {
		t.Errorf("status after the failed revoke = %+v, %v; want live 0, left -", rep, statusErr)
	}
}

// Continuous Fetching past Expiry always sees a working token: the
// monitor wakes at Expiry−600s and re-Mints under the mutex — a second
// Mint, a new live token the very next Fetch gets — and the re-Mint
// never resets the idle clock, which keeps counting from the last
// Fetch.
func TestServiceFetchAcrossExpiryRemints(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		// the fake clock mints the Expiry: 700s out, so the re-Mint
		// deadline (−600s) sits 100s ahead of every Mint
		return http.StatusCreated, fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`,
			n, now().Add(700*time.Second).Format(time.RFC3339))
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("PERMINT_IDLE_KILL", "60") // the idle deadline stays far away
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("first fetch = %q, %v; want the first mint", token, err)
	}
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("fetch before Expiry = %q, %v; want the live token", token, err)
	}
	if d := step(); d > 100*time.Second+2*time.Second || d < 100*time.Second-2*time.Second {
		t.Fatalf("monitor slept %v, want the Expiry−600s deadline", d)
	}
	rep, err := sendStatus(sock)
	if err != nil || !rep.live || rep.mints != 2 {
		t.Errorf("status = %+v, %v; want live with two Mints", rep, err)
	}
	// the re-Mint did not reset the idle clock: it still reads from the
	// last Fetch, ~3500s left of the hour — not the full 3600s a
	// reset clock would show
	if err == nil && (rep.left < 3400 || rep.left > 3500) {
		t.Errorf("status left = %d, want the idle clock counting from the last Fetch", rep.left)
	}
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-2" {
		t.Errorf("fetch after the re-Mint = %q, %v; want the fresh token", token, err)
	}
	if strings.Contains(log.String(), "re-mint failed") {
		t.Errorf("service log = %q, want the re-Mints to have ridden the forge", log.String())
	}
}

// A failed re-Mint is loud once and latches: the monitor's wake at
// Expiry−600s Mints, the forge 500s, one line lands in the log and the
// old token keeps serving the next Fetch; stepping onto the idle
// deadline adds no second line — the latch holds, no retry — and the
// idle-kill then revokes the still-live old token.
func TestServiceRemintFailureLatches(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		if n == 2 { // the re-Mint's forge call is the one that fails
			return http.StatusInternalServerError, `{"message":"nope"}`
		}
		// the fake clock mints the Expiry: 700s out, so the re-Mint
		// deadline (−600s) sits 100s ahead of every Mint
		return http.StatusCreated, fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`,
			n, now().Add(700*time.Second).Format(time.RFC3339))
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("PERMINT_IDLE_KILL", "60") // the idle deadline stays far away
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("first fetch = %q, %v; want the first mint", token, err)
	}
	step() // the monitor's wake at Expiry−600s: the Mint 500s, one line, the latch closes
	waitFor(2*time.Second, func() bool {
		return strings.Count(log.String(), "token: re-mint failed — ") == 1
	})
	if n := strings.Count(log.String(), "token: re-mint failed — "); n != 1 {
		t.Errorf("log holds %d re-mint-failed lines, want exactly one:\n%s", n, log.String())
	}
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Errorf("fetch after the failed re-Mint = %q, %v; want the old token still serving", token, err)
	}
	step() // the pre-fetch idle sleep, landing on the deadline it was scheduled for
	step() // the rescheduled sleep onto the idle deadline: no retry, the latch holds
	if n := strings.Count(log.String(), "token: re-mint failed — "); n != 1 {
		t.Errorf("log holds %d re-mint-failed lines after the idle steps, want still one:\n%s", n, log.String())
	}
	var rep statusReport
	var err error
	waitFor(2*time.Second, func() bool {
		rep, err = sendStatus(sock)
		return err == nil && !rep.live
	})
	if err != nil || rep.live || rep.mints != 1 {
		t.Errorf("status after the idle steps = %+v, %v; want the idle-kill done on the one Mint, no retry", rep, err)
	}
}

// The mint cap: PERMINT_MINT_CAP=1 — the first Fetch Mints, a Fetch the
// live token satisfies still works at the cap, the monitor's own
// re-Mint is refused with one log line and keeps serving the old token,
// and after the idle-kill the next Mint-needing Fetch fails with one
// loud line, non-zero exit.
func TestServiceMintCap(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		return http.StatusCreated, fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`,
			n, now().Add(700*time.Second).Format(time.RFC3339))
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", fakeSessionKey)
	t.Setenv("PERMINT_MINT_CAP", "1")
	t.Setenv("PERMINT_IDLE_KILL", "60")
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("first fetch = %q, %v; want the one Mint the cap allows", token, err)
	}
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("fetch at the cap = %q, %v; want the live token, never a refusal", token, err)
	}
	step() // the monitor's re-Mint wake: refused at the cap, old token keeps serving
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Errorf("fetch after the refused re-Mint = %q, %v; want the old token still serving", token, err)
	}
	if rep, err := sendStatus(sock); err != nil || !rep.live || rep.mints != 1 {
		t.Errorf("status = %+v, %v; want the live first Mint, no second", rep, err)
	}
	if n := strings.Count(log.String(), "re-Mint refused"); n != 1 {
		t.Errorf("log holds %d re-Mint-refused lines, want exactly one:\n%s", n, log.String())
	}
	// sleep is not interruptible: the pre-fetch idle sleep lands on the
	// deadline it was scheduled for, and the monitor's re-check then
	// reschedules once onto the fetch-reset deadline
	step() // the pre-fetch idle sleep, landing on its scheduled deadline
	step() // the rescheduled sleep onto the fetch-reset deadline: the token dies, and the cap is all that is left
	var gone bool
	waitFor(2*time.Second, func() bool {
		rep, err := sendStatus(sock)
		gone = err == nil && !rep.live
		return gone
	})
	if !gone {
		t.Fatalf("token still live after the idle step")
	}
	reply := rawFetch(t, sock, "FETCH")
	if !strings.HasPrefix(reply, "ERR ") || strings.Count(reply, "\n") != 1 {
		t.Errorf("capped FETCH reply = %q, want one single-line ERR", reply)
	}
	if n := strings.Count(log.String(), "token: mint failed — mint cap 1 reached"); n != 1 {
		t.Errorf("log holds %d capped-fetch lines, want exactly one:\n%s", n, log.String())
	}
	t.Setenv("PERMINT_GRANT", sock)
	code, stdout, stderr := runCLI(t, "token")
	assertOneLine(t, code, 1, stdout, stderr, "token: fetch — mint cap 1 reached — no more Mints this Session")
}

// The lifecycle env vars: unset or empty takes the defaults, a good
// value takes effect, garbage logs one line and falls back — never a
// crash, never silent.
func TestLifecycleEnvParsing(t *testing.T) {
	var buf bytes.Buffer
	t.Setenv("PERMINT_IDLE_KILL", "")
	t.Setenv("PERMINT_MINT_CAP", "")
	if got := loadIdleKill(&buf); got != 15*time.Minute {
		t.Errorf("idle = %v, want the default 15m", got)
	}
	if got := loadMintCap(&buf); got != 50 {
		t.Errorf("cap = %d, want the default 50", got)
	}
	t.Setenv("PERMINT_IDLE_KILL", "2")
	t.Setenv("PERMINT_MINT_CAP", "7")
	if got := loadIdleKill(&buf); got != 2*time.Minute {
		t.Errorf("idle = %v, want the 2m from PERMINT_IDLE_KILL", got)
	}
	if got := loadMintCap(&buf); got != 7 {
		t.Errorf("cap = %d, want the 7 from PERMINT_MINT_CAP", got)
	}
	t.Setenv("PERMINT_IDLE_KILL", "soon")
	t.Setenv("PERMINT_MINT_CAP", "-3")
	if got := loadIdleKill(&buf); got != 15*time.Minute {
		t.Errorf("idle = %v, want the default after garbage", got)
	}
	if got := loadMintCap(&buf); got != 50 {
		t.Errorf("cap = %d, want the default after garbage", got)
	}
	if n := strings.Count(buf.String(), "\n"); n != 2 {
		t.Errorf("garbage logged %d lines (%q), want one per var", n, buf.String())
	}
}

// The Cache window: with a one-minute window the monitor wakes at the
// window end and unlinks the Cache (never a bw call); the live token
// keeps serving Fetches to its Expiry, a Fetch past the Expiry answers
// the one-line fix and exits 1, and after the Cache is re-warmed the
// next Fetch Mints fresh and the Session continues.
func TestServiceCacheWindowUnlinkThenFixLine(t *testing.T) {
	srv := seqServer(t, func(n int) (int, string) {
		// the fake clock mints the Expiry: 700s out, so the re-Mint
		// deadline (−600s) sits 100s ahead of every Mint
		return http.StatusCreated, fmt.Sprintf(`{"token":"lgh-token-%d","expires_at":%q}`,
			n, now().Add(700*time.Second).Format(time.RFC3339))
	})
	setForgeBase(t, srv.URL)
	repo := fixtureRepo(t, "token source: permint", "https://github.com/o/r.git")
	callLog, rt := fakeBW(t, mintItem(t))
	t.Setenv("BW_SESSION", "") // keyless the whole test: no bw call can ever happen
	t.Setenv("PERMINT_CACHE_WINDOW", "1")
	t.Setenv("PERMINT_IDLE_KILL", "60") // the idle deadline stays far away
	step := stepClock(t)
	sock, log := serveTemp(t, repo)

	// writeCache warms the cache; the fake PEM it writes cannot mint,
	// so the secret file is rewritten with a real key
	warmCache := func() {
		writeCache(t, rt, "github.com")
		path := cachePath(rt, "github.com.secret")
		if err := os.WriteFile(path, []byte(mintKeyPEM(t)), 0o600); err != nil {
			t.Fatal(err)
		}
		// the fake clock may sit far ahead of the wall clock: stamp the
		// mtime with the fake now, so the window reads fresh
		if err := os.Chtimes(path, now(), now()); err != nil {
			t.Fatal(err)
		}
	}
	warmCache()
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Fatalf("first fetch = %q, %v; want the mint over the warm cache", token, err)
	}
	if calls := bwCalls(t, callLog); len(calls) != 0 {
		t.Errorf("bw calls = %v, want none — the Service never runs bw", calls)
	}
	// the window end is the monitor's earliest deadline: the Cache is
	// unlinked while the Session lives
	step()
	var gone bool
	waitFor(2*time.Second, func() bool {
		_, err := os.Stat(cachePath(rt, "github.com.secret"))
		gone = err != nil
		return gone
	})
	if !gone {
		t.Fatalf("cache secret still present after the window step")
	}
	if _, err := os.Stat(cachePath(rt, "github.com.params")); !os.IsNotExist(err) {
		t.Errorf("cache params still present after the window step: %v", err)
	}
	// between the window end and the Expiry the live token keeps
	// serving: same token, no new forge call
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Errorf("fetch after the window end = %q, %v; want the live token", token, err)
	}
	// the re-Mint deadline: it fails on the cold cache — one line — and
	// the old token keeps serving
	step()
	var remintFailedLogged bool
	waitFor(2*time.Second, func() bool {
		remintFailedLogged = strings.Contains(log.String(), "token: re-mint failed")
		return remintFailedLogged
	})
	if !remintFailedLogged {
		t.Errorf("service log = %q, want the failed re-Mint line", log.String())
	}
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-1" {
		t.Errorf("fetch after the failed re-Mint = %q, %v; want the old token still serving", token, err)
	}
	// the monitor parks on the idle deadline; the step carries the clock
	// past the Expiry (the re-check reschedules, no revoke fires)
	step()
	if reply := rawFetch(t, sock, "FETCH"); reply != "ERR Bitwarden cache expired — run permint login\n" {
		t.Errorf("fetch past the Expiry = %q, want the one-line fix", reply)
	}
	if calls := bwCalls(t, callLog); len(calls) != 0 {
		t.Errorf("bw calls = %v, want none across every phase", calls)
	}
	t.Setenv("PERMINT_GRANT", sock)
	code, stdout, stderr := runCLI(t, "token")
	assertOneLine(t, code, 1, stdout, stderr, "token: fetch — Bitwarden cache expired — run permint login")
	// re-warm the Cache: the next Fetch Mints fresh and the Session continues
	warmCache()
	if token, err := fetchToken(sock); err != nil || token != "lgh-token-2" {
		t.Errorf("fetch after the re-warm = %q, %v; want the fresh mint", token, err)
	}
	if rep, err := sendStatus(sock); err != nil || !rep.live || rep.mints != 2 {
		t.Errorf("status = %+v, %v; want live with two Mints", rep, err)
	}
	if calls := bwCalls(t, callLog); len(calls) != 0 {
		t.Errorf("bw calls = %v, want none even after the re-warm", calls)
	}
}
