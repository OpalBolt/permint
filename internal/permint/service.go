package permint

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The Service's three files inside the Session dir. The Grant is the
// socket, so no token ever lands on disk.
const (
	grantSockFile  = "grant.sock"
	servicePidFile = "service.pid"
	serviceLogFile = "service.log"
)

// grantSocket is the Grant in v2: the Service socket path inside the
// Session dir. The pid is already guarded.
func grantSocket(pid string) string {
	return filepath.Join(sessionDir(pid), grantSockFile)
}

// Time seams: the monitor reads the clock and sleeps through these
// package vars so tests jump the clock instead of waiting.
var (
	now   = time.Now
	sleep = time.Sleep
)

const (
	// remintMargin is how long before Expiry the monitor re-Mints — the
	// v1 Refresher's 600s lead, carried over.
	remintMargin = 600 * time.Second
	// wakeFloor keeps a deadline already due waking on the next wake
	// instead of spinning.
	wakeFloor = time.Second
	// idleKillDefault and mintCapDefault hold when the launch environment
	// sets nothing, or garbage.
	idleKillDefault = 15 * time.Minute
	mintCapDefault  = 50
)

// service is the Service state: the repo it re-derives Host and Repo
// scope from at Fetch time, the log its mint failures go to, its own
// listener, and the one live Session token, held only in memory.
type service struct {
	repo   string
	log    io.Writer
	ln     net.Listener // STOP closes it to end the accept loop
	mu     sync.Mutex
	host   string    // the Mint's own Host — the revoke must follow the token, not a remote that changed later
	token  string    // empty until the first Fetch Mints
	expiry time.Time // the live token's Expiry — the monitor re-Mints remintMargin before it
	mints  int       // this Service's Mint count — status reports it
	// the lifecycle: every Fetch resets lastFetch, the monitor revokes
	// at lastFetch+idleKill and re-Mints at expiry−remintMargin
	idleKill     time.Duration
	mintCap      int
	lastFetch    time.Time
	remintFailed bool // a failed or refused re-Mint waits for the next Fetch's fresh Mint
	wake         chan struct{}
}

// fetch answers a Fetch: the live token when the Service holds one;
// otherwise one Mint through the Forge — Host and Repo scope re-derived
// from the repo, so a remote that changed mid-session is honoured. The
// mutex makes a concurrent second Fetch wait and reuse the same Mint.
// Every Fetch resets the idle clock — the live-token fast path
// included; STATUS and STOP never do.
func (s *service) fetch() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastFetch = now()
	select { // ping the monitor: a Fetch set a new idle deadline
	case s.wake <- struct{}{}:
	default:
	}
	if s.token != "" && s.expiry.After(now()) {
		return s.token, nil // the live token serves only TO its Expiry
	}
	// the cap bounds every Mint; a Fetch a live token already
	// satisfies never reaches it
	if s.mints >= s.mintCap {
		return "", fmt.Errorf("mint cap %d reached — no more Mints this Session", s.mintCap)
	}
	host, slug, err := hostAndSlugFromRepo(s.repo)
	if err != nil {
		return "", err
	}
	token, expiry, err := mintForge.Mint(context.Background(), host, slug)
	if err != nil {
		if errors.Is(err, errKeylessCold) {
			err = errors.New("Bitwarden cache expired — run permint login")
		}
		return "", err
	}
	s.host, s.token, s.expiry = host, token, expiry
	s.mints++
	s.remintFailed = false // the fresh Mint schedules a fresh re-Mint
	return s.token, nil
}

// status answers STATUS: the Host as minted ("-" before the first
// Mint), this pid at reply time, live 1/0, the Mint count, and seconds
// to the idle-kill ("-" with no live token). The mutex makes a status
// racing a Mint wait and report the post-Mint truth. Never the token
// value.
func (s *service) status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := s.host
	if host == "" {
		host = "-"
	}
	live, left := "0", "-"
	if s.token != "" {
		live = "1"
		remaining := s.lastFetch.Add(s.idleKill).Unix() - now().Unix()
		if remaining < 0 {
			remaining = 0 // past the deadline reads zero, as the minute floor does on stdout
		}
		left = strconv.FormatInt(remaining, 10)
	}
	return fmt.Sprintf("%s %d %s %d %s", host, os.Getpid(), live, s.mints, left)
}

