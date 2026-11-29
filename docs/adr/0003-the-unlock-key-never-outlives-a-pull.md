# The Unlock key never outlives a pull

`BW_SESSION` — the `bw unlock --raw` output — decrypts the whole
vault, not just the Minting secret. permint holds it only in memory,
only in short-lived commands (Login, session-start's pre-warm), only
for the seconds of a pull. session-start strips it from the Service
child's environment. Bitwarden's own docs tell users to export
`BW_SESSION`; we deviate on purpose.

Consequences: a Session that crosses its Cache window goes tokenless
until a Login refreshes the Cache. The failed re-Mint waits for the
next Fetch's fresh Mint, so the Session survives. Destruction of the
key is process exit plus dropped references, not memory zeroing — Go
strings cannot be zeroed reliably.
