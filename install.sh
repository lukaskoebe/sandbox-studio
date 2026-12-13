#!/bin/sh
# Installs Sandbox Studio's `studio` binary from a GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/lukaskoebe/sandbox-studio/main/install.sh | sh
#
# Environment:
#   SANDBOX_STUDIO_VERSION      release tag to install, e.g. v0.1.0 (default: the latest release)
#   SANDBOX_STUDIO_INSTALL_DIR  directory for the binary (default: ~/.local/bin)
#   SANDBOX_STUDIO_ALLOW_DOWNGRADE=1  install a release older than the one installed
#   SANDBOX_STUDIO_ALLOW_ROOT=1  install as root, for a machine where only root runs Studio
#
# The archive is verified against the release's checksums.txt, and with
# `gh attestation verify` when the GitHub CLI is installed and logged in. Nothing runs with
# sudo, and no third-party software is installed: missing prerequisites are reported with
# the steps to fix them.
set -eu

REPO=lukaskoebe/sandbox-studio

say() { printf '%s\n' "$*"; }
warn() { printf 'warning: %s\n' "$*" >&2; }
die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

need() {
	command -v "$1" >/dev/null 2>&1 || die "$1 is required but not installed."
}

# fetch URL FILE downloads URL to FILE. Only HTTPS is allowed, except for the file://
# releases that scripts/test-install.sh serves.
fetch() {
	curl -fsSL --proto "$proto" --retry 3 -o "$2" "$1" || die "download failed: $1"
}

detect_platform() {
	case $(uname -s) in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	MINGW* | MSYS* | CYGWIN*) die "on Windows, download the .zip from https://github.com/$REPO/releases (see README.md)." ;;
	*) die "unsupported operating system: $(uname -s). Studio runs on Linux, macOS (Apple Silicon) and Windows." ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported CPU architecture: $(uname -m). Studio needs amd64 or arm64." ;;
	esac
	if [ "$os" = darwin ]; then
		# uname reports x86_64 for a shell running under Rosetta, so ask the hardware.
		if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || true)" = 1 ]; then
			arch=arm64
		else
			die "Intel Macs are not supported; microsandbox needs Apple Silicon."
		fi
	fi
}

resolve_version() {
	version=${SANDBOX_STUDIO_VERSION:-}
	if [ -z "$version" ]; then
		[ -z "${SANDBOX_STUDIO_DOWNLOAD_BASE:-}" ] || die "set SANDBOX_STUDIO_VERSION together with SANDBOX_STUDIO_DOWNLOAD_BASE."
		# /releases/latest redirects to /releases/tag/<tag> of the newest non-prerelease.
		latest=$(curl -fsSLI --proto '=https' -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
			die "could not look up the latest release."
		case $latest in
		*/releases/tag/*) version=${latest##*/} ;;
		*) die "no stable release yet. To install a pre-release, set SANDBOX_STUDIO_VERSION=vX.Y.Z-rc.N." ;;
		esac
	fi
	case $version in
	v[0-9]*) ;;
	*) die "invalid version '$version': expected a tag such as v0.1.0." ;;
	esac
	case $version in
	*[!A-Za-z0-9.-]*) die "invalid version '$version'." ;;
	esac
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		die "sha256sum or shasum is required to verify the download."
	fi
}

verify_checksum() {
	# checksums.txt is `sha256sum` output: "<hash>  <name>" (or "<hash> *<name>").
	expected=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")
	[ -n "$expected" ] || die "checksums.txt has no entry for $asset."
	[ "$(printf '%s\n' "$expected" | wc -l | tr -d ' ')" = 1 ] || die "checksums.txt lists $asset more than once."
	actual=$(sha256 "$tmp/$asset")
	expected=$(printf '%s' "$expected" | tr 'A-F' 'a-f')
	[ "$actual" = "$expected" ] || die "checksum mismatch for $asset: expected $expected, got $actual. Nothing was installed."
	say "Checksum OK."
}

verify_attestation() {
	if [ -n "${SANDBOX_STUDIO_DOWNLOAD_BASE:-}" ]; then
		return # a local test release has no attestation
	fi
	if ! command -v gh >/dev/null 2>&1; then
		say "Skipping the provenance check: the GitHub CLI (gh) is not installed."
		return
	fi
	if ! gh auth status >/dev/null 2>&1; then
		say "Skipping the provenance check: gh is not logged in (gh auth login)."
		return
	fi
	if ! gh attestation verify --help >/dev/null 2>&1; then
		say "Skipping the provenance check: this gh has no 'attestation' command; update gh."
		return
	fi
	gh attestation verify "$tmp/$asset" --repo "$REPO" >/dev/null ||
		die "gh attestation verify failed for $asset. Nothing was installed."
	say "Provenance attestation OK."
}

