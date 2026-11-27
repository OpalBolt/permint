#!/usr/bin/env bash
# permint live demo: one Session's whole life, in person.
#
# The error tour comes first — permint's closed paths, no Bitwarden, no
# GitHub, nothing written. Then a live mint on a throwaway enrolled
# repo: real Bitwarden, real api.github.com, one real 1h token, then
# status and the agent's ai-usage, then the revoke. A failed mint is
# not a failed demo: the one-line error it prints is exactly the
# behavior worth seeing.
#
# --issue (mise run demo -- --issue) proves the token live: an issue
# write fails before the mint, succeeds with the minted token, and
# fails again with the same token after the revoke.

set -u

want_issue=0
for arg in "$@"; do
	case $arg in
	--issue) want_issue=1 ;;
	*)
		printf 'unknown demo option: %s\n' "$arg" >&2
		exit 2
		;;
	esac
done

repo=$(cd "$(dirname "$0")/.." && pwd)
bin="$repo/permint"
pid=$((4000000 + RANDOM % 90000)) # stand-in launcher pid; no live Session lives here
dead_pid=999983                   # a pid with no Session, for the stop error
demo_root=$(mktemp -d)
demo_repo="$demo_root/permint-demo-repo"
sessdir="${XDG_RUNTIME_DIR:-/nonexistent}/permint/sessions/$pid"

step() { printf '\n=== %s ===\n' "$*"; }
note() { printf '    %s\n' "$*"; }
run() {
	printf '\n$ %s\n' "$*"
	"$@"
	printf '[exit %d]\n' "$?"
}

