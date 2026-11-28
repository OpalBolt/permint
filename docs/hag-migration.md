# hag migration — the v2 Sandbox contract

hag (the Launcher, its own codebase) adopts permint's v2 Sandbox
contract: the Grant is the Service socket, one grant replaces three,
and git's credential helper rides environment-based git config. After
the migration, a sandboxed Session launch needs no token effort
anywhere — no token export for git, no file reads, no prompts.

This page states the contract hag must satisfy and the operator steps
that verify it against a live launch. The steps check hag's behavior,
not its internals.

## What changes

The Grant is the socket now (ADR 0002): `permint session-start` spawns
the Service and prints the socket path; `permint token` Fetches the
live Session token from it. hag's launch changes in two places:

- **One grant instead of three.** The three v1 `--read-file` grants —
  the token, `expiry`, and `refresher.pid` — become one
  `--allow-unix-socket` grant on the path `session-start` printed. No
  `--read-file` names a Session path anymore, and no token sits at
  rest on disk.
- **The export seam is unchanged.** `PERMINT_GRANT` still carries the
  Grant path, and nono's environment filtering can still drop it —
  ADR 0001's lesson carries over verbatim. Keep the v1 defense: add
  `PERMINT_GRANT` to the profile's `allow_vars`, or keep the
  `--env-credential-map` line that re-injects the value past the
  filter.

## The git wiring

hag exports, into the sandboxed command's environment, exactly:

```sh
GIT_CONFIG_COUNT=1
GIT_CONFIG_KEY_0=credential.helper
GIT_CONFIG_VALUE_0=!permint _credential
```

Environment-based git config: git reads the helper from its
environment, no file writes. The helper is the installed `permint`
binary on its system path, so the sandbox execs it like `git` and
`gh`. On `git push`, git runs `!permint _credential`; the `get` verb
Fetches through the Service exactly like `permint token` — the idle
timer resets, and a failure is one stderr line, exit 1. `store` and
`erase` are silent no-ops. `git push` needs nothing else: no
`GH_TOKEN` for git, no file, no prompt.

The three `GIT_CONFIG_*` names ride the same filter defense as
`PERMINT_GRANT`: the profile's `allow_vars` lists all four, or the
equivalent map carries them. A name that fails the filter silently
breaks the helper — git falls back to a prompt, and the push hangs.

## What stays out

- `BW_SESSION` and `XDG_RUNTIME_DIR` are never mapped into the sandbox
  — the v1 rule, unchanged. The Mint's environment lives host-side,
  where `session-start` runs; `BW_SESSION` unlocks the vault that
  holds the App private key, so it outranks the Session token.
- `service.log` stays out — diagnostics for the human, host-side.

## The session lifecycle seam

- `session-start <pid> <repo-dir>` prints the Grant on stdout as one
  line, with stderr empty. hag asserts both: noise on stderr at launch
  hides a real failure later.
- `session-stop <pid>` is unchanged from the Launcher's view — the
  same pid argument as v1. Cleanup always exits 0.
- A closed Gate prints nothing and exits 0: no Service, no Grant, so
  the launch adds no grant and no map — tokenless, as in v1. A passed
  Gate that cannot start the Service (unset or unwritable runtime
  dir) is the same tokenless launch, exit 0.

## Operator verification

Before launching, check the wiring against the contract:

1. The nono invocation grants the socket only: one
   `--allow-unix-socket <grant>`, no `--read-file` under `sessions/`.
2. `PERMINT_GRANT` and the three `GIT_CONFIG_*` names pass the
   environment filter (`allow_vars` or the map).
3. `permint` is installed on a system path on the sandbox's PATH.

Then run the checks below against a live Gate-open launch: the repo's
`.scratch/projectinfo.md` reads `token source: permint`, its origin
remote points at `github.com`, and hag launches the agent sandboxed.
`<pid>` is the pid hag handed to `session-start`.

1. Launch the agent through hag and open a shell inside the sandbox.
2. **`gh` works on a Fetch**:

   ```console
   GH_TOKEN="$(permint token)" gh repo view
   ```

3. **`git push` needs nothing** — succeeds with no credential prompt
   and no token export:

   ```console
   git push
   ```

4. **`PERMINT_GRANT` survives the filter** — prints the socket path:

   ```console
   printenv PERMINT_GRANT
   ```

5. **The Session directory is not readable** — no grant covers its
   files. `service.pid` sits next to the socket in the Session
   directory; this read must fail:

   ```console
   cat "$(dirname "$PERMINT_GRANT")/service.pid"
   ```

   This probe proves only that: the Session dir's own files are
   unreadable from inside the sandbox. It cannot prove the migration
   on its own — a surviving v1 `--read-file` grant names
   `github.com.token`, `expiry`, and `refresher.pid`, files a v2
   Session never creates, so it would pass here too. Step 1,
   inspecting hag's actual invocation (the nono command line or
   profile), is the authoritative check that no per-file
   `--read-file` grant remains.

6. **A Fetch failure is one loud line.** From a host shell, stop the
   Service — the pid lives in the Session directory under
   `$XDG_RUNTIME_DIR/permint/sessions/<pid>/service.pid`:

   ```console
   kill "$(cat "$XDG_RUNTIME_DIR/permint/sessions/<pid>/service.pid")"
   ```

   Back inside the sandbox, a Fetch fails with exactly one stderr line
   and exit 1:

   ```console
   permint token
   echo $?
   ```

7. Clean up from the host shell — `status` reports no Session, exit 1:

   ```console
   permint session-stop <pid>
   permint status
   ```

A failed check is a hag fix, not a permint one: permint's side is
landed and covered by its tests.
