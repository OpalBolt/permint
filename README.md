# permint

permint mints one short-lived, scoped GitHub session token for an agent
launch, and a Service owns the token's whole life: spawned at
session-start, it serves the token on demand over a socket, re-Mints
before expiry, revokes it after an idle window, and dies revoked at
session-stop. No token ever lands on disk. This is a quick readme for
testing. The shared language lives in `docs/CONTEXT.md`, and the
install proof in `docs/install-smoke.md`.

## Install

Install the binary on a system path, so the sandbox execs `permint`
like `git` and `gh`:

```console
$ GOBIN=/usr/local/bin go install ./cmd/permint
$ command -v permint
/usr/local/bin/permint
```

For development, build into the repo root instead:

```console
$ go build ./cmd/permint
$ ls permint
permint
```

Run `mise run demo` for a live walkthrough of the Check in person:
session-start, a `git push` that needs no token effort, the `gh`
composition, a call against a different repo that fails — the Repo
scope holds — and the idle kill: a held token 401s while the Session
still runs, then the next push Fetches fresh on its own.

## Commands

| Command                                  | What it does                                                |
| ---------------------------------------- | ----------------------------------------------------------- |
| `permint session-start <pid> <repo-dir>` | Opens the Gate, spawns the Service, prints the Grant socket |
| `permint session-stop <pid>`             | Revokes through the Service, kills it, removes the Session  |
| `permint token`                          | Fetches the Session token from the Service, prints it       |
| `permint status [<pid>]`                 | Reports the newest Session, or one pid's                    |
| `permint ai-usage [<pid>]`               | Tells the agent how to Fetch and use the token              |

`session-start` opens the Gate, spawns the Service as a detached child,
and prints one line on stdout: the Grant, the absolute path to the
Service's socket. It never mints and never touches Bitwarden — the
first Fetch does. A closed Gate, a non-pid, or a Service that never
comes up is a tokenless launch: one stderr line, exit 0, nothing on
stdout. The Launcher hands the Grant to the sandbox — see [The sandbox
contract](#the-sandbox-contract).

`token` is the Fetch: it reads the Grant from `PERMINT_GRANT`, asks the
Service over the socket, and prints the Session token on stdout. The
token never touches disk — it rides in command substitution, headers,
and URLs. A Fetch that fails — no Grant, a dead socket, a Mint that
cannot run — is one stderr line, exit 1. Every Fetch resets the idle
clock.

The Service's lifecycle needs two env vars, both optional, both read
from the launch environment at spawn. `PERMINT_IDLE_KILL` is the idle
window in minutes (default 15): with no Fetch for that long, the
Service revokes the live token using the token itself as the
credential, and the next Fetch Mints a fresh one. `PERMINT_MINT_CAP` is
the Mint cap (default 50): hitting it fails the Fetch with one loud
line. Between Fetches the Service re-Mints before expiry, so continuous
use never sees a lapse.

`status` reports Host, Service pid, whether a token is live, the Mint
count, and the time left. It goes over the Service socket and never
prints a token value. No Session is one stderr line that names the
cause, exit 1. `ai-usage` prints the agent's half of the contract: what
the Session token covers, the Fetch (`permint token`), the composition
— the `gh` form when `gh` is on PATH, the raw API form when it is not —
and that `git push` needs nothing once the credential helper is wired.
It never prints the token value and never names a file to cat. Both
commands use `PERMINT_GRANT` when the Launcher set it, so they work
inside a per-file sandbox.

## The sandbox contract

The Grant is a socket, so the contract shrinks to one export and one
grant. A Launcher wires the session: export `PERMINT_GRANT` with the
path `session-start` printed, grant the sandbox that one socket, and
wire git's credential helper through the environment:

```sh
grant="$(permint session-start "$$" "$repo")"
export PERMINT_GRANT="$grant"
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=credential.helper
export GIT_CONFIG_VALUE_0='!permint _credential'
nono run \
  --allow-unix-socket "$grant" \
  --env-credential-map env://PERMINT_GRANT PERMINT_GRANT \
  --env-credential-map env://GIT_CONFIG_COUNT GIT_CONFIG_COUNT \
  --env-credential-map env://GIT_CONFIG_KEY_0 GIT_CONFIG_KEY_0 \
  --env-credential-map env://GIT_CONFIG_VALUE_0 GIT_CONFIG_VALUE_0 \
  -- <agent-command>
```

The system-path install is what makes the helper value one word:
`!permint _credential` execs `permint` like git execs `gh`. The helper
answers `get` for a served host with the Session token — fetched
through the Service exactly like the `token` command, so a push resets
the idle clock — and stays silent for `store` and `erase`: the Service
owns the token's life, nothing to persist. A push to a host no Forge
serves fetches nothing.

`PERMINT_GRANT` must reach the agent, and nono's environment filtering
can drop it. A profile that sets `environment.allow_vars` passes only
the names it lists, and `deny_vars` strips a name even when the profile
lists it too. Either add `PERMINT_GRANT` and the three `GIT_CONFIG_*`
names to `allow_vars`, or keep the `--env-credential-map` lines above:
an injected credential bypasses both filters. Each map reads the value
the Launcher exported and hands it to the sandboxed command under the
same name.

`PERMINT_GRANT` is the only variable the sandboxed side needs. The
mint's own environment — `BW_SESSION` and `XDG_RUNTIME_DIR` — stays
with the Launcher, outside the sandbox, where `session-start` runs and
the Service inherits it. Do not map them in: `BW_SESSION` unlocks the
vault that holds the App private key, so it outranks the Session
token, and `XDG_RUNTIME_DIR` only feeds `sessions/` listing, which the
sandbox denies anyway. A closed Gate prints no Grant and exits 0, so
that launch adds no `--allow-unix-socket` and no map — it stays
tokenless. `service.log` stays out too: it is diagnostics for the human
outside the sandbox.

Never `--read` on `sessions/` — that hands the agent every other
Session's directory (and there is no token file to read anymore, but
another Session's Grant socket is another Session's token).

