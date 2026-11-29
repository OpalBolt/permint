#!/usr/bin/env bash
# permint live demo: the spec's Check, in person.
#
# A throwaway enrolled repo, a real Service, real Bitwarden and
# api.github.com. The Check walks one Session end to end: session-start,
# a git push with no token effort (the wired helper Fetches from the
# pre-warmed Cache), the gh composition, a call against a different repo
# that fails — the Repo scope holds — and, one minute later, the Cache
# window ending while the live token still serves, the idle 401 on the
# held token, the next helper push failing with the one-line fix, and
# the recovery: permint login, then the same push minting fresh. The
# error tour comes first — permint's closed paths, nothing written. A
# failed mint
# is not a failed demo: the one-line error the first Fetch prints is
# exactly the behavior worth seeing.
#
# The LIVE run is the operator's: it mints real
# tokens, pushes a demo branch to the origin repo (and deletes it), and
# idles about 75 seconds. Every step's expected outcome is narrated in
# the note lines — follow the Check against the output.

set -u

repo=$(cd "$(dirname "$0")/.." && pwd)
bin="$repo/permint"
pid=$((4000000 + RANDOM % 90000)) # stand-in launcher pid; no live Session lives here
dead_pid=999983                   # a pid with no Session, for the stop error
demo_root=$(mktemp -d)
demo_repo="$demo_root/permint-demo-repo"
sessdir="${XDG_RUNTIME_DIR:-/nonexistent}/permint/sessions/$pid"
demo_branch=permint-demo
scope_repo=octocat/Hello-World # a stable repo outside the Session's scope

step() { printf '\n=== %s ===\n' "$*"; }
note() { printf '    %s\n' "$*"; }
run() {
	local rc
	printf '\n$ %s\n' "$*"
	"$@"
	rc=$?
	printf '[exit %d]\n' "$rc"
	return "$rc"
}

# masked prints the held token the way status never does — first 8 and
# last 4 only, so no step of this demo ever prints a token value.
masked() {
	printf '%s…%s' "${1:0:8}" "${1: -4}"
}

