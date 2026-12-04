# permint

permint mints a short-lived, repo-scoped GitHub token for a sandboxed coding agent. The service owns the token's life: minted on first fetch, revoked after idle, dead revoked at session-stop. The sandbox gets one unix socket, never a token file.

## Install

```console
GOBIN=/usr/local/bin go install ./cmd/permint
```

A system path: the sandbox execs `permint` like `git` and `gh`. `mise run demo` shows it live.

## Commands

| Command                                  | What it does                                              | Docs                                     |
| ---------------------------------------- | --------------------------------------------------------- | ---------------------------------------- |
| `permint session-start <pid> <repo-dir>` | Opens the gate, spawns the service, prints the grant      | [launcher](docs/launcher.md)             |
| `permint session-stop <pid>`             | Revokes the token, kills the service, removes the session | [launcher](docs/launcher.md)             |
| `permint token`                          | Fetches the session token, prints it                      | [agent skill](docs/agent-skill/SKILL.md) |
| `permint status [<pid>]`                 | Reports the newest session, or one pid's                  | [launcher](docs/launcher.md)             |
| `permint ai-usage [<pid>]`               | Tells the agent how to fetch and use the token            | [agent skill](docs/agent-skill/SKILL.md) |
| `permint login [<repo-dir>]`             | Pre-warms the Cache from a repo dir                       | [setup](docs/setup.md)                   |
| `permint forget`                         | Stops every Session, removes every Cache                  | [setup](docs/setup.md)                   |

A closed gate or dead service is a tokenless launch: one stderr line, exit 0. A failed fetch: one line, exit 1.

## A session

The demo shortens the idle and Cache windows to one minute.

```console
$ PERMINT_IDLE_KILL=1 PERMINT_CACHE_WINDOW=1 permint session-start 4021937 ~/src/demo-repo
/run/user/1000/permint/sessions/4021937/grant.sock
$ export PERMINT_GRANT=/run/user/1000/permint/sessions/4021937/grant.sock
$ export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=credential.helper GIT_CONFIG_VALUE_0='!permint _credential'
$ git push origin HEAD:demo-branch
[exit 0]                # the helper fetched, minting from the pre-warmed Cache
$ GH_TOKEN="$(permint token)" gh repo view
demo-org/demo-repo
$ GH_TOKEN="$(permint token)" gh repo view octocat/Hello-World
HTTP 404                # repo scope holds
$ ls "$XDG_RUNTIME_DIR/permint/secrets"
github.com              # session-start's pre-warm left a warm Cache
$ t="$(permint token)" && sleep 75   # idle and Cache windows pass
$ ls "$XDG_RUNTIME_DIR/permint/secrets"
(nothing)               # the Cache window ended — the live token still serves
$ git push https://x-access-token:$t@github.com/demo-org/demo-repo HEAD:demo-branch
HTTP 401                # idle kill revoked it, session still runs
$ git push origin HEAD:demo-branch
permint: Bitwarden cache expired — run permint login
[exit 1]                # the Mint names the one-line fix
$ permint login ~/src/demo-repo
[exit 0]                # warms the Cache, holding the Unlock key only for the pull
$ git push origin HEAD:demo-branch
[exit 0]                # mints fresh
$ permint session-stop 4021937
[exit 0]                # revoke, kill, remove
```

## Exit codes

- `0` — tokenless launch or cleanup: closed gate, bad pid, dead service.
- `1` — the action failed: a fetch, or status or ai-usage with no session.
- `2` — usage error: unknown command or wrong argument count.

## Docs

- [setup](docs/setup.md) — once per machine: GitHub App, Bitwarden item, repo enrollment.
- [architecture](docs/architecture.md) — how it runs: the Service, the paths, the boundaries.
- [launcher](docs/launcher.md) — the sandbox contract and its verification.
- [agent skill](docs/agent-skill/SKILL.md) — how a sandboxed agent fetches and uses the token.
- [glossary](docs/CONTEXT.md) — the shared language.
- [decisions](docs/adr/) — why it is built this way.

## Development

Run `go test ./...`. Language: [docs/CONTEXT.md](docs/CONTEXT.md). Decisions: [docs/adr/](docs/adr/).