The full Launcher runbook for `hag` under nono lives in
`docs/hag-migration.md`. The agent-facing skill — how to Fetch, when to
compose `GH_TOKEN=$(permint token) gh …`, and to flag a failed Fetch —
lives in `docs/agent-skill/SKILL.md`.

## What a mint needs

- `XDG_RUNTIME_DIR` set and writable.
- The repo's `.scratch/projectinfo.md` carries `token source: permint`.
  Any other value, or a missing file, closes the Gate. The origin remote
  must point at `github.com`.
- `bw` on PATH, with a session: `BW_SESSION` is set, or `bw unlock`
  succeeds. The first Fetch opens Bitwarden, so `BW_SESSION` must ride
  the launch environment.
- A Bitwarden item named `permint/github.com`: the private key PEM in
  notes, plus `APP_ID` and `INSTALLATION_ID` fields.

## The GitHub App and repo enrollment

Make the App once, as the GitHub account owner:

1. Settings → Developer settings → GitHub Apps → New GitHub App.
2. Grant the three permissions the Mint asks for: Contents, Pull
   requests, and Issues, each Read and write. The webhook can stay off.
3. Generate a private key (the PEM download) and note the App ID from
   the same page.
4. Install the App on the account or org, on the repos it should reach.
   The install page URL ends in the Installation ID:
   `https://github.com/settings/installations/<ID>`.
5. Fill the Bitwarden item: the PEM in notes, `APP_ID` and
   `INSTALLATION_ID` in fields.

To enroll a repo, point its origin remote at `github.com` and set
`token source: permint` in its `.scratch/projectinfo.md`. The Mint
narrows the token to the repo the origin remote names — re-derived at
every Mint, so a remote that changes mid-session is honoured. A Session
token reaches that repo and no other the installation covers. GitHub
rejects the mint when the installation does not cover the named repo,
and the Fetch fails with one stderr line.

## State on disk

Everything lives under `$XDG_RUNTIME_DIR/permint`:

```text
secrets/          per-host cache of the Minting secret
sessions/<pid>/   grant.sock, service.pid, service.log
```

The Grant socket is the Session's one public surface: the sandbox
connects to it as the path the Launcher granted, never by listing
`sessions/`. No Session file ever holds a token — the Service keeps it
in memory and the socket carries it only to a Fetch.

## Exit codes

- `0` — nothing to do, the launch stays tokenless: a closed Gate, a
  non-pid, a Service that never came up, session-stop cleanup.
- `1` — the action failed: a Fetch — `token` or the credential helper —
  could not mint or serve the token, or status or ai-usage found no
  Session.
- `2` — a usage error: an unknown command, a wrong argument count.

## Development

```console
$ go test ./...
?   github.com/OpalBolt/permint/cmd/permint      [no test files]
ok  github.com/OpalBolt/permint/internal/permint
```
