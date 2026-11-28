# permint

permint mints one short-lived, scoped GitHub session token per agent
launch, keeps it fresh through a detached Refresher, and revokes it when
the Session ends. This is a quick readme for testing. The shared language
lives in `docs/CONTEXT.md`, and the install proof in
`docs/install-smoke.md`.

## Build

```console
$ go build ./cmd/permint
$ ls permint
permint
```

The binary lands in the repo root as `permint`. To install it into
`GOBIN`, run `go install ./cmd/permint`.

Run `mise run demo` for a live walkthrough in person: the closed
paths with their one-line errors, then a real mint, status, the
agent's ai-usage, and revoke.
With `mise run demo -- --issue`, the minted token proves itself: an
issue write fails before the mint, succeeds with the token, and fails
again with the same token after the revoke.

## Commands

| Command                                  | What it does                                            |
| ---------------------------------------- | ------------------------------------------------------- |
| `permint session-start <pid> <repo-dir>` | Opens the Gate, mints, prints the Grant path            |
| `permint session-stop <pid>`             | Kills the Refresher, revokes the token, removes Session |
| `permint status [<pid>]`                 | Reports the newest Session, or one pid's                |
| `permint ai-usage [<pid>]`               | Tells the agent its Grant path and how to use the token |

`session-start` prints one line on stdout: the Grant, the absolute path
to the token file. The Launcher hands it to the sandbox — see
[The sandbox contract](#the-sandbox-contract).

`ai-usage` prints the agent's half of the contract: what the Session
token is, the Grant path, and how to use it to write to GitHub — the
`gh` form when `gh` is on PATH, the raw API form when it is not, and
the one-repo scope. It never prints the token value. No Session is
one stderr line that names the cause, exit 1. `ai-usage` uses
`PERMINT_GRANT` when the Launcher set it, so it works inside a
per-file sandbox.

## The sandbox contract

A per-file sandbox cannot list `sessions/`, so discovery fails inside
it. A Launcher wires the Grant instead: export `PERMINT_GRANT` with
the path `session-start` printed, and grant the sandbox read on the
Grant, its `expiry`, and its `refresher.pid`. permint then uses the
env var directly instead of listing. `ai-usage` needs the env var and
the Grant read; `status` is complete only with `expiry` and
`refresher.pid` — without them it prints dashes, never lies.

With nono:

```sh
grant="$(permint session-start "$$" "$repo")"
PERMINT_GRANT="$grant" nono run \
  --read-file "$grant" \
  --read-file "$(dirname "$grant")/expiry" \
  --read-file "$(dirname "$grant")/refresher.pid" \
  --env-credential-map env://PERMINT_GRANT PERMINT_GRANT \
  -- <agent-command>
```

`PERMINT_GRANT` must reach the agent, and nono's environment filtering
can drop it. A profile that sets `environment.allow_vars` passes only
the names it lists, and `deny_vars` strips a name even when the
profile lists it too. Either add `PERMINT_GRANT` to `allow_vars`, or
keep the `--env-credential-map` line above: an injected credential
bypasses both filters. The map reads the value the Launcher exported
and hands it to the sandboxed command under the same name.

`PERMINT_GRANT` is the only variable the sandboxed side needs. The
mint's own environment — `BW_SESSION` and `XDG_RUNTIME_DIR` — stays
with the Launcher, outside the sandbox, where `session-start` runs. Do
not map them in: `BW_SESSION` unlocks the vault that holds the App
private key, so it outranks the Session token, and `XDG_RUNTIME_DIR`
only feeds `sessions/` listing, which the sandbox denies anyway. A
closed Gate prints no Grant and exits 0, so that launch adds no
`--read-file` and no map — it stays tokenless.

Never `--read` on `sessions/` — that hands the agent every other
Session's token file. `refresher.log` stays out too: it is diagnostics
for the human outside the sandbox.

## What a mint needs

- `XDG_RUNTIME_DIR` set and writable.
- The repo's `.scratch/projectinfo.md` carries `token source: permint`.
  Any other value, or a missing file, closes the Gate. The origin remote
  must point at `github.com`.
- `bw` on PATH, with a session: `BW_SESSION` is set, or `bw unlock`
  succeeds.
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
narrows the token to the repo the origin remote names. A Session
token reaches that repo and no other the installation covers. GitHub
rejects the mint when the installation does not cover the named repo,
and the launch fails with one stderr line.

## State on disk

Everything lives under `$XDG_RUNTIME_DIR/permint`:

```text
secrets/          per-host cache of the Minting secret
sessions/<pid>/   github.com.token, expiry, refresher.pid, refresher.log
```

The sandbox reads the token file, `expiry`, and `refresher.pid` —
never `refresher.log`, never another Session's files. It reads them as
the three paths the Launcher granted, not by listing `sessions/`.

## Exit codes

- `0` — nothing to do, the launch stays tokenless: a closed Gate, a
  non-pid, session-stop cleanup.
- `1` — the action failed: the mint failed, or status or ai-usage found
  no Session.
- `2` — a usage error: an unknown command, a wrong argument count.

## Development

```console
$ go test ./...
?   github.com/OpalBolt/permint/cmd/permint      [no test files]
ok  github.com/OpalBolt/permint/internal/permint
```