# repo_view makes one live GET to the repos endpoint and prints the
# HTTP status with the repo's name or GitHub's message — the raw-API
# form of the Check's gh composition, so the demo needs no gh. The
# token value rides only in the header, never the output.
repo_view() {
	local auth=()
	if [ -n "$2" ]; then auth=(-H "Authorization: Bearer $2"); fi
	local resp code body
	resp=$(curl -sS --max-time 15 -w '\n%{http_code}' \
		"https://api.github.com/repos/$1" \
		-H "Accept: application/vnd.github+json" \
		"${auth[@]}") || return 1
	code=${resp##*$'\n'}
	body=${resp%$'\n'*}
	printf '    HTTP %s — ' "$code"
	local out
	if out=$(printf '%s' "$body" | grep -o -m1 '"full_name": *"[^"]*"'); then
		printf '%s\n' "$(printf '%s' "$out" | cut -d'"' -f4)"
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

step "2. preflight — what the first Fetch needs"
printf '    XDG_RUNTIME_DIR: %s\n' "${XDG_RUNTIME_DIR:-<unset>}"
printf '    BW_SESSION: %s\n' "${BW_SESSION:+set}${BW_SESSION:-unset}"
origin=$(git -C "$repo" remote get-url origin 2>/dev/null) ||
	origin=https://github.com/OpalBolt/permint.git
printf '    origin: %s\n' "$origin"
# the slug is the repo the Session's token is scoped to — the repo the
# demo pushes to; both origin url forms yield owner/name
case $origin in
*://*)
	slug=${origin#*://}
	slug=${slug#*/}
	;;
*:*) slug=${origin#*:} ;;
*) slug=$origin ;;
esac
slug=${slug%.git}
# the demo's pushes all go over https, whatever scheme origin uses —
# that is the only transport the credential helper and the held-token
# URL speak
https_url="https://github.com/$slug.git"
if command -v bw >/dev/null; then
	if [ -z "${BW_SESSION:-}" ]; then
		note "BW_SESSION is unset; the first Fetch's own 'bw unlock' child gets no TTY,"
		note "so unlock here once — the Fetches below then run with it:"
		if key=$(bw unlock --raw); then
			export BW_SESSION="$key"
			note "BW_SESSION set for this demo"
		else
			note "unlock failed — the first Fetch will show its one-line error"
		fi
	fi
else
	note "bw is not on PATH — the first Fetch will show its one-line error"
fi

step "3. error tour — the closed paths (nothing is written)"
note "a throwaway repo, enrolled except for the token source:"
git init -q "$demo_repo"
git -C "$demo_repo" remote add origin "$origin"
mkdir -p "$demo_repo/.scratch"
printf 'token source: bogus\n' >"$demo_repo/.scratch/projectinfo.md"

run "$bin" session-start "$pid" "$demo_repo"
note "a closed Gate is a tokenless launch: exit 0, nothing on stdout, no Service"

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
note "still a tokenless launch — a broken runtime dir is never a failed launch"

step "6. session-start — the Service, on one-minute idle and Cache windows"
note "PERMINT_IDLE_KILL=1 and PERMINT_CACHE_WINDOW=1 shrink both windows to"
note "one minute, so the beats below stay inside a demo; the Service reads"
note "them at spawn. session-start pre-warms the Cache first — the same pull"
note "the Login uses, inside session-start's own short life — and spawns the"
note "Service without BW_SESSION: it never holds the Unlock key:"
run env PERMINT_IDLE_KILL=1 PERMINT_CACHE_WINDOW=1 "$bin" session-start "$pid" "$demo_repo"
note "the printed Grant is the Service's socket. Inside the Session dir:"
ls -l "$sessdir"
note "grant.sock, service.pid, service.log — three files, none a token:"
note "the token lives in the Service's memory, minted on the first Fetch"
note "the secrets/ cache dir already holds the pre-warmed Cache"

step "7. the free push"
note "the launch wiring, all environment: the Grant plus git's credential"
note "helper pointed at the built binary — no file writes, no token effort:"
export PERMINT_GRANT="$sessdir/grant.sock"
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0=credential.helper
export GIT_CONFIG_VALUE_0="!$bin _credential"
git -C "$demo_repo" remote set-url origin "$https_url"
git -C "$demo_repo" add -A
git -C "$demo_repo" -c user.name=permint-demo -c user.email=permint-demo@example.com \
	commit -qm "permint demo commit"
run "$bin" status "$pid"
note "Token: none — no token until something Fetches; now push, needing nothing:"
if run env GIT_TERMINAL_PROMPT=0 git -C "$demo_repo" push origin "HEAD:refs/heads/$demo_branch"; then
	note "no token was ever typed or exported — the wired helper fetched mid-push"
	run "$bin" status "$pid"
	note "Token: live, Mints: 1 — the push's own helper Fetch did the minting"
	run git -C "$demo_repo" push origin --delete "$demo_branch"
	note "the demo branch is gone again; the operator's repo stays clean"
else
	run "$bin" status "$pid"
	note "a failed Fetch is not a failed demo: when permint cannot mint, the"
	note "helper prints one loud line and the push fails. Fix what it names"
	note "(bw item, BW_SESSION, network) and rerun: mise run demo"
	exit 0
fi

step "8. the composition — gh on the Session token"
if command -v gh >/dev/null; then
	# shellcheck disable=SC2016 # the printed command form is the narration
	printf '\n$ GH_TOKEN="$(permint token)" gh repo view %s\n' "$slug"
	if GH_TOKEN="$("$bin" token)" gh repo view "$slug"; then
		note "gh never holds the token — each call Fetches fresh into GH_TOKEN"
	fi
else
	note "gh is not on PATH — the same call in raw curl form, one GET:"
	# shellcheck disable=SC2016 # the printed command form is the narration
	printf '\n$ curl api.github.com/repos/%s   (Authorization: Bearer $(permint token))\n' "$slug"
	repo_view "$slug" "$("$bin" token)"
	note "the token rode only in the header; the reply names the repo"
fi

step "9. the Repo scope holds"
note "the same call against a repo the Session was never opened for:"
if command -v gh >/dev/null; then
	# shellcheck disable=SC2016 # the printed command form is the narration
	printf '\n$ GH_TOKEN="$(permint token)" gh repo view %s\n' "$scope_repo"
	if GH_TOKEN="$("$bin" token)" gh repo view "$scope_repo"; then
		note "unexpected: the other repo answered — the Repo scope did not hold"
	else
		note "404 — GitHub hides a repo the token cannot reach: exactly one repo, no more"
	fi
else
	printf '\n$ curl api.github.com/repos/%s   (with the Session token)\n' "$scope_repo"
	repo_view "$scope_repo" "$("$bin" token)"
	note "404 Not Found — the token reaches exactly one repo, the origin's"
fi

step "10. the idle kill and the Cache window"
run "$bin" status "$pid"
t=$("$bin" token)
note "the live token, held in this shell and masked — a shipped copy:"
printf '    %s\n' "$(masked "$t")"
printf '    secrets dir: '
ls "${XDG_RUNTIME_DIR:-/nonexistent}/permint/secrets" 2>/dev/null || true
note "sleep 75 — no Fetch for longer than the one-minute idle and Cache windows:"
sleep 75
run "$bin" status "$pid"
printf '    secrets dir: '
ls "${XDG_RUNTIME_DIR:-/nonexistent}/permint/secrets" 2>/dev/null || true
note "the Cache is gone — the window ended and the Service's monitor unlinked it"
note "Token: none, Session still running — the Service idle-killed the token:"
note "revoked at GitHub, not just dropped from memory"
git -C "$demo_repo" remote set-url origin "https://x-access-token:${t}@github.com/${slug}.git"
printf '\n$ git push origin HEAD:refs/heads/%s   (carrying the held token %s…%s in the URL)\n' \
	"$demo_branch" "${t:0:8}" "${t: -4}"
if env GIT_TERMINAL_PROMPT=0 git -C "$demo_repo" -c credential.helper= \
	push origin "HEAD:refs/heads/$demo_branch" 2>&1; then
	note "unexpected: the held token still worked — the idle window has not"
	note "passed; wait a minute and rerun"
else
	note "401 — the shipped copy is dead: the idle kill revoked it at GitHub"
fi
git -C "$demo_repo" remote set-url origin "$https_url"
note "the next helper push has no Cache to mint from:"
if run env GIT_TERMINAL_PROMPT=0 git -C "$demo_repo" push origin "HEAD:refs/heads/$demo_branch"; then
	note "unexpected: the push succeeded — the Cache was not expired"
else
	note "the Fetch answered 'Bitwarden cache expired — run permint login':"
	note "the fix is one command"
fi
run "$bin" login "$demo_repo"
note "the Login pre-warmed the Cache, holding the Unlock key only for the pull"
if run env GIT_TERMINAL_PROMPT=0 git -C "$demo_repo" push origin "HEAD:refs/heads/$demo_branch"; then
	run "$bin" status "$pid"
	note "Token: live, Mints: 2 — the resumed push minted a fresh one"
	run git -C "$demo_repo" push origin --delete "$demo_branch"
fi

step "11. session-stop — revoke, kill, clean"
note "the Service's own revoke: the STOP reply landing means the token is dead"
note "at GitHub, then the Service dies and the Session dir goes with it"
run "$bin" session-stop "$pid"
ls -l "$sessdir" 2>&1 || true
run "$bin" status "$pid"
note "no Session, no Grant, no token — the launch ends cleaner than it started"

step "done"
note "any live Session was stopped; the throwaway repo is removed"
