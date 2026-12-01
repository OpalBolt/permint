# Setup

Set up once per machine: a GitHub App, its credentials in Bitwarden, then enroll each repo.

## The GitHub App

Make the App once, as the GitHub account owner:

1. Settings → Developer settings → GitHub Apps → New GitHub App.
2. Grant three permissions, each read and write: Contents, Pull requests, Issues. Leave the webhook off.
3. Generate a private key and download the PEM. Note the App ID from the same page.
4. Install the App on the account or org, on the repos it should reach. The install URL ends in the Installation ID: `https://github.com/settings/installations/<ID>`.
5. Fill the Bitwarden item `permint/github.com`: the PEM in notes, `APP_ID` and `INSTALLATION_ID` in fields.

## Enroll a repo

Point the repo's origin remote at `github.com` and set `token source: permint` in `.scratch/projectinfo.md`. Any other value, or a missing file, closes the gate. The token reaches only the repo the origin remote names, re-derived at every mint. A repo the installation does not cover fails the mint with one stderr line.

## What a mint needs

- `XDG_RUNTIME_DIR` set and writable.
- `bw` on PATH.

Nothing else rides the launch environment. `session-start` pre-warms the Cache itself, pulling from Bitwarden inside its own short life; the spawned Service gets no `BW_SESSION` and never holds the Unlock key (ADR 0003). So the key exists in the environment only for the seconds of a pull.

Without `BW_SESSION`, the pull is one `bw unlock`: Bitwarden asks for your master password at the launch. Redirected stdin gets no prompt and the launch goes tokenless — one line, `run permint login`, exit 0.

On demand — after a Cache window ends, before a launch — warm the Cache yourself:

```console
permint login <repo-dir>
```

The Login is gated like a session-start and holds the Unlock key only for the pull. When the Cache is missing or expired, the next Mint answers `Bitwarden cache expired — run permint login`.

## Headless refresh

A server that mints round the clock keeps the Cache warm on a schedule. Export a `BW_SESSION` key once, and let cron pull with it — seconds of key exposure per run:

```console
BW_SESSION=<key> permint login <repo-dir>
```

Aged Caches are swept for you by the expire timer below.

## Install checks

Export `GOPRIVATE=github.com/OpalBolt/*`, then install:

```console
go install github.com/OpalBolt/permint@latest
```

If `@latest` finds no version, tag `v0.1.0` and install `@v0.1.0`. Then check the binary. Run the round-trip against an enrolled repo:

```console
permint status                            # one stderr line, exit 1: no session
permint session-start <pid> <repo-dir>    # prints the grant path
permint status                            # shows a live session
permint session-stop <pid>                # revokes and cleans up
```

A missing or broken binary is a degraded launch, not an outage: the agent runs tokenless.

## State on disk

Everything lives under `$XDG_RUNTIME_DIR/permint`:

```text
secrets/          per-host cache of the minting secret
sessions/<pid>/   grant.sock, service.pid, service.log
```

No file ever holds a token: the service keeps it in memory.

## The expire timer

Aged Caches can be swept for you instead of waiting for the next mint. Copy `systemd/permint-expire.service` and `systemd/permint-expire.timer` into `~/.config/systemd/user/`, then:

```console
systemctl --user enable --now permint-expire.timer
```

On a headless server, so the timer runs with nobody logged in:

```console
loginctl enable-linger <user>
```
