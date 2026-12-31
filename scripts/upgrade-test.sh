#!/usr/bin/env bash
# Checks that an upgrade keeps what the previous release made. It runs twice against the
# running Studio, with the same data directory:
#
#   before  under the previous release: adds a provider and the default teammate, as setup does,
#           with two facts in its memory, and, where VMs boot, creates a sandbox and writes a file into its workspace
#   after   under the new build: the teammate is still there, and it and the environment moved
#           into git with all they had, and stay out once moved back; the sandbox still runs and its
#           agent, reconnected, reads the file; it stops and starts again with the file; a
#           fork of it has the file too; both are deleted
#
# With FULL=true, on a Unix host whose ~/.ssh/config the test may change (CI's), both phases
# also check over SSH what updates of microsandbox broke before: the guest's network and its
# limits, a CPU and memory change on the running VM, suspend and resume, checkpoints, a larger
# disk, a rebase, requests cut off halfway, and Studio's restart beside a running VM. A second
# sandbox stays suspended through the upgrade. Each check runs under the previous release first,
# so one that fails there says the test is wrong, not the new build.
#
# Each phase first checks that the running Studio is the version of $STUDIO, so an upgrade
# that didn't restart Studio fails here. The smoke workflow runs it around the upgrade on each
# host OS; macOS runners can't boot VMs, so there BOOT=false and only the teammate is checked.
#
#   STUDIO=path/to/studio [ADDR=127.0.0.1:7878] [BOOT=true] [FULL=false] scripts/upgrade-test.sh before|after
set -euo pipefail

studio=${STUDIO:?set STUDIO to the studio binary}
addr=${ADDR:-127.0.0.1:7878}
boot=${BOOT:-true}
full=${FULL:-false}
work=${UPGRADE_DIR:-${RUNNER_TEMP:-/tmp}/upgrade-test}
base="http://$addr"
jar="$work/cookies"
mkdir -p "$work"

say() { printf '%s\n' "$*"; }
fail() {
	printf '::error::%s\n' "$*" >&2
	exit 1
}

# Every call names the address, so the test only ever reaches the Studio it is meant for.
st() { "$studio" -addr "$addr" "$@"; }

# The native jq.exe of the Windows runners ends its lines with CRLF.
jq() { command jq "$@" | tr -d '\r'; }

# api METHOD PATH [curl arguments] calls Studio's API with the session login made. A script's
# request has no Origin header, which the API's cross-site guard lets through.
api() {
	local method=$1 path=$2
	shift 2
	curl -fsS -b "$jar" -X "$method" "$@" "$base$path"
}

# retry DESCRIPTION COMMAND... runs the command until it works, for up to five minutes: a
# sandbox's agent takes a while to connect after a boot or a Studio restart.
retry() {
	local what=$1
	shift
	for _ in $(seq 1 60); do
		"$@" 2>/dev/null && return 0
		sleep 5
	done
	fail "Couldn't $what in five minutes."
}

# login trades a one-time link for a session cookie, as the web UI does with the link's
# fragment, and checks that the running Studio is $STUDIO's version.
login() {
	local link want running
	link=$(st login-url)
	curl -fsS -c "$jar" -H 'Content-Type: application/json' \
		-d "{\"token\":\"${link##*#studio-login=}\"}" "$base/api/auth/exchange"
	want=$(st version | awk 'NR == 1 { print $2 }')
	running=$(api GET /api/system/updates | jq -r .current)
	[ "$running" = "$want" ] || fail "Studio $running is running, not $want of $studio."
	say "Studio $running is running."
	env=$(api GET /api/environments | jq -r '.[0].id // empty')
	[ -n "$env" ] || fail "Studio lists no environment."
}

sandbox_id() {
	api GET "/api/environments/$env/sandboxes" | jq -r --arg n "$1" '.[] | select(.name == $n) | .id'
}

# shellcheck disable=SC2317 # run through retry
upload_marker() {
	api POST "/api/environments/$env/sandboxes/$1/files?name=upgrade-marker.txt&conflict=replace" \
		-H 'Content-Type: application/octet-stream' --data-binary "@$work/marker" >/dev/null
}

# shellcheck disable=SC2317 # run through retry
read_marker() {
	api GET "/api/environments/$env/sandboxes/$1/files/content?path=upgrade-marker.txt" | jq -er .data | base64 -d >"$work/read"
}