// revokeIfLive revokes the one live token and clears it: an
// already-shipped copy of that Mint dies with the Service. Nothing to
// revoke when no Fetch ever minted. The mutex keeps a racing STOP and
// SIGTERM to exactly one revoke.
func (s *service) revokeIfLive() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		return nil
	}
	err := mintForge.Revoke(context.Background(), s.host, s.token)
	s.host, s.token = "", ""
	return err
}

// remint replaces the live token before its Expiry — the v1 Refresher's
// job, absorbed into the monitor. The cap bounds it like a Fetch; a
// refusal or a failed Mint keeps the old token serving TO its Expiry,
// logs the one
// line, and is not retried: the next Fetch after the idle-kill mints
// fresh. A re-Mint never resets the idle clock — only a Fetch does.
func (s *service) remint() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		return // a racing STOP already revoked: mint nothing into a dying Service
	}
	if s.mints >= s.mintCap {
		s.remintFailed = true
		fmt.Fprintf(s.log, "token: mint cap %d reached — re-Mint refused, the old token keeps serving\n", s.mintCap)
		return
	}
	host, slug, err := hostAndSlugFromRepo(s.repo)
	if err != nil {
		s.remintFailed = true
		fmt.Fprintf(s.log, "token: re-mint failed — %s\n", err)
		return
	}
	token, expiry, err := mintForge.Mint(context.Background(), host, slug)
	if err != nil {
		s.remintFailed = true
		fmt.Fprintf(s.log, "token: re-mint failed — %s\n", err)
		return
	}
	s.host, s.token, s.expiry = host, token, expiry
	s.mints++
	s.remintFailed = false
}

// cacheDeadline is the monitor's third deadline: when the Cache
// window ends for the live token's Host — the Cache file's mtime plus
// the window. A missing secret file contributes no deadline. os.Stat
// is cheap and stated under the lock; no git or bw exec in the loop.
func (s *service) cacheDeadline() (time.Time, bool) {
	if s.host == "" {
		return time.Time{}, false
	}
	root, err := runtimeRoot()
	if err != nil {
		return time.Time{}, false
	}
	fi, err := os.Stat(filepath.Join(root, "secrets", s.host+".secret"))
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}, false
	}
	return fi.ModTime().Add(loadCacheWindow()), true
}

// dropCache is the monitor's Cache-window fire: unlink only, no
// Bitwarden call — the live token keeps serving, and the re-Mint
// fails at its own time.
func (s *service) dropCache() {
	s.mu.Lock()
	host := s.host
	s.mu.Unlock()
	if host == "" {
		return
	}
	if root, err := runtimeRoot(); err == nil {
		removeCache(root, host)
	}
}

// monitor owns the live token's clock: it wakes at the earliest of the
// idle deadline, the re-Mint deadline and the Cache-window end and
// runs that one action;
// once the idle-kill has fired there is no deadline, and it parks
// until the next Fetch pings. A Fetch mid-sleep moves the idle
// deadline, so the action re-checks both deadlines after the wake and
// falls through otherwise. The now/sleep seams keep tests off the real
// clock; with sleep jumping the clock forward, every iteration moves
// it — the monitor never spins.
func (s *service) monitor() {
	for {
		s.mu.Lock()
		if s.token == "" {
			s.mu.Unlock()
			<-s.wake // no deadline without a live token
			continue
		}
		idle, cache, at := true, false, s.lastFetch.Add(s.idleKill)
		if !s.remintFailed {
			if remintAt := s.expiry.Add(-remintMargin); remintAt.Before(at) {
				idle, cache, at = false, false, remintAt
			}
		}
		if cacheAt, ok := s.cacheDeadline(); ok && cacheAt.Before(at) {
			idle, cache, at = false, true, cacheAt
		}
		delay := at.Sub(now())
		if delay < wakeFloor {
			delay = wakeFloor
		}
		s.mu.Unlock()
		sleep(delay)
		s.mu.Lock()
		idleDue := s.token != "" && !s.lastFetch.Add(s.idleKill).After(now())
		remintDue := s.token != "" && !s.remintFailed && !s.expiry.Add(-remintMargin).After(now())
		cacheDue := false
		if cacheAt, ok := s.cacheDeadline(); ok {
			cacheDue = !cacheAt.After(now())
		}
		s.mu.Unlock()
		// the earlier deadline was the one slept for; the re-check keeps
		// a Fetch that moved the idle deadline from firing it early, and
		// revokeIfIdle re-verifies under its own lock
		if idle && idleDue {
			s.revokeIfIdle()
		} else if !idle && !cache && remintDue {
			s.remint()
		} else if !idle && cache && cacheDue {
			s.dropCache()
		}
	}
}

