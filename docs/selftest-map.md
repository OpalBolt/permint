# Selftest map

Every assertion in the carried-in shell selftest (`token-selftest.sh`),
and the Go test that pins the same behaviour. One row per assertion, or
per tight group. `n/a` rows name the reason honestly. Rows marked
_added_ or _strengthened_ are this sweep's work; everything else was
already in place.

The harness itself maps directly and is not assertion rows: the fake
`bw` is `fakeBW` in `vault_test.go` (it logs every argv), the fake
`sleep` is the `stubSleep` seam in `refresher_test.go`, the fixture
repos are `fixtureRepo` in `gate_test.go`, and the reap/poll/stopped
helpers are `stopRefresher`, `waitFor` and `childGone`.

## The gate

| Selftest assertion                                                 | Go twin                                                               |
| ------------------------------------------------------------------ | --------------------------------------------------------------------- |
| `closed 'missing projectinfo'` — exit 0, no stdout                 | `TestGateClosed`/“no projectinfo” (gate_test.go)                      |
| `closed 'token source none'`                                       | `TestGateClosed`/“none”                                               |
| `closed 'unknown token source'` (`TODO(owner)`)                    | `TestGateClosed`/“TODO placeholder”                                   |
| “a closed gate called bw” — bw never runs on any closed case       | `TestGateClosed` asserts `assertNoBW` in every case                   |
| `closed 'no origin remote'` — exit 0, a stderr line                | `TestGateClosed`/“no origin remote”                                   |
| “no origin remote built the layout” — no runtime dir               | `TestGateClosedBuildsNoLayout` (gate*test.go) \_added*                |
| “unknown Host left a session file” — nothing for `git.example.org` | `TestGateClosedBuildsNoLayout`/“unknown host” _added_                 |
| “no owner/name in the origin url” — closed, one line               | `TestGateClosed`/“host without a slug”, “single path segment” _added_ |

`TestGateClosedBuildsNoLayout` walks the three file-creating outcomes
(missing projectinfo, no origin, unknown Host) against one shared
runtime dir and fails if any closed gate creates `permint/` there.

## The first mint and the Cache

| Selftest assertion                                                          | Go twin                                                                                                             |
| --------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| bw ran exactly `get item permint/github.com` (BW_SESSION set, no unlock)    | `TestLoadSecretWithSessionEnvSkipsUnlock` (vault_test.go)                                                           |
| the secret cache is 0600 and holds the key                                  | same test: exact content plus `assertModes`                                                                         |
| the params cache is 0600 and holds the `APP_ID=` / `INSTALLATION_ID=` lines | same test: exact bytes, mode via `assertModes`                                                                      |
| “the Recipe got params”                                                     | n/a: the `SCM_TOKEN_RECIPES` seam died with the shell; the Forge reads the Vault directly (map, settled decision 7) |

## Cache reuse

| Selftest assertion                                                                | Go twin                                                                                                                                                           |
| --------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| “https remote reads the cache” — the https origin form passes the gate and mints  | `TestGateOpen`/https (gate_test.go); `TestSessionStartFillsCacheOnce` (main_test.go)                                                                              |
| “second mint reads the cache” — the bw log still holds one line                   | `TestSessionStartFillsCacheOnce` — bw exactly once across two session-starts; `TestLoadSecretUnlocksOnceThenReadsWarmCache` at the Vault level                    |
| the fake Recipe was called three times, first with `github.com <secret> <params>` | n/a: Recipe dispatch died with the shell; the mint count is pinned by the forge request count (`TestSessionStartMintsGrant` expects exactly one request per mint) |

## Mint failures

Exit 1, no stdout, exactly one stderr line, no session file — in all
three rows.

| Selftest assertion                                        | Go twin                                                                                                             |
| --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `mint_fail 'silent mint'` — no token line comes back      | `TestSessionStartFailedMint`/“missing expiry” (main_test.go); `TestMintCorruptedExpiry`/“no token” (github_test.go) |
| `mint_fail 'broken mint'` (`return 1`)                    | `TestSessionStartFailedMint`/“server 500”                                                                           |
| `mint_fail 'non-numeric expiry'` (CR in the expiry field) | `TestSessionStartFailedMint`/“corrupted expiry”; `TestMintCorruptedExpiry`/“garbage expiry”                         |