# check_marker SANDBOX NAME checks that the sandbox's workspace has the file before wrote.
check_marker() {
	retry "read upgrade-marker.txt of $2" read_marker "$1"
	[ "$(cat "$work/read")" = "$(cat "$work/marker")" ] ||
		fail "upgrade-marker.txt of $2 says \"$(cat "$work/read")\", not \"$(cat "$work/marker")\"."
	say "$2 has the file the previous release wrote."
}

# guest SANDBOX_NAME COMMAND runs a command in the sandbox as its agent user, over SSH.
guest() {
	local name=$1
	shift
	timeout 120 ssh -n -o BatchMode=yes -o ConnectTimeout=60 "$name.studio" "$@"
}

view() { api GET "/api/environments/$env/sandboxes/$1"; }

put() { api "$1" "/api/environments/$env/sandboxes/$2" -H 'Content-Type: application/json' -d "$3"; }

# settled SANDBOX WHAT GENERATION waits until the rebase or disk resize that replaces the VM of
# that generation is done, and fails when it failed.
settled() {
	local v state
	for _ in $(seq 1 150); do
		v=$(view "$1")
		state=$(jq -r '.progress.state // empty' <<<"$v")
		[ "$state" = failed ] && fail "$2 failed: $(jq -r .progress.error <<<"$v")"
		if [ -z "$state" ] && [ "$(jq -r .generation <<<"$v")" -gt "$3" ] && [ "$(jq -r .status <<<"$v")" = running ]; then
			return 0
		fi
		sleep 4
	done
	fail "$2 wasn't done in ten minutes: $(jq -c '{status, generation, progress}' <<<"$v")"
}

# shellcheck disable=SC2317 # run through retry
stopped() {
	[ "$(view "$1" | jq -r .status)" = stopped ] || st stop "$2" || [ "$(view "$1" | jq -r .status)" = stopped ]
}

# shellcheck disable=SC2317 # run through retry
fork_docker() { put POST "$1/fork" "{\"name\":\"$2\",\"docker\":true}" >/dev/null; }

boot_id() { guest "$1" cat /proc/sys/kernel/random/boot_id; }

# same_boot NAME FILE checks that the sandbox still runs the VM whose boot ID the file has.
same_boot() {
	local now
	now=$(boot_id "$1")
	if [ -z "$now" ] || [ "$now" != "$(cat "$2")" ]; then
		fail "$1 was booted again: boot ID $now, before $(cat "$2")."
	fi
	say "$1 still runs the same VM."
}

check_home() {
	[ "$(guest "$1" cat /home/agent/home-marker)" = home ] || fail "The home of $1 lost its file."
	say "$1 has its home."
}

# check_disks NAME checks the files outside the workspace: the home's, and Docker's volume.
check_disks() {
	check_home "$1"
	# shellcheck disable=SC2016 # the guest expands it
	guest "$1" 'for i in $(seq 1 60); do docker volume inspect upgrade-volume >/dev/null 2>&1 && exit 0; sleep 1; done; docker volume ls; exit 1' ||
		fail "Docker in $1 doesn't have its volume."
	say "$1 has its Docker volume."
}

# cut_off SECONDS METHOD PATH calls Studio's API and leaves after SECONDS; it fails when the answer,
# or an error, came before.
cut_off() {
	local code=0
	api "$2" "$3" --max-time "$1" >/dev/null 2>&1 || code=$?
	[ "$code" = 28 ] # curl's exit status for a timeout
}

# blocked NAME COMMAND: the command fails in the guest by itself, rather than for want of the
# program, the connection to the guest or its time.
blocked() {
	local code=0
	guest "$1" "$2" 2>/dev/null || code=$?
	case $code in
	0) return 1 ;;
	124 | 126 | 127 | 255) fail "$1 couldn't run a network check (exit status $code): $2" ;;
	esac
}

# check_network NAME: with the level locked and unanswered hosts denied, the guest reaches the
# hosts a rule allows and no other, by name, by address or through a resolver of its own.
check_network() {
	guest "$1" 'curl -fsS --max-time 60 -o /dev/null https://example.com' || fail "$1 can't reach example.com, which a rule allows."
	blocked "$1" 'curl -fsS --max-time 20 -o /dev/null https://example.org' || fail "$1 reached example.org, which no rule allows."
	blocked "$1" 'curl -fsSk --max-time 20 -o /dev/null https://1.1.1.1' || fail "$1 reached 1.1.1.1, which no rule allows."
	guest "$1" 'dig +time=5 +tries=3 +short example.com | grep -q "^[0-9]"' || fail "$1 can't ask its own resolver with dig."
	blocked "$1" 'dig +tcp +time=5 +tries=1 +short example.com @1.1.1.1 | grep -q "^[0-9]"' || fail "$1 asked a resolver of its own over TCP."
	# Three large downloads at once; npm checks each against the registry's checksum.
	# shellcheck disable=SC2016 # the guest expands it
	guest "$1" 'set -e; d=$(mktemp -d); cd "$d"; p=; for i in 1 2 3; do mkdir $i; (cd $i && npm pack --silent --cache "$d/cache$i" typescript@5.9.2 >/dev/null) & p="$p $!"; done; for i in $p; do wait $i; done; cmp 1/*.tgz 2/*.tgz; cmp 1/*.tgz 3/*.tgz; rm -rf "$d"' ||
		fail "$1 couldn't download three packages at once."
	say "$1 reaches what the rules allow, and nothing else."
}