// revokeIfIdle is the monitor's idle-kill fire: it re-verifies the
// deadline under the revoke's own lock, so a Fetch that reset the clock
// between the monitor's wake and the fire never revokes a fresh token.
func (s *service) revokeIfIdle() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" || now().Before(s.lastFetch.Add(s.idleKill)) {
		return
	}
	err := mintForge.Revoke(context.Background(), s.host, s.token)
	s.host, s.token = "", ""
	if err != nil {
		// the token may still be live at the forge, bounded by its Expiry
		fmt.Fprintf(s.log, "token: idle kill — revoke failed, the token may still be live until its Expiry — %s\n", err)
	}
}

// handle answers one connection: one verb line in, one reply line out.
// The switch is where later slices add verbs (03: status).
func (s *service) handle(conn net.Conn) {
	defer conn.Close()
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return // the client hung up before the verb: nothing to answer
	}
	verb := strings.TrimSpace(line)
	switch verb {
	case "FETCH":
		token, err := s.fetch()
		if err != nil {
			// one loud line for a Mint or vault failure; stderr is
			// service.log for a spawned Service
			fmt.Fprintf(s.log, "token: mint failed — %s\n", err)
		}
		s.reply(conn, token, err)
	case "STOP":
		// the reply lands after the revoke: OK means revoked, dying.
		// A failed revoke still dies — cleanup always completes.
		err := s.revokeIfLive()
		s.reply(conn, "stopped", err)
		_ = s.ln.Close()
	case "STATUS":
		s.reply(conn, s.status(), nil)
	default:
		s.reply(conn, "", fmt.Errorf("unknown verb %q", verb))
	}
}

// reply writes the one protocol line — `OK <token>` or `ERR <why>`; no
// newline ever rides inside an ERR reply.
func (s *service) reply(conn net.Conn, token string, err error) {
	if err != nil {
		fmt.Fprintf(conn, "ERR %s\n", oneLine(err.Error()))
		return
	}
	fmt.Fprintf(conn, "OK %s\n", token)
}

// oneLine flattens an error into a single protocol line: no newline
// ever rides inside an ERR reply.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// serveSocket listens on a unix socket path — the Session's Grant, or
// any path a test passes — and answers Fetches until the listener
// fails. The socket file is removed first so a stale file from a
// crashed Service cannot fail the bind; the socket is 0600, like every
// file the Session holds.
func serveSocket(sock, repo string, log io.Writer) error {
	if err := os.Remove(sock); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chmod(sock, 0o600); err != nil {
		return err
	}
	// the old Service's clean close must not unlink the path a new
	// Service just bound (the restart guard races the new bind); every
	// consumer removes the stale file itself — the bind above,
	// session-stop's RemoveAll, the tests' cleanup
	if u, ok := ln.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false)
	}
	// the lifecycle knobs come from the Service's own environment,
	// read once at startup; garbage logs one line and takes the default
	s := &service{
		repo:     repo,
		log:      log,
		ln:       ln,
		wake:     make(chan struct{}, 1),
		idleKill: loadIdleKill(log),
		mintCap:  loadMintCap(log),
	}
	go s.monitor()
	// the SIGTERM funnel: every clean death of the Service runs the
	// same revoke-and-die as STOP — session-stop's fallback kill, the
	// restart guard, the idle kill. A SIGKILL can revoke
	// nothing, as in any process death.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM)
	defer signal.Stop(sigs)
	go func() {
		<-sigs // the funnel fires once, on SIGTERM
		if err := s.revokeIfLive(); err != nil {
			fmt.Fprintf(log, "token: session-stop — revoke failed, the Service dies anyway — %s\n", err)
		}
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil // STOP or SIGTERM ended the loop: a clean death, exit 0
			}
			return err
		}
		go s.handle(conn)
	}
}