# issue_post makes one live POST to the repo's issues endpoint and
# prints the HTTP status with the issue url or GitHub's message — the
# --issue proof. The token value rides only in the header, never the
# output.
issue_post() {
	local auth=()
	if [ -n "$1" ]; then auth=(-H "Authorization: Bearer $1"); fi
	local resp code body
	resp=$(curl -sS --max-time 15 -w '\n%{http_code}' -X POST \
		"https://api.github.com/repos/$slug/issues" \
		-H "Accept: application/vnd.github+json" \
		"${auth[@]}" \
		-d "{\"title\":\"permint demo — token proof $(date -u '+%Y-%m-%d %H:%M UTC')\",\"body\":\"Created by the permint live demo with a Session token scoped to this repo; the token is revoked right after. Safe to close.\"}") || return 1
	code=${resp##*$'\n'}
	body=${resp%$'\n'*}
	printf '    HTTP %s — ' "$code"
	local out
	if out=$(printf '%s' "$body" | grep -o -m1 '"html_url": *"[^"]*"'); then
		printf 'created: %s\n' "$(printf '%s' "$out" | cut -d'"' -f4)"
	elif out=$(printf '%s' "$body" | grep -o -m1 '"message": *"[^"]*"'); then
		printf '%s\n' "$(printf '%s' "$out" | cut -d'"' -f4)"
	else
		printf '\n'
	fi
}

# however the demo ends, the Session is stopped and the throwaway repo
# removed — the same best-effort contract session-stop gives a launch.
cleanup() {
	if [ -d "$sessdir" ]; then "$bin" session-stop "$pid" >/dev/null 2>&1; fi
	rm -rf "$demo_root"
}
trap cleanup EXIT

step "1. build"
(cd "$repo" && go build -o permint ./cmd/permint) || exit 1

step "2. preflight — what a mint needs"
printf '    XDG_RUNTIME_DIR: %s\n' "${XDG_RUNTIME_DIR:-<unset>}"
printf '    BW_SESSION: %s\n' "${BW_SESSION:+set}${BW_SESSION:-unset}"
origin=$(git -C "$repo" remote get-url origin 2>/dev/null) ||
	origin=https://github.com/OpalBolt/permint.git
printf '    origin: %s\n' "$origin"
# the slug is the repo the minted token is scoped to — where an issue
# proof must write; both origin url forms yield owner/name
case $origin in
*://*)
	slug=${origin#*://}
	slug=${slug#*/}
	;;
*:*) slug=${origin#*:} ;;
*) slug=$origin ;;
esac
slug=${slug%.git}
if command -v bw >/dev/null; then
	if [ -z "${BW_SESSION:-}" ]; then
		note "BW_SESSION is unset; permint's own 'bw unlock' child gets no TTY,"
		note "so unlock here once — the mint below then runs with it:"
		if key=$(bw unlock --raw); then
			export BW_SESSION="$key"
			note "BW_SESSION set for this demo"
		else
			note "unlock failed — the mint will show its one-line error"
		fi
	fi
else
	note "bw is not on PATH — the mint will show its one-line error"
fi

step "3. error tour — the closed paths (nothing is written)"
note "a throwaway repo, enrolled except for the token source:"
git init -q "$demo_repo"
git -C "$demo_repo" remote add origin "$origin"
mkdir -p "$demo_repo/.scratch"
printf 'token source: bogus\n' >"$demo_repo/.scratch/projectinfo.md"

run "$bin" session-start "$pid" "$demo_repo"
note "a closed Gate is a tokenless launch: exit 0, nothing on stdout"

run "$bin" session-start not-a-pid "$demo_repo"
note "a non-pid never reaches a path"

run "$bin" status
note "no pid → the newest Session, never a token value (exit 1 when there is none)"

run "$bin" ai-usage
note "the agent's probe: the full guide with a live Session,"
note "the one line that names the cause without one (exit 1)"

run "$bin" session-stop "$dead_pid"
note "cleanup never fails a launch: exit 0"

step "4. enroll"
printf 'token source: permint\n' >"$demo_repo/.scratch/projectinfo.md"
note "the Gate reads two things: .scratch/projectinfo.md and the origin remote —"
note "an empty repo carrying both is fully enrolled, no clone needed"

step "5. open Gate, gone runtime"
run env -u XDG_RUNTIME_DIR "$bin" session-start "$pid" "$demo_repo"
note "still a tokenless launch — a broken runtime dir is never a mint failure"

step "6. the live mint"
note "Bitwarden item 'permint/github.com' → api.github.com:"
if [ "$want_issue" = 1 ]; then
	printf '\n$ curl -X POST api.github.com/repos/%s/issues   (no token yet)\n' "$slug"
	issue_post ""
	note "no token, no write — now mint one:"
fi
run "$bin" session-start "$pid" "$demo_repo"

token_file=
for f in "$sessdir"/*.token; do
	if [ -f "$f" ]; then token_file=$f; fi
done

# a mint failure still leaves the empty sessions/<pid> dir behind —
# createRuntime runs before the mint — so the token file is the signal
if [ -n "$token_file" ]; then
	step "7. the Session"
	ls -l "$sessdir"
	t=$(cat "$token_file")
	printf '    token (masked; the full value is the 0600 file, %d chars): %s…%s\n' \
		"${#t}" "${t:0:8}" "${t: -4}"
	printf '    expiry: %s\n' "$(date -u -d "@$(cat "$sessdir/expiry")" '+%H:%M UTC %Y-%m-%d')"
	note "the Vault's cache beside it — warm now, later launches never touch Bitwarden:"
	ls -l "${XDG_RUNTIME_DIR}/permint/secrets" 2>/dev/null
	if [ -f "$sessdir/refresher.pid" ]; then
		note "the Refresher pid $(cat "$sessdir/refresher.pid") is asleep — it wakes"
		note "at expiry minus 10 minutes and re-mints; status reports all of it:"
	fi
	run "$bin" status "$pid"
	run "$bin" ai-usage "$pid"
	note "the agent's half of the contract: the Grant path and the write recipe —"
	note "the --issue proof below follows that recipe, with curl so it needs no gh"
	if [ "$want_issue" = 1 ]; then
		printf '\n$ curl -X POST api.github.com/repos/%s/issues   (with the minted token)\n' "$slug"
		issue_post "$t"
		note "one real issue lands on $slug per --issue run — close or delete it as you like"
	fi

	step "8. session-stop — revoke, kill, clean"
	note "a live DELETE to api.github.com carrying the token itself:"
	run "$bin" session-stop "$pid"
	note "the token is dead at GitHub now, not just gone from disk"
	run "$bin" status "$pid"
	if [ "$want_issue" = 1 ]; then
		printf '\n$ curl -X POST api.github.com/repos/%s/issues   (the SAME token, post-revoke)\n' "$slug"
		issue_post "$t"
		note "the token that just created the issue is now dead: 401 Bad credentials"
	fi
else
	note "the mint failed — that one line above is permint's whole failure report."
	note "fix what it names (bw item, BW_SESSION, network) and rerun: mise run demo"
fi

step "done"
note "any live Session was stopped; the throwaway repo is removed"
