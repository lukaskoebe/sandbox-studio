#!/bin/sh
# Offline test for install.sh: builds a fake release in a temporary directory, serves it
# through SANDBOX_STUDIO_DOWNLOAD_BASE=file://..., and checks that a good archive installs
# while a bad or missing checksum installs nothing.
#
#   sh scripts/test-install.sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d 2>/dev/null || mktemp -d -t test-install)
trap 'rm -rf "$tmp"' EXIT

version=v9.9.9
release="$tmp/release/$version"
mkdir -p "$release"

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d ' ' -f 1
	else
		shasum -a 256 "$1" | cut -d ' ' -f 1
	fi
}

# One archive per platform the release workflow builds for, so the test runs on any of them.
: >"$release/checksums.txt"
for platform in linux_amd64 linux_arm64 darwin_arm64; do
	name="sandbox-studio_${version}_$platform"
	mkdir -p "$tmp/build/$name"
	# Only ever this fake runs, so no test stops a Studio that is really running.
	# shellcheck disable=SC2016 # expanded by the fake, not here
	printf '#!/bin/sh\n[ "${1:-}" != restart ] || echo restarted >>"$STUDIO_TEST_CALLS"\necho "studio %s"\n' "$version" >"$tmp/build/$name/studio"
	chmod 755 "$tmp/build/$name/studio"
	app="$tmp/build/$name/studio-app"
	if [ "$platform" = darwin_arm64 ]; then
		# macOS gets the app as a bundle.
		mkdir -p "$tmp/build/$name/Sandbox Studio.app/Contents/MacOS"
		app="$tmp/build/$name/Sandbox Studio.app/Contents/MacOS/studio-app"
	fi
	# shellcheck disable=SC2016 # expanded by the fake, not here
	printf '#!/bin/sh\n[ "$1" != -install-launcher ] || : >"$0.launcher"\necho "studio-app %s"\n' "$version" >"$app"
	chmod 755 "$app"
	tar -czf "$release/$name.tar.gz" -C "$tmp/build" "$name"
	printf '%s  %s\n' "$(sha256 "$release/$name.tar.gz")" "$name.tar.gz" >>"$release/checksums.txt"
done
cp "$release/checksums.txt" "$tmp/good-checksums.txt"

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

# run_install DIR runs install.sh into DIR and leaves its output in $tmp/out.
run_install() {
	HOME="$tmp/home" \
		STUDIO_TEST_CALLS="$tmp/calls" \
		SANDBOX_STUDIO_DOWNLOAD_BASE="file://$tmp/release" \
		SANDBOX_STUDIO_VERSION=$version \
		SANDBOX_STUDIO_INSTALL_DIR="$1" \
		sh "$root/install.sh" >"$tmp/out" 2>&1
}

# A good release installs a binary that runs. On macOS an earlier release's bare app makes way
# for the bundle.
if [ "$(uname -s)" = Darwin ]; then
	mkdir -p "$tmp/good"
	printf '#!/bin/sh\necho old\n' >"$tmp/good/studio-app"
fi
run_install "$tmp/good" || {
	cat "$tmp/out" >&2
	fail "install of a good release failed"
}
[ "$("$tmp/good/studio")" = "studio $version" ] || fail "installed studio does not run"
grep -q 'Checksum OK' "$tmp/out" || fail "no checksum confirmation in the output"
[ "$(cat "$tmp/calls")" = restarted ] || fail "the installer didn't restart Studio with the new binary"
if [ "$(uname -s)" = Darwin ]; then
	[ "$("$tmp/good/Sandbox Studio.app/Contents/MacOS/studio-app")" = "studio-app $version" ] || fail "the app bundle was not installed next to studio"
	[ ! -e "$tmp/good/studio-app" ] || fail "the earlier bare app was left next to the bundle"
else
	[ "$("$tmp/good/studio-app")" = "studio-app $version" ] || fail "the app was not installed next to studio"
	[ -e "$tmp/good/studio-app.launcher" ] || fail "the app was not put in the launcher"
fi
echo "ok: good release installs"

