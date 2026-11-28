# Serve the session token from a per-session Service, not nono's credential proxy

nono ships a credential route (a reverse proxy with phantom tokens)
that would make token exposure zero, but the proxy, its TTL cache, and
the endpoint rules would be nono's, not permint's. We run our own
per-session Service on a unix socket and hand the sandbox the raw
session token on each Fetch instead: one CLI, one socket, one grant,
with the mint, idle-kill, and cap policy owned by permint.

Considered and rejected: the nono credential route (zero exposure,
less control over policy and endpoints); the v1 file Grant (token at
rest for the whole session, at a stable path).

Consequences: an injected process can Fetch and ship a token. Accepted
deliberately — bounded by the Repo scope, the idle-kill window, and
the mint cap.