// fetchToken is the client half of the protocol: dial the Grant, send
// one FETCH line, read one line back. `OK <token>` yields the token;
// an ERR reply or a bad line is the error the Service named.
func fetchToken(grant string) (string, error) {
	conn, err := net.Dial("unix", grant)
	if err != nil {
		return "", fmt.Errorf("cannot connect to %s: %w", grant, err)
	}
	defer conn.Close()
	// a hung Service must not hang the Fetch; a mint can take a while,
	// so the deadline is generous
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.WriteString(conn, "FETCH\n"); err != nil {
		return "", fmt.Errorf("cannot send the Fetch to %s: %w", grant, err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("cannot read the reply from %s: %w", grant, err)
	}
	verb, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
	switch verb {
	case "OK":
		return rest, nil
	case "ERR":
		return "", errors.New(rest)
	default:
		return "", fmt.Errorf("bad reply from %s: %q", grant, line)
	}
}

// statusReport is the parsed STATUS reply: the Host as minted, the
// Service's pid, whether a token is live, the Mint count, and seconds
// to Expiry (-1 with no live token). No token value ever rides in it.
type statusReport struct {
	host  string
	pid   int
	live  bool
	mints int
	left  int
}

// statusDialError marks the STATUS client's failure to reach the socket
// — the Grant missing or its Service dead — so status can answer with
// the sandbox contract's own loud line instead of the raw dial reason.
type statusDialError struct{ err error }

func (e statusDialError) Error() string { return e.err.Error() }
func (e statusDialError) Unwrap() error { return e.err }

// sendStatus is the client half of the STATUS verb: dial the Grant,
// send one STATUS line, read one line back — `OK <host> <pid> <live>
// <mints> <left>`. A dial failure comes back as a statusDialError; an
// ERR reply or a bad line is the error the Service named.
func sendStatus(grant string) (statusReport, error) {
	conn, err := net.Dial("unix", grant)
	if err != nil {
		return statusReport{}, statusDialError{fmt.Errorf("cannot connect to %s: %w", grant, err)}
	}
	defer conn.Close()
	// a hung Service must not hang the status; a status reads memory only
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "STATUS\n"); err != nil {
		return statusReport{}, fmt.Errorf("cannot send the status to %s: %w", grant, err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return statusReport{}, fmt.Errorf("cannot read the reply from %s: %w", grant, err)
	}
	verb, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
	if verb != "OK" {
		if verb == "ERR" {
			return statusReport{}, errors.New(rest)
		}
		return statusReport{}, fmt.Errorf("bad reply from %s: %q", grant, line)
	}
	bad := func() (statusReport, error) {
		return statusReport{}, fmt.Errorf("bad status reply from %s: %q", grant, line)
	}
	fields := strings.Fields(rest)
	if len(fields) != 5 {
		return bad()
	}
	rep := statusReport{host: fields[0]}
	if rep.pid, err = strconv.Atoi(fields[1]); err != nil {
		return bad()
	}
	rep.live = fields[2] == "1"
	if rep.mints, err = strconv.Atoi(fields[3]); err != nil {
		return bad()
	}
	if fields[4] == "-" {
		rep.left = -1
	} else if rep.left, err = strconv.Atoi(fields[4]); err != nil {
		return bad()
	}
	return rep, nil
}

// stopReplyError is the Service's own ERR reply to a STOP — the revoke
// failed on the Service side, and session-stop says so in one line. Any
// other STOP failure (dead socket, hung Service) stays silent and falls
// through to the SIGTERM fallback.
type stopReplyError struct{ err error }

func (e stopReplyError) Error() string { return e.err.Error() }

// sendStop is the client half of the STOP verb: dial the Grant, send
// one STOP line, read one line back. `OK stopped` is nil; the Service's
// ERR reply comes back as a stopReplyError; a dial or read failure — a
// crashed or hung Service — is a plain error.
func sendStop(grant string) error {
	conn, err := net.Dial("unix", grant)
	if err != nil {
		return fmt.Errorf("cannot connect to %s: %w", grant, err)
	}
	defer conn.Close()
	// a hung forge must not hang the launch's cleanup: the deadline
	// bounds this wait, the fallback kill finishes the Service
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "STOP\n"); err != nil {
		return fmt.Errorf("cannot send the stop to %s: %w", grant, err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return fmt.Errorf("cannot read the reply from %s: %w", grant, err)
	}
	verb, rest, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
	switch verb {
	case "OK":
		return nil
	case "ERR":
		return stopReplyError{errors.New(rest)}
	default:
		return fmt.Errorf("bad reply from %s: %q", grant, line)
	}
}

// loadIdleKill reads PERMINT_IDLE_KILL — idle minutes, default 15. An
// unparsable or non-positive value logs one line and falls back to the
// default; an empty value reads as unset, as everywhere here.
func loadIdleKill(log io.Writer) time.Duration {
	if v := os.Getenv("PERMINT_IDLE_KILL"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Minute
		}
		fmt.Fprintf(log, "token: PERMINT_IDLE_KILL=%q is not minutes — using the default 15\n", v)
	}
	return idleKillDefault
}

