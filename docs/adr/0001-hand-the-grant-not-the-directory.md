# Hand the Grant to the sandbox, never the directory

Inside a nono sandbox, read grants are per-file, so permint's session
discovery — listing `sessions/` — is denied, and `ai-usage`/`status`
answered "no session" even with a live, readable token. We decided
permint defines an integration contract for launchers instead: export
the Grant path in `PERMINT_GRANT` and grant the sandbox read on exactly
that Session's token file, expiry, and refresher pid; permint then uses
the env var directly instead of listing. nono is the reference example
(`--read-file`, in the README's sandbox section). Granting `--read` on
`sessions/` was rejected: it would expose every other session's token
file on the machine.