# An older release doesn't replace a newer one, unless asked to; a build with no version can.
fake_studio() {
	mkdir -p "$1"
	printf '#!/bin/sh\necho "studio %s"\necho "base image: x"\n' "$2" >"$1/studio"
	chmod 755 "$1/studio"
}
cp "$tmp/calls" "$tmp/calls.saved"
fake_studio "$tmp/newer" v10.0.0
if run_install "$tmp/newer"; then
	fail "install replaced a newer version"
fi
grep -q 'is older' "$tmp/out" || fail "no downgrade error in the output: $(cat "$tmp/out")"
[ "$("$tmp/newer/studio" | head -n 1)" = "studio v10.0.0" ] || fail "a refused downgrade replaced the binary"
(
	export SANDBOX_STUDIO_ALLOW_DOWNGRADE=1
	run_install "$tmp/newer"
) || fail "install refused an allowed downgrade: $(cat "$tmp/out")"
[ "$("$tmp/newer/studio")" = "studio $version" ] || fail "an allowed downgrade didn't install"
for installed in v9.9.8 v9.9.9 v9.9.9-rc.1 v9.8.12 dev; do
	fake_studio "$tmp/from-$installed" "$installed"
	run_install "$tmp/from-$installed" || fail "install from $installed failed: $(cat "$tmp/out")"
done
mv "$tmp/calls.saved" "$tmp/calls"
echo "ok: an older release asks first"

# As root, as with `curl ... | sudo sh`, it installs nothing unless asked to.
mkdir -p "$tmp/root-id"
# shellcheck disable=SC2016 # expanded by the fake, not here
printf '#!/bin/sh\n[ "$1" = -u ] && echo 0 && exit 0\nexec /usr/bin/id "$@"\n' >"$tmp/root-id/id"
chmod 755 "$tmp/root-id/id"
cp "$tmp/calls" "$tmp/calls.saved"
# The fake id is for these subshells only.
# shellcheck disable=SC2030
if (
	PATH="$tmp/root-id:$PATH"
	run_install "$tmp/as-root"
); then
	fail "install ran as root"
fi
grep -q 'SANDBOX_STUDIO_ALLOW_ROOT' "$tmp/out" || fail "no root error in the output: $(cat "$tmp/out")"
[ ! -e "$tmp/as-root/studio" ] || fail "a binary was installed as root"
cmp -s "$tmp/calls" "$tmp/calls.saved" || fail "a refused install as root restarted Studio"
# shellcheck disable=SC2031
(
	PATH="$tmp/root-id:$PATH"
	export SANDBOX_STUDIO_ALLOW_ROOT=1
	run_install "$tmp/as-root"
) || fail "install refused an allowed root install: $(cat "$tmp/out")"
[ "$("$tmp/as-root/studio")" = "studio $version" ] || fail "an allowed root install didn't install"
mv "$tmp/calls.saved" "$tmp/calls"
echo "ok: root installs nothing unless allowed"

# A tampered checksum fails and installs nothing.
awk '{ c = substr($1, 1, 1); print (c == "0" ? "1" : "0") substr($1, 2) "  " $2 }' \
	"$tmp/good-checksums.txt" >"$release/checksums.txt"
cmp -s "$release/checksums.txt" "$tmp/good-checksums.txt" && fail "test setup: checksums were not changed"
if run_install "$tmp/mismatch"; then
	fail "install succeeded despite a checksum mismatch"
fi
grep -q 'checksum mismatch' "$tmp/out" || fail "no mismatch error in the output: $(cat "$tmp/out")"
[ ! -e "$tmp/mismatch/studio" ] || fail "a binary was installed despite a checksum mismatch"
[ "$(cat "$tmp/calls")" = restarted ] || fail "a failed install restarted Studio"
echo "ok: checksum mismatch fails"

# A checksums.txt without an entry for the archive fails too.
echo "0000000000000000000000000000000000000000000000000000000000000000  other.tar.gz" >"$release/checksums.txt"
if run_install "$tmp/missing"; then
	fail "install succeeded without a checksum entry"
fi
grep -q 'has no entry' "$tmp/out" || fail "no missing-entry error in the output: $(cat "$tmp/out")"
[ ! -e "$tmp/missing/studio" ] || fail "a binary was installed without a checksum entry"
echo "ok: missing checksum entry fails"