// loadMintCap reads PERMINT_MINT_CAP — default 50. An unparsable or
// non-positive value logs one line and falls back to the default.
func loadMintCap(log io.Writer) int {
	if v := os.Getenv("PERMINT_MINT_CAP"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
		fmt.Fprintf(log, "token: PERMINT_MINT_CAP=%q is not a count — using the default %d\n", v, mintCapDefault)
	}
	return mintCapDefault
}

// pidAlive is the signal-0 probe: only a live pid answers nil.
func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// readPid reads one plain-integer pid from a pid file.
func readPid(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(data)))
}

// servicePid reads the Service's recorded pid: ok when it names a live
// process this process may signal.
func servicePid(pid string) (child int, ok bool) {
	child, err := readPid(filepath.Join(sessionDir(pid), servicePidFile))
	if err != nil || child <= 1 || child == os.Getpid() {
		return 0, false
	}
	return child, pidAlive(child)
}

// pidGone reports the pid as dead beyond rescue: no /proc entry, or a
// zombie — dead, awaiting reaping. A zombie still answers pidAlive's
// kill-0, but it can serve nothing and revoke nothing, so the stop
// treats it as gone. Linux-only, like the sandbox itself; without
// /proc this reads as gone and the stop just cleans up.
func pidGone(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	if i := bytes.LastIndexByte(data, ')'); i >= 0 && i+2 < len(data) {
		return data[i+2] == 'Z'
	}
	return false
}

// serviceStart spawns the Service as a detached child: a live Service
// from an earlier session-start on the same pid
// is killed first — the v1 restart guard — then the child runs on its
// own session (Setsid), stdin from the null device, stdout and stderr
// appended to the service log; its pid lands in the pid file at 0600,
// written by this process. The child removes the stale socket file
// before its bind, so a crashed Service's socket cannot fail it.
func serviceStart(pid, repo string) error {
	dir := sessionDir(pid)
	if old, err := readPid(filepath.Join(dir, servicePidFile)); err == nil &&
		old > 1 && old != os.Getpid() && pidAlive(old) {
		_ = syscall.Kill(old, syscall.SIGTERM) // best effort — the new spawn proceeds either way
	}
	logFile, err := os.OpenFile(filepath.Join(dir, serviceLogFile),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "_service", pid, repo)
	// the child never holds the key (ADR 0003): one filter, everything
	// else is inherited
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "BW_SESSION=") {
			env = append(env, e)
		}
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} // own session: outlives the launcher, off the TTY
	// cmd.Stdin stays nil: os/exec reads /dev/null for the child.
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		return err
	}
	child := cmd.Process.Pid
	_ = cmd.Process.Release() // nobody Waits the Service; it outlives session-start
	return writeCacheFile(filepath.Join(dir, servicePidFile), []byte(strconv.Itoa(child)+"\n"))
}
