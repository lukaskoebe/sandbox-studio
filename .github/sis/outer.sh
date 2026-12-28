#!/usr/bin/env bash
# Temporary: the released Studio builds the branch's Studio dev template in a real VM, at the
# default security level, and inner.sh runs the documented steps in a computer made from it.
set -uo pipefail
out=$RUNNER_TEMP/sis; mkdir -p "$out"
export SANDBOX_STUDIO_HOME=$RUNNER_TEMP/studio-home; mkdir -p "$SANDBOX_STUDIO_HOME"
st=$PWD/bin/studio
jar=$out/../jar; base=http://127.0.0.1:7878
api() { local m=$1 p=$2; shift 2; curl -fsS -b "$jar" -X "$m" "$@" "$base$p"; }
guest() { ssh -o BatchMode=yes -o ConnectTimeout=60 dev.studio "$@"; }
case $1 in
start)
"$st" -image ghcr.io/lukaskoebe/sandbox-studio-base@sha256:32bf955da41a4e84eee60bfe965cdb13ba46938dcc28317e0c6cc2e59bc38803 >"$out/studio.log" 2>&1 &
for _ in $(seq 600); do grep -q 'sandbox studio listening' "$out/studio.log" && break; sleep 1; done
;;
template)
link=$("$st" login-url)
curl -fsS -c "$jar" -H 'Content-Type: application/json' -d "{\"token\":\"${link##*#studio-login=}\"}" $base/api/auth/exchange
env=$(api GET /api/environments | jq -r '.[0].id')
api GET /api/environments | jq -c '.[0]'
echo "nested: $(api GET /api/system/nested-virt)"
"$st" allow storage.googleapis.com --method GET --path '/proxy-golang-org-prod/*'
# What would ask the user: noted, then allowed, so that the run goes on.
( while sleep 2; do
    api GET /api/approvals 2>/dev/null | jq -r '.[] | [.id,.kind,.subject] | @tsv' | while IFS=$'\t' read -r id kind subject; do
      echo "ASKED $kind $subject" | tee -a "$out/asked.txt"
      "$st" approve "$id" 2>&1 | tail -1
    done
  done ) >>"$out/asker.log" 2>&1 &
if [ "$MODE" = old ]; then git show d0fb74fb:web/src/lib/studio-dev-template.yaml; else cat web/src/lib/studio-dev-template.yaml; fi >"$out/template.yaml"
echo "== template"
job=$(jq -n --rawfile s "$out/template.yaml" '{source:$s}' | api POST "/api/environments/$env/builds" -H 'Content-Type: application/json' -d @- | jq -r .id)
t0=$SECONDS
while :; do
  state=$(api GET "/api/environments/$env/builds/$job" | jq -r .status)
  case $state in ready|failed|cancelled) break;; esac
  sleep 5
done
echo "template: $state after $((SECONDS-t0)) s"
api GET "/api/environments/$env/builds/$job" | jq 'del(.source)'
api GET "/api/environments/$env/builds/$job/log" | jq -r .text >"$out/template.log"; tail -n 60 "$out/template.log"
[ "$state" = ready ] || { "$st" create plain --cpus 1 --memory 1; "$st" ssh enable; sleep 5; ssh -o BatchMode=yes plain.studio 'cat /proc/1/mountinfo | cut -c1-600; ls -la /.msb /.msb/rootfs; cat /.msb/root-disk.json; ls -l /dev/vd*; sudo ls -l /proc/1/fd' </dev/null; exit 1; }
tpl=$(api GET "/api/environments/$env/templates" | jq -r '.[0].id')
nested=$(api GET /api/system/nested-virt | jq .supported)
api POST "/api/environments/$env/templates/$tpl/sandboxes" -H 'Content-Type: application/json' -d "{\"name\":\"dev\",\"nestedVirt\":$nested}" | jq -c '{id,status}'
for _ in $(seq 120); do [ "$("$st" show dev --json | jq -r .status)" = running ] && break; sleep 3; done
"$st" show dev
"$st" ssh enable
;;
steps)
for _ in $(seq 60); do guest true && break; sleep 3; done
guest 'cat >/tmp/inner.sh' <.github/sis/inner.sh
guest "setsid nohup env MODE=$MODE BRANCH=$GITHUB_REF_NAME bash -l /tmp/inner.sh >/tmp/inner.log 2>&1 </dev/null &"
seen=0
while sleep 20; do
  guest cat /tmp/inner.log </dev/null >"$out/inner.log.new" 2>/dev/null && mv "$out/inner.log.new" "$out/inner.log"
  n=$(wc -l <"$out/inner.log"); tail -n +$((seen+1)) "$out/inner.log" | grep -E '^(##|\|)' ; seen=$n
  grep -q '^## done' "$out/inner.log" && break
  "$st" show dev --json | jq -e '.status=="running"' >/dev/null || { echo "the computer isn't running"; "$st" show dev; break; }
done
;;
last)
env=$(api GET /api/environments | jq -r '.[0].id')
guest 'tar -C /tmp/steps -cz .' </dev/null >"$out/steps.tgz"
echo "== the inner Studio, connected over the computer's SSH"
api POST /api/studios -H 'Content-Type: application/json' -d '{"name":"dev","host":"dev.studio","port":7979,"program":"/workspace/sandbox-studio/bin/studio-e2e"}' | jq -c . || curl -sS -b "$jar" -X POST $base/api/studios -H 'Content-Type: application/json' -d '{"name":"dev","host":"dev.studio","port":7979,"program":"/workspace/sandbox-studio/bin/studio-e2e"}'
sleep 12; api GET /api/studios | jq -c .
(cd web && sudo npm i -g pnpm@11 >/dev/null 2>&1; pnpm install --frozen-lockfile >/dev/null && pnpm exec playwright install --with-deps chromium >/dev/null 2>&1
 cp ../.github/sis/through.spec.ts e2e-live/through.spec.ts
 STUDIO_LOGIN_URL="$("$st" login-url)" OUT="$out" pnpm exec playwright test -c e2e-live/playwright.config.ts through)
id=$("$st" show dev --json | jq -r .id)
api GET "/api/environments/$env/sandboxes/$id/connections" >"$out/connections.json"
jq -r '.[] | [.host,.port,.verdict//.decision//.action,.reason] | @tsv' "$out/connections.json" | sort | uniq -c | sort -rn | head -60
echo "== asked"; sort "$out/asked.txt" 2>/dev/null | uniq -c
df -h /; free -m
"$st" quit
;;
esac