# check_ssh_copy NAME sends 64 MB in and reads it back.
check_ssh_copy() {
	[ -f "$work/big" ] || head -c 67108864 /dev/urandom >"$work/big"
	timeout 300 ssh -o BatchMode=yes "$1.studio" 'cat >/tmp/big' <"$work/big"
	timeout 300 ssh -n -o BatchMode=yes "$1.studio" 'cat /tmp/big; rm /tmp/big' | cmp - "$work/big" || fail "64 MB through SSH came back changed."
	say "64 MB went into $1 and back."
}

# lifecycle NAME puts the running sandbox through all that replaces, pauses or changes its VM.
lifecycle() {
	local name=$1 id v gen cp home
	id=$(sandbox_id "$name")
	boot_id "$name" >"$work/boot-now"

	v=$(put PUT "$id/resources" '{"cpus":3,"memoryMiB":3072}')
	[ "$(jq -r '.applied | .cpus + " " + .memoryMiB' <<<"$v")" = "live live" ] || fail "3 CPUs and 3 GB aren't live: $(jq -c .applied <<<"$v")"
	# shellcheck disable=SC2016 # the guest expands it
	retry "see the third CPU in $name" guest "$name" '[ "$(nproc)" = 3 ]'
	# shellcheck disable=SC2016 # the guest expands it
	retry "see the added memory in $name" guest "$name" '[ "$(awk "/MemTotal/ {print \$2}" /proc/meminfo)" -gt 2500000 ]'
	put PUT "$id/resources" '{"cpus":2,"memoryMiB":2048}' >/dev/null
	say "$name took CPUs and memory while running."

	st suspend "$name"
	st resume "$name"
	same_boot "$name" "$work/boot-now"

	cp=$(put POST "$id/checkpoints" "{\"name\":\"check-$phase\"}" | jq -r .id)
	check_marker "$id" "$name, after a checkpoint,"
	st checkpoints "$name"
	api DELETE "/api/environments/$env/sandboxes/$id/checkpoints/$cp"
	same_boot "$name" "$work/boot-now"

	# Requests whose client leaves halfway once left microsandbox's database locked for 30 minutes.
	# Studio answers most within 3 ms, so these leave after 1 to 3.
	local cut=0
	for i in $(seq 1 60); do
		cut_off "0.00$((i % 3 + 1))" GET /api/system/images && cut=$((cut + 1))
		cut_off "0.00$((i % 3 + 1))" GET "/api/environments/$env/sandboxes/$id/disks" && cut=$((cut + 1))
	done
	[ "$cut" -ge 10 ] || fail "Only $cut of 120 requests were cut off."
	say "$cut of 120 requests were cut off."
	# The API's own call, not st: killing a function in the background leaves its command running.
	cut_off 0.1 POST "/api/environments/$env/sandboxes/$id/stop" || fail "The stop of $name wasn't cut off."
	retry "stop $name after a stop that was cut off" stopped "$id" "$name"
	# Docker's data goes into a fork only when asked, and only from a stopped sandbox.
	# The stop that was cut off may still hold the sandbox for a moment, which refuses the fork.
	retry "fork $name with Docker's data" fork_docker "$id" "$name-docker"
	settled "$(sandbox_id "$name-docker")" "The fork of $name with Docker's data" 0
	check_disks "$name-docker"
	st rm "$name-docker" --yes
	st start "$name"
	check_marker "$id" "$name, stopped and started,"
	check_disks "$name"

	v=$(view "$id")
	gen=$(jq -r .generation <<<"$v")
	home=$(($(jq -r .homeMiB <<<"$v") + 1024))
	put PUT "$id/disks" "{\"homeMiB\":$home}" >/dev/null
	settled "$id" "The larger home disk of $name" "$gen"
	[ "$(view "$id" | jq -r .homeMiB)" = "$home" ] || fail "The home of $name isn't $home MiB."
	check_marker "$id" "$name, with a larger home,"
	check_disks "$name"

	gen=$(view "$id" | jq -r .generation)
	put POST "$id/rebase" '{"keepDocker":true}' >/dev/null
	settled "$id" "The rebase of $name" "$gen"
	check_marker "$id" "$name, rebased,"
	check_disks "$name"
	check_network "$name"

	boot_id "$name" >"$work/boot-now"
	st restart
	login
	retry "reach $name after Studio's restart" guest "$name" true
	same_boot "$name" "$work/boot-now"
	check_marker "$id" "$name, running through Studio's restart,"
}

