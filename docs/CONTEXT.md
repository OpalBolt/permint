# permint

permint mints one short-lived, scoped GitHub credential for a sandboxed
coding agent, keeps it fresh while the session runs, and revokes it when
the session ends. This is the shared language for the Go rewrite of
`token.sh`.

## Language

**Gate**:
The check of the `token source:` line in `.scratch/projectinfo.md`. Only
the word `permint` opens it. A missing file, `none`, `TODO(owner)`, or
any other value closes it. A closed gate never touches Bitwarden.
_Avoid_: auth check, permission check

**Host**:
The hostname parsed from a repo's origin remote, in URL and scp form.
Only `github.com` maps to a Forge in v1.
_Avoid_: remote, forge, origin

**Forge**:
An SCM implementation that can Mint and Revoke a session token. GitHub
is the only one in v1. GitLab and Forgejo are later design rounds.
_Avoid_: Recipe, provider, SCM

**Mint**:
The exchange of the Minting secret for a fresh session token.
_Avoid_: generate, issue, create

**Minting secret**:
The GitHub App credentials: private key, App ID, Installation ID. Read
from Bitwarden, cached per Host for the day, never granted to the
sandbox.
_Avoid_: token, secret, credential

**Session**:
One agent launch, keyed by pid. Owns the `sessions/<pid>/` directory:
v1 keeps the token file, expiry, and refresher state there; v2 keeps
the socket, Service pid, log, and mint counter — never a token.
_Avoid_: run, login

**Repo scope**:
The one repo (an `owner/name` parsed from the origin remote) a Session
token can touch. A token minted for one repo reaches no other, even
inside the same installation.
_Avoid_: narrowing, restriction, filtering

**Session token**:
The short-lived installation token, narrowed to the Repo scope. In v1
the file the sandbox reads; in v2 held only by the Service, it crosses
to the sandbox on a Fetch.
_Avoid_: PAT, credential

**Expiry**:
The epoch second when the session token dies. Status reads it for time
left. The Refresher wakes 600s before it.
_Avoid_: TTL, deadline

**Refresher**:
The detached child process that re-mints before expiry in v1.
Absorbed by the Service in v2.
_Avoid_: daemon, watcher, renewer

**Cache**:
The per-Host copy of the Minting secret under `secrets/`. The secret
file marks it warm. A partial write heals on the next mint.
_Avoid_: vault, store

**Launcher**:
The program that starts an agent under a sandbox and stops the Session
after the run. It implements the Sandbox contract; `hag` under nono is
the v1 Launcher.
_Avoid_: wrapper, runner

**Sandbox contract**:
What a Launcher implements so a sandboxed agent can use its Grant:
export `PERMINT_GRANT`, keep it visible past the sandbox's environment
filtering, and grant the sandbox read on the Grant, the expiry, and
the refresher pid — connect on the Grant socket alone in v2. nono is
the reference example.
_Avoid_: integration, wiring

**Grant**:
The one absolute path that `session-start` prints. The Launcher hands
it to the agent in `PERMINT_GRANT`: the Session token file in v1, the
Service socket in v2.
_Avoid_: permission, access

### v2 — the Service (accepted design, not yet shipped)

**Service**:
The per-Session host process that owns the socket, the Minting
secret, and the live Session token. Born at session-start, dead at
session-stop.
_Avoid_: daemon, server, broker

**Fetch**:
The CLI asking the Service for the current Session token — the
`token` command or git's credential helper.
_Avoid_: get, request, mint

**Idle-kill**:
Revoking the live Session token a set time after its last Fetch; the
next Fetch Mints a fresh one.
_Avoid_: expiry, timeout, TTL
