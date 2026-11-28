package permint

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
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

// service is the Service state: the repo it re-derives Host and Repo
// scope from at Fetch time, the log its mint failures go to, and the
// one live Session token, held only in memory.
type service struct {
	repo  string
	log   io.Writer
	mu    sync.Mutex
	token string // empty until the first Fetch Mints
}

// fetch answers a Fetch: the live token when the Service holds one;
// otherwise one Mint through the Forge — Host and Repo scope re-derived
// from the repo, so a remote that changed mid-session is honoured, as
// the Refresher's wake did. The mutex makes a concurrent second Fetch
// wait and reuse the same Mint: Mint exactly once per Service.
func (s *service) fetch() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" {
		return s.token, nil
	}
	host, slug, err := hostAndSlugFromRepo(s.repo)
	if err != nil {
		return "", err
	}
	token, _, err := mintForge.Mint(context.Background(), host, slug)
	if err != nil {
		return "", err
	}
	s.token = token
	return s.token, nil
}

// handle answers one connection: one verb line in, one reply line out.
// The switch is where later slices add verbs (02: stop, 03: status).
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
	s := &service{repo: repo, log: log}
	for {
		conn, err := ln.Accept()
		if err != nil {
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

// serviceStart spawns the Service as a detached child, refresherStart's
// shape: a live Service from an earlier session-start on the same pid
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