# An older binary refuses a database a newer one migrated, which would leave no working Studio.
# A build that doesn't say its version, such as a development one, can't be compared.
refuse_downgrade() {
	[ "${SANDBOX_STUDIO_ALLOW_DOWNGRADE:-}" != 1 ] || return 0
	[ -x "$dir/studio" ] || return 0
	installed=$("$dir/studio" version 2>/dev/null | head -n 1 | awk '{ print $2 }') || return 0
	case $installed in
	v[0-9]*) ;;
	*) return 0 ;;
	esac
	if awk -v a="$version" -v b="$installed" 'BEGIN {
		sub(/^v/, "", a); sub(/^v/, "", b); sub(/-.*/, "", a); sub(/-.*/, "", b)
		split(a, x, "."); split(b, y, ".")
		for (i = 1; i <= 3; i++) {
			if (x[i] + 0 < y[i] + 0) exit 0
			if (x[i] + 0 > y[i] + 0) exit 1
		}
		exit 1
	}'; then
		die "Sandbox Studio $installed is installed, and $version is older: it may not open the data the newer one wrote. To install it anyway, set SANDBOX_STUDIO_ALLOW_DOWNGRADE=1."
	fi
}

install_binary() {
	mkdir -p "$tmp/x"
	tar -xzf "$tmp/$asset" -C "$tmp/x" || die "cannot unpack $asset."
	bin="$tmp/x/${asset%.tar.gz}/studio"
	if [ ! -f "$bin" ] || [ -L "$bin" ]; then
		die "$asset does not contain ${asset%.tar.gz}/studio."
	fi
	chmod 755 "$bin"
	# Catches a binary that cannot run here (e.g. a too old glibc) before replacing anything.
	out=$("$bin" version 2>&1) || die "the downloaded studio does not run on this host: $out"

	mkdir -p "$dir" || die "cannot create $dir; set SANDBOX_STUDIO_INSTALL_DIR to a directory you can write."
	# Copy next to the target, then rename, so a running studio is never overwritten in place.
	cp "$bin" "$dir/.studio.$$"
	mv -f "$dir/.studio.$$" "$dir/studio"
	say "Installed $(printf '%s' "$out" | head -n 1) to $dir/studio."
	# The app, Studio in a window of its own (studio app), goes next to it.
	app="$tmp/x/${asset%.tar.gz}/studio-app"
	if [ -f "$app" ] && [ ! -L "$app" ]; then
		chmod 755 "$app"
		cp "$app" "$dir/.studio-app.$$"
		mv -f "$dir/.studio-app.$$" "$dir/studio-app"
		say "Installed the app to $dir/studio-app."
		# Into the desktop's launcher, where it can be pinned. An app that can't load its libraries
		# here says so when it is started.
		if [ "$(uname -s)" = Linux ]; then
			"$dir/studio-app" -install-launcher >/dev/null 2>&1 || true
		fi
	fi
	# On macOS the app is Sandbox Studio.app: the system's notifications need a bundle.
	bundle="$tmp/x/${asset%.tar.gz}/Sandbox Studio.app"
	if [ -d "$bundle" ] && [ ! -L "$bundle" ]; then
		rm -rf "$dir/.Sandbox Studio.app.$$"
		cp -pR "$bundle" "$dir/.Sandbox Studio.app.$$"
		rm -rf "$dir/Sandbox Studio.app"
		mv "$dir/.Sandbox Studio.app.$$" "$dir/Sandbox Studio.app"
		# An earlier release's bare app, which studio app would start instead.
		rm -f "$dir/studio-app"
		say "Installed the app to $dir/Sandbox Studio.app."
	fi
}

check_path() {
	case ":$PATH:" in
	*":$dir:"*) ;;
	*)
		warn "$dir is not on your PATH. Add this line to your shell profile (e.g. ~/.profile):"
		# shellcheck disable=SC2016 # $PATH is meant literally
		printf '  export PATH="%s:$PATH"\n' "$dir" >&2
		;;
	esac
}

# check_prerequisites reports what `studio doctor` will check in detail later.
# restart_running has a running Studio take up the new binary, which it otherwise keeps running
# the old one until it stops. Sandboxes keep running.
restart_running() {
	say ""
	"$dir/studio" restart || warn "Studio didn't restart. Stop it with \`$dir/studio quit\` and start it again."
}

