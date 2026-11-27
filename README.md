# scm-token

scm-token mints one short-lived, scoped GitHub session token per agent
launch, keeps it fresh through a detached Refresher, and revokes it when
the Session ends. This is a quick readme for testing. The shared language
lives in `docs/CONTEXT.md`, and the install proof in
`docs/install-smoke.md`.

## Build

```console
$ go build ./cmd/scm-token
$ ls scm-token
scm-token
```

The binary lands in the repo root as `scm-token`. To install it into
`GOBIN`, run `go install ./cmd/scm-token`.

## Commands

| Command                                    | What it does                                            |
| ------------------------------------------ | ------------------------------------------------------- |
| `scm-token session-start <pid> <repo-dir>` | Opens the Gate, mints, prints the Grant path            |
| `scm-token session-stop <pid>`             | Kills the Refresher, revokes the token, removes Session |
| `scm-token status [<pid>]`                 | Reports the newest Session, or one pid's                |

`session-start` prints one line on stdout: the Grant, the absolute path
to the token file. The Launcher passes it to the sandbox as a single
`--read-file`.

## What a mint needs

- `XDG_RUNTIME_DIR` set and writable.
- The repo's `.scratch/projectinfo.md` carries `token source: scm-token`.
  Any other value, or a missing file, closes the Gate. The origin remote
  must point at `github.com`.
- `bw` on PATH, with a session: `BW_SESSION` is set, or `bw unlock`
  succeeds.
- A Bitwarden item named `scm-token/github.com`: the private key PEM in
  notes, plus `APP_ID` and `INSTALLATION_ID` fields.

## State on disk

Everything lives under `$XDG_RUNTIME_DIR/scm-token`:

```text
secrets/          per-host cache of the Minting secret
sessions/<pid>/   github.com.token, expiry, refresher.pid, refresher.log
```

## Exit codes

- `0` — nothing to do, the launch stays tokenless: a closed Gate, a
  non-pid, session-stop cleanup.
- `1` — the action failed: the mint failed, or status found no Session.
- `2` — a usage error: an unknown command, a wrong argument count.

## Development

```console
$ go test ./...
?   github.com/OpalBolt/scm-token/cmd/scm-token      [no test files]
ok  github.com/OpalBolt/scm-token/internal/scmtoken
```