# full_before prepares what the upgrade has to carry, and runs every check under the previous release.
full_before() {
	st ssh enable
	api PUT "/api/environments/$env/security-level" -H 'Content-Type: application/json' -d '{"level":"locked"}' >/dev/null
	st unknown deny
	st allow example.com
	st allow registry.npmjs.org
	# shellcheck disable=SC2016 # the guest expands it
	guest upgrade 'echo home >/home/agent/home-marker; for i in $(seq 1 60); do docker volume create upgrade-volume >/dev/null 2>&1 && exit 0; sleep 1; done; exit 1' ||
		fail "Couldn't make a Docker volume in the sandbox."
	check_network upgrade
	check_ssh_copy upgrade
	lifecycle upgrade
	st checkpoint upgrade before-upgrade
	boot_id upgrade >"$work/boot-upgrade"

	st create paused --cpus 1 --memory 1
	retry "write into the second sandbox" upload_marker "$(sandbox_id paused)"
	guest paused 'nohup sleep 86400 >/dev/null 2>&1 & echo home >/home/agent/home-marker'
	boot_id paused >"$work/boot-paused"
	st suspend paused
}

# full_after checks the VMs the previous release started, then runs every check under the new build.
full_after() {
	local id cp
	same_boot upgrade "$work/boot-upgrade"
	check_disks upgrade
	check_network upgrade
	check_ssh_copy upgrade

	id=$(sandbox_id paused)
	[ "$(view "$id" | jq -r .status)" = suspended ] || fail "The suspended sandbox is $(view "$id" | jq -r .status) after the upgrade."
	st resume paused
	same_boot paused "$work/boot-paused"
	guest paused 'pgrep -x sleep >/dev/null' || fail "The process of the suspended sandbox is gone."
	check_marker "$id" "The sandbox suspended through the upgrade"
	st rm paused --yes

	id=$(sandbox_id upgrade)
	cp=$(api GET "/api/environments/$env/sandboxes/$id/checkpoints" | jq -r '.[] | select(.name == "before-upgrade") | .id')
	[ -n "$cp" ] || fail "The previous release's checkpoint is gone."
	put POST "$id/checkpoints" '{"name":"after-upgrade"}' >/dev/null
	api DELETE "/api/environments/$env/sandboxes/$id/checkpoints/$cp"
	say "The new build took a checkpoint of the previous release's VM and removed its old one."
}

# where_stored says where the first teammate's and the environment's things are.
where_stored() {
	api GET "/api/environments/$env/teammates" | jq -r '.[0] | "\(.studioRepo) \(.settingsStorage) \(.memoryStorage)"'
	api GET /api/environments | jq -r '.[0].settingsStorage'
}

# shellcheck disable=SC2317 # run through retry
all_in_git() { [ "$(where_stored | tr '\n' ' ')" = "true repository repository repository " ]; }

# in_git: Studio moves what the previous release kept in its database into git by itself, two
# minutes after its start, and what is moved back stays back.
in_git() {
	local tm facts
	tm=$(api GET "/api/environments/$env/teammates" | jq -r '.[0].id')
	retry "see everything in git ($(where_stored | tr '\n' ' '))" all_in_git
	facts=$(api GET "/api/environments/$env/memory/facts?scope=teammate:$tm&status=active" | jq -r '.[].text')
	for text in "The staging port is eighty eighty" "Deploys run with make ship"; do
		grep -qF "$text" <<<"$facts" || fail "The teammate's memory lost \"$text\" on the way into git: $facts"
	done
	api GET "/api/environments/$env/teammates/$tm/repository" >/dev/null || fail "The teammate's repository can't be read."
	say "The teammate, its memory and the environment are in git."
	api PUT "/api/environments/$env/teammates/$tm/memory/storage" -H 'Content-Type: application/json' -d '{"storage":"database"}' >/dev/null
	sleep 15 # the change has Studio look again at once
	[ "$(where_stored | head -1)" = "true repository database" ] || fail "The memory moved back didn't stay back: $(where_stored)"
	say "Memory moved back stays back."
}

