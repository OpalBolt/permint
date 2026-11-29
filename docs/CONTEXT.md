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
from Bitwarden, cached per Host for the Cache window, never granted to
the sandbox.
_Avoid_: token, secret, credential

**Unlock key**:
The `bw unlock --raw` output: it decrypts the whole Bitwarden vault,
not just the Minting secret. Held in memory only for one pull, by
short-lived commands; never written, never held by a Service.
_Avoid_: session key, vault key

**Session**:
One agent launch, keyed by pid. Owns the `sessions/<pid>/` directory:
the Grant socket, the Service pid, and the Service log — never a
token.
_Avoid_: run, login

**Service**:
The per-Session host process that owns the socket and the live
Session token. Reads the Cache per Mint and never holds the Unlock
key. Born at session-start, dead at session-stop.
_Avoid_: daemon, server, broker

**Repo scope**:
The one repo (an `owner/name` parsed from the origin remote) a Session
token can touch. A token minted for one repo reaches no other, even
inside the same installation.
_Avoid_: narrowing, restriction, filtering

**Session token**:
The short-lived installation token, narrowed to the Repo scope. Held
only by the Service, it crosses to the sandbox on a Fetch.
_Avoid_: PAT, credential

**Fetch**:
The CLI asking the Service for the current Session token — the
`token` command or git's credential helper.
_Avoid_: get, request, mint

**Expiry**:
The epoch second when the session token dies. The Service re-Mints
600s before it.
_Avoid_: TTL, deadline

**Idle-kill**:
Revoking the live Session token a set time after its last Fetch; the
next Fetch Mints a fresh one.
_Avoid_: expiry, timeout, TTL

**Cache**:
The per-Host copy of the Minting secret under `secrets/`. The secret
file marks it warm. A partial write heals on the next mint. Removed
when its Cache window ends, or on Forget.
_Avoid_: vault, store

**Cache window**:
The fixed max life of a Cache copy, from its write to its removal.
12h by default; `PERMINT_CACHE_WINDOW`, in minutes, overrides. A fresh
pull opens a fresh window.
_Avoid_: TTL, timeout, day

**Forget**:
The `forget` command: stop every live Session and remove every Cache.
The Gate stays open; the next Mint pulls fresh from Bitwarden.
_Avoid_: logout, purge, clear

**Login**:
The `login` command: the gated pre-warm of the Cache from a repo
dir. Holds the Unlock key only for the pull; the key dies with the
process.
_Avoid_: unlock, auth

**Launcher**:
The program that starts an agent under a sandbox and stops the Session
after the run. It implements the Sandbox contract; `hag` under nono is
the v1 Launcher.
_Avoid_: wrapper, runner

**Sandbox contract**:
What a Launcher implements so a sandboxed agent can use its Grant:
export `PERMINT_GRANT`, keep it visible past the sandbox's environment
filtering, connect on the Grant socket alone, wire git's credential
helper through the environment, and point `gh` at a config dir inside
the sandbox with `GH_CONFIG_DIR`. nono is the reference example.
_Avoid_: integration, wiring

**Grant**:
The one absolute path that `session-start` prints: the Service
socket. The Launcher hands it to the agent in `PERMINT_GRANT`.
_Avoid_: permission, access
