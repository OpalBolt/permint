# Remove the Cache actively, without a resident reaper

A Cache copy must die at its window end even when no Session runs.
Three independent layers do it: the Vault's LoadSecret removes an
expired Cache on touch (backstop), the live Service's monitor adds
the window end to its wake minimum, and a systemd user timer sweeps
with the hidden `_expire` command every ten minutes — linger on
headless servers. Worst case, a Cache dies ten minutes past its
window.

Considered and rejected: a resident reaper process, which fights the
per-Session Service shape (ADR-0002), and lazy-only removal, which
leaves the PEM past its window on idle machines — the
long-running-server case this exists for.