before() {
	login
	api POST "/api/environments/$env/providers" -H 'Content-Type: application/json' \
		-d '{"name":"Anthropic","kind":"anthropic_api","apiKey":"sk-ant-upgrade-test"}' >/dev/null
	# Since v0.29.0 a provider brings no teammate; the guided setup adds this one.
	api POST "/api/environments/$env/teammates/default" -H 'Content-Type: application/json' -d '{}' >/dev/null
	api GET "/api/environments/$env/teammates" | jq -r '.[0].name // empty' >"$work/teammate"
	[ -s "$work/teammate" ] || fail "Studio lists no teammate after adding the default one."
	say "Teammate: $(cat "$work/teammate")"
	local tm text
	tm=$(api GET "/api/environments/$env/teammates" | jq -r '.[0].id')
	for text in "The staging port is eighty eighty" "Deploys run with make ship"; do
		api POST "/api/environments/$env/memory/facts" -H 'Content-Type: application/json' \
			-d "{\"scope\":\"teammate:$tm\",\"kind\":\"fact\",\"text\":\"$text\"}" >/dev/null
	done
	[ "$boot" = true ] || return 0

	st create upgrade --cpus 2 --memory 2
	local id
	id=$(sandbox_id upgrade)
	printf 'written by studio %s at %s\n' "$(st version | awk 'NR == 1 { print $2 }')" "$(date -u +%FT%TZ)" >"$work/marker"
	retry "write upgrade-marker.txt into the sandbox" upload_marker "$id"
	check_marker "$id" "The sandbox"
	if [ "$full" = true ]; then full_before; fi
	return 0
}

after() {
	login
	api GET "/api/environments/$env/teammates" | jq -e --arg n "$(cat "$work/teammate")" 'any(.[]; .name == $n)' >/dev/null ||
		fail "The teammate $(cat "$work/teammate") is gone after the upgrade."
	say "The teammate is still there."
	st restore-data || fail "Studio can't list the copies of its data."
	if st restore-data no-such-copy.db 2>"$work/restore"; then fail "Studio put a copy back while it ran."; fi
	grep -q "Studio is running" "$work/restore" || fail "restore-data says \"$(cat "$work/restore")\", not that Studio is running."
	in_git
	[ "$boot" = true ] || return 0

	local id fork
	id=$(sandbox_id upgrade)
	[ -n "$id" ] || fail "The sandbox is gone after the upgrade."
	st show upgrade
	check_marker "$id" "The sandbox, running through the upgrade,"
	if [ "$full" = true ]; then full_after; fi

	# On Windows the previous release's guest, reconnected to a new Studio, can overrun its
	# 65-second shutdown ("supervisor did not stop in time"; Linux stops at once). Studio
	# stops the VM all the same, so that one error passes once the sandbox is stopped; the
	# guest the new build starts below has to stop cleanly.
	sleep 10
	if ! st stop upgrade 2>"$work/stop"; then
		cat "$work/stop" >&2
		grep -q "supervisor did not stop in time" "$work/stop" ||
			fail "The new build couldn't stop the sandbox."
		[ "$(api GET "/api/environments/$env/sandboxes/$id" | jq -r .status)" = stopped ] ||
			fail "The sandbox isn't stopped after its guest's shutdown overran."
		say "The previous release's guest overran its shutdown; Studio stopped its VM anyway."
	fi
	st start upgrade
	check_marker "$id" "The sandbox, stopped and started again by the new build,"
	if [ "$full" = true ]; then lifecycle upgrade; fi

	st fork upgrade upgrade-fork
	fork=$(sandbox_id upgrade-fork)
	[ -n "$fork" ] || fail "The fork isn't listed."
	check_marker "$fork" "Its fork"

	if [ "$full" = true ]; then check_home upgrade-fork; fi
	st rm upgrade-fork --yes
	st rm upgrade --yes
	if [ "$full" = true ] && grep -rhE "install operation in progress|database disk image is malformed|^fatal error:|^panic:" \
		"$SANDBOX_STUDIO_HOME/logs" "${RUNNER_TEMP:-$work}/studio.log" 2>/dev/null; then
		fail "Studio's log has the lines above."
	fi
	return 0
}

phase=${1:-}
case "$phase" in
before) before ;;
after) after ;;
*)
	printf 'usage: %s before|after\n' "$0" >&2
	exit 2
	;;
esac
