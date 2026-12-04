# How permint runs

The service shape, the paths it owns, and the security boundaries. The
words are the [glossary](CONTEXT.md) words.

## What runs where

permint has no global daemon. Two things run:

1. One **Service** process per **Session**, spawned by
   `permint session-start`. It holds the session token in memory, mints
   fresh before Expiry, and revokes on idle or session-stop.
2. One systemd user timer, `permint-expire.timer`, which runs
   `permint _expire` every ten minutes to remove an expired **Cache**.

Everything the Service and the Cache write lives under
`$XDG_RUNTIME_DIR/permint` — that is `/run/user/<uid>/permint`, tmpfs
the OS wipes at logout. No token ever lands on disk: the **Grant** is
the Service's unix socket, not a file.

```mermaid
%%{init: {"flowchart": {"curve": "basis"}}}%%
flowchart TB
    subgraph MACHINE["your machine"]
        subgraph HOST["host — outside any sandbox"]
            launcher["launcher"]
            service["Service — one per Session<br/>token in memory only"]
            timer["expire timer (systemd user)<br/>permint _expire, every 10 min"]
        end
        subgraph RUNTIME["$XDG_RUNTIME_DIR/permint — tmpfs, wiped at logout"]
            grant["grant.sock — the Grant<br/>unix socket, Session dir"]
            cache["Cache — Minting secret<br/>secrets/github.com.*, 12 h"]
        end
        subgraph SANDBOX["sandbox — one socket, no token file"]
            agent["agent — git, gh"]
        end
    end

    forge["Forge — github.com, outside the machine<br/>GitHub App, token scoped to one Repo"]

    launcher -->|"session-start: spawn"| service
    launcher -.->|"session-stop: Revoke, kill, remove"| service
    service -->|"listen on"| grant
    agent -->|"Fetch: permint token or git helper"| grant
    grant -->|"live token"| agent
    cache -->|"Minting secret"| service
    service -->|"Mint: first Fetch, re-Mint 10 min before Expiry"| forge
    service -.->|"Revoke: idle 15 min"| forge
    timer -.->|"sweep expired Cache"| cache
    agent -->|"use the token: git push, issues, PRs"| forge

    classDef hostNode fill:#FFFFFF,stroke:#638C47,color:#243D1C,stroke-width:1.5px
    classDef rtNode fill:#FFFFFF,stroke:#4A7AB5,color:#15293E,stroke-width:1.5px
    classDef sbxNode fill:#FFFFFF,stroke:#C27E1E,color:#3D2B0A,stroke-width:1.5px
    classDef extNode fill:#E1D5E7,stroke:#8A5FA0,color:#2A1D33,stroke-width:1.5px
    class launcher,service,timer hostNode
    class grant,cache rtNode
    class agent sbxNode
    class forge extNode

    style MACHINE fill:#EDEDED,stroke:#888888,stroke-width:1.5px,color:#333333
    style HOST fill:#D5E8D4,stroke:#638C47,stroke-width:2px,color:#243D1C
    style RUNTIME fill:#DAE8FC,stroke:#4A7AB5,stroke-width:2px,color:#15293E
    style SANDBOX fill:#FFE6CC,stroke:#C27E1E,stroke-width:2px,color:#3D2B0A

    linkStyle 0 stroke:#4C8A34,stroke-width:2px
    linkStyle 1 stroke:#B03030,stroke-width:2px
    linkStyle 2 stroke:#3A6EA5,stroke-width:2px
    linkStyle 3 stroke:#3A6EA5,stroke-width:2.5px
    linkStyle 4 stroke:#3A6EA5,stroke-width:2.5px
    linkStyle 5 stroke:#B8860B,stroke-width:2px
    linkStyle 6 stroke:#B8860B,stroke-width:2.5px
    linkStyle 7 stroke:#B03030,stroke-width:2px
    linkStyle 8 stroke:#B03030,stroke-width:2px
    linkStyle 9 stroke:#12867C,stroke-width:2.5px
```

Color reads trust: green host, blue runtime, orange sandbox, purple
the outside Forge. Amber edges mint the token, teal ones use it,
dashed red ones tear it down.

## The boundaries

**Host and sandbox.** The launcher runs on the host, outside any
sandbox. It opens the Session and hands the sandbox exactly one thing:
the Grant socket path, wired through nono as a unix-socket allowance.
The sandbox never sees the Minting secret, the Bitwarden vault, or a
token at rest. It fetches a live token through the socket — `permint
token`, or the `!permint _credential` helper on a git push.

**Memory and disk.** The token lives only in the Service's memory. The
Cache on tmpfs holds the Minting secret, and only for the Cache window
(12 hours default). The Unlock key never reaches disk at all: commands
hold it in memory for one pull, then drop it. The `_expire` sweep
removes the Cache when its window ends, so nothing outlives the tmpfs
wipe by more than ten minutes.

**Scope and time.** The Forge mints the token for exactly one Repo —
the repo the Session was opened for. Idle revokes the token (15 minutes
default); session-stop revokes and kills. A closed Gate or a dead
Service is a tokenless launch: one stderr line, exit 0. The sandbox can
always start; it just cannot push.

## Lifecycle

One line: the Gate opens at `session-start`, the first Fetch Mints,
each Fetch resets the idle clock, the monitor re-Mints ~10 minutes
before Expiry, and `session-stop` Revokes, kills, and removes the
Session dir.