## Fill failures (the Vault)

Exit 1, one stderr line, no secret file, no params file, no session
file — in all three rows.

| Selftest assertion                          | Go twin                                                                                                                                                                                           |
| ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `fill_fail 'failed bw lookup'`              | `TestFillFailuresLeaveNoCache`/“lookup fails” — no `secrets/` dir at all (vault_test.go); `TestSessionStartFailedMint`/“bw lookup fails” pins the session file and that the forge is never called |
| `fill_fail 'empty notes'`                   | `TestFillFailuresLeaveNoCache`/“empty notes” (+ “missing notes”)                                                                                                                                  |
| `fill_fail 'failed unlock'` (no BW_SESSION) | `TestFillFailuresLeaveNoCache`/“unlock fails” + “unlock prints nothing”                                                                                                                           |

## The Refresher

| Selftest assertion                                                                                         | Go twin                                                                                                                         |
| ---------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- |
| refresher session-start: the grant on stdout, `refresher.pid` and `refresher.log` written, the child alive | `TestRefresherChildSpawnAndFailedRemint` (refresher_test.go) via `childSession`; `TestSessionStopLiveSession` (session_test.go) |
| detached: stdin `/dev/null`, stdout+stderr the log — proven through `/proc/<pid>/fd`                       | `TestRefresherChildSpawnAndFailedRemint`: `fdTarget` reads the real child's fd links                                            |
| “the refresher replaced the token”                                                                         | `TestRefresherChildLifecycle`                                                                                                   |
| the re-mint left the token file at 0600                                                                    | `TestRefresherChildLifecycle` (mode re-checked after the re-mint)                                                               |
| the live session wrote an expiry file                                                                      | `TestSessionStartMintsGrant` (expiry beside the grant); `TestRefresherChildLifecycle` (epoch updated on re-mint)                |
| status of a live session: `Host: github.com`, `Time left: Nm`, `Refresher PID: <live>`, clean exit         | `TestStatusLiveSession` (session_test.go)                                                                                       |

## The failing re-mint

| Selftest assertion                                                                        | Go twin                                                                                                                                                                                   |
| ----------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| the failure holds across wakes; the old session file stays while the mint fails           | `TestRefresherLoopRetries` + `TestRefresherChildSpawnAndFailedRemint` (both re-read the token mid-loop)                                                                                   |
| the log gains one error line per failure                                                  | both tests count the lines exactly — one per attempt                                                                                                                                      |
| “the retry minted a new token” — fail, then succeed                                       | `TestRefresherLoopRetries` _strengthened_: attempt 1 fails, the retry's `lgh-token-2` lands before the loop exits                                                                         |
| “sleep 60” — a failed re-mint waits a minute                                              | `TestRefresherLoopRetries`: sleeps are `[floor retry deadline]`, `sleeps[1] == refresherRetry` (60s)                                                                                      |
| “a warm-cache re-mint called bw” — bw stays at one call across all re-mints               | `TestRefresherChildSpawnAndFailedRemint` _strengthened_: the bw log after the child's re-mint attempts is exactly one `get item`; backed by `TestLoadSecretUnlocksOnceThenReadsWarmCache` |
| status during failures: the live Refresher PID and the last error verbatim                | `TestStatusLiveSession` (live pid) + `TestStatusRemintFailureLine` (a fourth line only for a failure, last one wins, verbatim)                                                            |
| status with no pid: the newest session wins                                               | `TestStatusNewestSession`; `TestStatusLiveSession` also checks the no-pid report matches                                                                                                  |
| “the refresher exited with its session dir” — a removed dir ends the loop within one wake | `TestRefresherChildLifecycle` (dir removed → child gone, polled)                                                                                                                          |

## session-stop

