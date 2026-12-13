#!/bin/sh
# Fails when a binary Studio ships carries code with a known vulnerability: Go's own or a
# module's, as govulncheck finds it in the binary's symbols. Vulnerabilities listed in
# govulncheck-allow.txt beside this script pass, with a note. Needs govulncheck and jq.
#
#   scripts/govulncheck.sh bin/studio internal/agentbin/dist/studio-agent-linux-amd64
set -eu

[ $# -gt 0 ] || { echo "usage: $0 BINARY..." >&2; exit 2; }
allow="$(dirname "$0")/govulncheck-allow.txt"
allowed=$(sed 's/#.*//' "$allow" | awk 'NF { print $1 }')
out=$(mktemp)
trap 'rm -f "$out"' EXIT

status=0
seen=""
for bin in "$@"; do
	govulncheck -mode=binary -format json "$bin" >"$out"
	# A finding whose trace names a function is code in the binary; the others only name a
	# module or package that has a vulnerability somewhere.
	found=$(jq -r 'select(.finding.trace[0].function != null) | .finding | "\(.osv) \(.trace[0].module)@\(.trace[0].version)"' "$out" | sort -u)
	[ -n "$found" ] || { echo "$bin: no known vulnerabilities"; continue; }
	while read -r id module; do
		seen="$seen $id"
		if printf '%s\n' "$allowed" | grep -qx "$id"; then
			echo "$bin: $id in $module: allowed by $allow"
		else
			echo "$bin: $id in $module: https://pkg.go.dev/vuln/$id"
			status=1
		fi
	done <<END
$found
END
done

for id in $allowed; do
	case " $seen " in
	*" $id "*) ;;
	*) echo "note: $allow lists $id, which none of these binaries has any more: remove it" ;;
	esac
done
exit $status
