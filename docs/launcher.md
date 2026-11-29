# The launcher

The runbook for a launcher such as hag under nono: the contract, then the checks.

## The sandbox contract

Wire the session host-side: the sandbox gets one socket and five names:

```sh
grant="$(permint session-start "$$" "$repo")"
export PERMINT_GRANT="$grant"
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=credential.helper
export GIT_CONFIG_VALUE_0='!permint _credential'
export GH_CONFIG_DIR="$(mktemp -d)" # gh's scratch config, never ~/.config/gh
nono run \
  --allow-unix-socket "$grant" \
  --env-credential-map env://PERMINT_GRANT PERMINT_GRANT \
  --env-credential-map env://GIT_CONFIG_COUNT GIT_CONFIG_COUNT \
  --env-credential-map env://GIT_CONFIG_KEY_0 GIT_CONFIG_KEY_0 \
  --env-credential-map env://GIT_CONFIG_VALUE_0 GIT_CONFIG_VALUE_0 \
  --env-credential-map env://GH_CONFIG_DIR GH_CONFIG_DIR \
  -- <agent-command>
```

The `--env-credential-map` lines carry those values into the sandbox under the same names, past the filter. `GH_CONFIG_DIR` is the fifth: left unset, `gh` reads `~/.config/gh` — the host's own login, and the path the sandbox denies. A scratch dir moves that read and every write somewhere `gh` is welcome, so a denied `~/.config/gh` never turns into a failed `gh` call. One socket grant replaces all file reads: no token at rest on disk. The helper is the installed `permint` binary, so the sandbox execs it like `git` and `gh`. On `get` it fetches through the service like `permint token`, so a push resets the idle clock. `store` and `erase` are silent. A push to a host no forge serves fetches nothing.

nono's environment filtering can drop the five names: `allow_vars` passes only listed names, `deny_vars` strips a listed name too. List all five in `allow_vars`, or keep the `--env-credential-map` lines above. A name that fails the filter silently breaks the helper: the push hangs at a prompt.

## What stays out

- Never map in `BW_SESSION` or `XDG_RUNTIME_DIR`: session-start pre-warms the Cache during its own short life, then spawns the Service without `BW_SESSION` — the Service never holds the Unlock key (ADR 0003). A Mint against a missing or expired Cache answers one line: `Bitwarden cache expired — run permint login`.
- `~/.config/gh` stays host-side: `gh` reads `config.yml` and keeps its own login in `hosts.yml` there. `GH_CONFIG_DIR` is how the sandbox tells `gh` to look elsewhere — the default path is exactly what the sandbox denies.
- `service.log` stays host-side: diagnostics for the human.

## Service settings

Three optional env vars, read at spawn:

- `PERMINT_IDLE_KILL` — the idle window in minutes, default 15. After it, the service revokes the live token. The next fetch mints fresh.
- `PERMINT_MINT_CAP` — the mint cap, default 50. Hitting it fails the fetch with one loud line.
- `PERMINT_CACHE_WINDOW` — the Cache window in minutes, default 720. At its end the Service removes the Cache; the next Mint names the fix.

Between fetches the service re-mints before expiry.

## Session lifecycle

- `session-start <pid> <repo-dir>` prints the grant on stdout, one line, stderr empty. Assert both: noise on stderr hides a real failure later.
- A closed gate prints no grant and exits 0. A passed gate that cannot start the service is the same tokenless launch.
- `session-stop <pid>` cleanup always exits 0.
- Never `--read` on `sessions/`. One session's grant socket is that session's token.

## Verification

Check the wiring before launch:

1. Inspect the nono invocation. Expect one `--allow-unix-socket` and no `--read-file` under `sessions/`.
2. Check the environment filter. `PERMINT_GRANT`, the three `GIT_CONFIG_*` names, and `GH_CONFIG_DIR` must pass.
3. `command -v permint` must resolve on a system path.

Then check live against an enrolled repo:

4. Launch the agent through hag.
5. Open a shell inside the sandbox.
6. `GH_TOKEN="$(permint token)" gh repo view` must succeed, with no config warning on stderr.
7. `git push` must succeed with no prompt.
8. `printenv PERMINT_GRANT` must print the socket path, and `printenv GH_CONFIG_DIR` a path outside `~/.config`.
9. `cat "$(dirname "$PERMINT_GRANT")/service.pid"` must fail, and so must `cat ~/.config/gh/config.yml`.
10. From the host, run `kill "$(cat "$XDG_RUNTIME_DIR/permint/sessions/<pid>/service.pid")"`.
11. Back in the sandbox, `permint token` must fail: one stderr line, exit 1.
12. From the host, run `permint session-stop <pid>`: the session directory disappears.
13. `permint status`: no session, exit 1.

permint's side is covered by its tests.