| Selftest assertion                                                                                                               | Go twin                                                                                                                                                    |
| -------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `stopped 'session-stop with revoke'`: silent exit 0, dir gone, refresher dead; the revoke named `github.com` and the exact token | `TestSessionStopLiveSession` (DELETE `/installation/token`, Bearer = the session token read back from the file); `TestRevokeRequestShape` (github_test.go) |
| `stopped 'session-stop without revoke'` — a Recipe without `scm_revoke` tears down silently                                      | n/a: every Forge carries Revoke by interface; the honest twin is `TestSessionStopFailedRevoke` — one stderr line, the cleanup continues anyway             |
| “the second session-stop” — one stderr line, exit 0                                                                              | `TestSessionStopLiveSession` (second call) + `TestSessionStopClosed`/“no session dir”                                                                      |
| “session-stop with no runtime dir” — one line, exit 0                                                                            | `TestSessionStopClosed`/“no runtime dir”                                                                                                                   |
| `session-stop ../../..` — the pid guard wins, the runtime dir survives                                                           | `TestSessionStopClosed`/pid `../../..` + `TestSessionStopBadPidUntouched`                                                                                  |

## status with no session

| Selftest assertion                                                | Go twin                                                                                                                                               |
| ----------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- |
| “status with no runtime dir” — exit 1, one line                   | `TestStatusClosed`/“no runtime dir” (main_test.go)                                                                                                    |
| “status with no sessions”                                         | `TestStatusClosed`/“no sessions”                                                                                                                      |
| `status 999999` — an explicit pid with no session                 | `TestStatusClosed`/“pid with no session”                                                                                                              |
| `status ../../..` — exit 1, one line                              | `TestStatusClosed`/“pid is not a pid”                                                                                                                 |
| “status printed the token value” — no output ever carries a token | `TestStatusLiveSession` and `TestStatusNewestSession` both assert the token value never appears; `printStatus` never reads token content (session.go) |

## What the Go suite pins beyond the selftest

The selftest never exercised these; the Go tests do, so the safety net
is at least as tight as the shell's: the usage/exit-2 table and the
hidden `_refresher` (`TestUsageErrorsExit2`, `TestRefresherHiddenFromUsage`);
pid guards on every command (`TestSessionStartPidGuard`, `TestSessionStopClosed`,
`TestRefresherShape`); unset/empty/unwritable `XDG_RUNTIME_DIR`
(`TestSessionStartRuntimeDir`); params written before the secret, a
failed secret write removing the params, and a partial write healing
(`TestFillWritesParamsBeforeSecret`, `TestFailedSecretWriteRemovesParams`,
`TestPartialWriteHeals`); the slug parse — both remote forms, the
.git suffix dropped, malformed urls closing the Gate
(`TestHostAndSlugFromURL`); the mint request shape — RS256 JWT, `iss` =
App ID, exactly the three promised permissions, the one owner/name in
`repositories`, no `repository_ids`
(`TestMintRequestShape`); a repo the installation does not cover
failing the mint with GitHub's own 422
(`TestSessionStartFailedMint`/“server 422”); a stale refresher pid skipped silently
(`TestSessionStopStaleRefresherPid`); a token file whose Host has no
forge (`TestSessionStopNoForge`); a remote changed mid-session
(`TestRefresherChildRemoteChanged`); a same-pid restart killing the old
Refresher (`TestRefresherChildRestart`); the one-absolute-deadline wake
(`TestRefresherDeadline`); the dead-Refresher dash, expired `0m`, and a
non-integer expiry reading `-` (`TestStatusDeadRefresher`,
`TestStatusExpired`); and one-line token files from both writers
(`TestWriteSessionFiles`, `TestRefresherChildLifecycle`).

## The sandbox contract

No shell-selftest twin exists for these rows: the shell era had no
sandbox contract. The tests are all in `sandbox_test.go`, all _added_.

| New test                      | What it pins                                                                   |
| ----------------------------- | ------------------------------------------------------------------------------ |
| `TestAIUsageGrantEnv` _added_ | `PERMINT_GRANT` answers `ai-usage` without listing; other pids keep their path |
| `TestGrantEnvMissing` _added_ | a set but missing Grant fails loud, never a misleading "no session"            |
| `TestStatusGrantEnv` _added_  | `status` completes from the Grant's dir: Host from its name, expiry, pid       |
| `TestDiscoveryDenied` _added_ | a denied listing surfaces as a permission error, not a silent "no session"     |