check_prerequisites() {
	say ""
	say "Prerequisites:"
	if [ "$os" = linux ]; then
		if [ ! -e /dev/kvm ]; then
			problems=1
			say "  [!] /dev/kvm does not exist, so this host cannot run microVMs."
			say "      Enable hardware virtualization (VT-x or AMD-V) in the firmware and load kvm_intel"
			say "      or kvm_amd. Inside a VM, enable nested virtualization."
		elif [ -r /dev/kvm ] && [ -w /dev/kvm ]; then
			say "  [ok] /dev/kvm is readable and writable."
		else
			problems=1
			say "  [!] /dev/kvm exists, but you cannot read and write it."
			if id -nG "$(id -un)" 2>/dev/null | tr ' ' '\n' | grep -qx kvm; then
				say "      You are in the kvm group, but this session started before that: log out and back in."
			else
				say "      Run: sudo usermod -aG kvm \"\$USER\"   then log out and back in."
				say "      (A desktop session at the machine itself usually gets access without this.)"
			fi
		fi
	else
		if [ "$(sysctl -n kern.hv_support 2>/dev/null || true)" = 1 ]; then
			say "  [ok] Hypervisor.framework is available."
		else
			problems=1
			say "  [!] Hypervisor.framework is not available (kern.hv_support is not 1)."
			say "      Run Studio on the Mac itself, not in a VM without nested virtualization."
		fi
	fi
	if [ -x "$HOME/.microsandbox/bin/msb" ]; then
		say "  [ok] microsandbox is installed in ~/.microsandbox; studio doctor checks its version."
	else
		say "  [--] microsandbox is not installed yet. Studio installs it (msb and libkrunfw) into"
		say "       ~/.microsandbox the first time it starts; that needs network access."
	fi
}

# refuse_root stops a run as root, as `curl ... | sudo sh`: sudo can keep HOME, which puts
# root-owned binaries into the user's ~/.local/bin, and the restart would bring up a Studio
# running as root on the user's data.
refuse_root() {
	if [ "$(id -u)" != 0 ] || [ "${SANDBOX_STUDIO_ALLOW_ROOT:-}" = 1 ]; then
		return 0
	fi
	die "don't run the installer as root or with sudo: Studio installs into your home and runs as you. Run it again as the user who runs Studio, without sudo. To install as root anyway, set SANDBOX_STUDIO_ALLOW_ROOT=1."
}

main() {
	refuse_root
	need curl
	need tar
	need awk
	need mktemp
	detect_platform

	base=${SANDBOX_STUDIO_DOWNLOAD_BASE:-https://github.com/$REPO/releases/download}
	case $base in
	https://*) proto='=https' ;;
	file://*) proto='=file' ;;
	*) die "SANDBOX_STUDIO_DOWNLOAD_BASE must be an https:// or file:// URL." ;;
	esac
	dir=${SANDBOX_STUDIO_INSTALL_DIR:-$HOME/.local/bin}
	resolve_version
	asset="sandbox-studio_${version}_${os}_${arch}.tar.gz"

	tmp=$(mktemp -d 2>/dev/null || mktemp -d -t sandbox-studio)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	refuse_downgrade
	say "Installing Sandbox Studio $version ($os/$arch)."
	fetch "$base/$version/checksums.txt" "$tmp/checksums.txt"
	fetch "$base/$version/$asset" "$tmp/$asset"
	verify_checksum
	verify_attestation
	install_binary
	check_path
	restart_running

	problems=0
	check_prerequisites
	say ""
	say "Next steps:"
	if [ "$problems" = 1 ]; then
		say "  Fix the problems above first."
	fi
	# Off the PATH, the commands name the binary in full.
	studio=studio
	case ":$PATH:" in
	*":$dir:"*) ;;
	*) studio="$dir/studio" ;;
	esac
	case $studio in
	*" "*) studio="\"$studio\"" ;;
	esac
	say "  $studio doctor   # check this host in detail"
	say "  $studio          # start Studio; it prints a one-time login link for http://127.0.0.1:7878"
	if [ -f "$dir/studio-app" ] || [ -d "$dir/Sandbox Studio.app" ]; then
		say "  $studio app      # or open Studio in its own window; it starts Studio if it must"
	fi
}

# Everything runs from here, so a download cut short in `curl | sh` executes nothing.
main "$@"
