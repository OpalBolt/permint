# Install smoke

`go install` is the install and update path (map, settled decision 8). This
page records what the build machine proved on 2026-11-26 and lists the two
checks that need the operator: a published module and real credentials. A
missing or broken binary is not an emergency — the Launcher proceeds
tokenless, one stderr line and exit 0.

## Verified on the build machine

Environment per the worker spec: `GOPATH=/tmp/scm-token-gopath`,
`GOCACHE=/tmp/scm-token-gocache`, `CGO_ENABLED=0`,
`GOPRIVATE=github.com/OpalBolt/*`.

The install, from the module directory:

```console
$ go install github.com/OpalBolt/permint
$ ls -lh /tmp/scm-token-gopath/bin/permint
-rwxr-xr-x 1 mads mads 12M /tmp/scm-token-gopath/bin/permint
```

On the PATH:

```console
$ export PATH=/tmp/scm-token-gopath/bin:$PATH
$ command -v permint
/tmp/scm-token-gopath/bin/permint
```

`status` on a machine with no Session — `XDG_RUNTIME_DIR` pointed at an
empty temp directory, so no session directory exists. The line goes to
stderr, stdout stays empty, exit 1:

```console
$ permint status
token: status — no session
$ echo $?
1
```

One pid variant, same shape:

```console
$ permint status 4242
token: status — no session for pid 4242
```

Bare invocation: the error line on stderr, usage text on stdout, exit 2:

```console
$ permint
Error: unknown command for "permint"
Usage:
  permint [command]
...
```

## Operator checklist

Run these on the operator's machine. Nothing below ran here.

### Install from the published module

Push the repo to `github.com/OpalBolt/permint` first — this repo has
no origin remote yet. With `GOPRIVATE=github.com/OpalBolt/*` exported
(without it the private module 404s):

```console
go install github.com/OpalBolt/permint@latest
command -v permint
```

If `@latest` reports no matching versions, tag the release
(`v0.1.0`) and install the tag instead:
`go install github.com/OpalBolt/permint@v0.1.0`.

### No-Session line

`permint status` prints `token: status — no session` on stderr,
nothing on stdout, exit 1 — exactly the smoke above.

### Real mint round-trip

Needs the GitHub App (three permissions: contents write, pull
requests write, issues write) covering two private repos, and the
Bitwarden item `permint/github.com` with the PEM, `APP_ID`, and
`INSTALLATION_ID`. Then, against one repo's directory:

```console
permint session-start <pid> <repo-dir>   # prints the Grant path
GH_TOKEN=$(cat <grant>) gh api repos/<second-repo>   # 404: the token stays in its repo
permint status                            # shows a live Session
permint session-stop <pid>                # revokes and cleans up
```

The `gh api` line proves the narrowing: the mint reaches only the
repo the origin remote names, so the second repo answers 404 even
though the installation covers it.

`bw unlock` prompts on your side of the sandbox; have the Bitwarden
key ready.

The binary is optional by contract: if it is missing or broken at launch,
the agent runs tokenless. Treat a failed install as a degraded launch, not
an outage.
