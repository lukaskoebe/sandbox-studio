#!/usr/bin/env bash
# Temporary: CONTRIBUTING.md's steps, each with its log, its time and its result.
mkdir -p /tmp/steps; cd /workspace
i=0
step() { # NAME COMMAND, in a login shell of its own as a terminal's
  i=$((i+1)); local f; f=/tmp/steps/$(printf %02d $i)-$(tr -c 'a-z0-9\n' - <<<"$1").log
  local t=$SECONDS c=0
  timeout 3000 bash -lc "$2" >"$f" 2>&1 </dev/null || c=$?
  if [ $c = 0 ]; then echo "## ok   $((SECONDS-t))s  $1"; else echo "## FAIL($c) $((SECONDS-t))s  $1"; tail -n 25 "$f" | sed 's/^/| /'; fi
}
show() { echo "## $1"; bash -lc "$2" 2>&1 | sed 's/^/| /'; }
show versions 'id; go version; node -v; pnpm -v; which -a pnpm go node chromium tmux shellcheck docker; echo PW=$PW_CHROMIUM; ls /etc/sandbox-studio; git config -l; ls -l /dev/kvm; free -m; df -h /workspace /home/agent / /tmp; ulimit -n; env | cut -d= -f1 | sort | tr "\n" " "'
step 'zsh finds the tools' 'zsh -lc "go version && pnpm -v && echo \$PW_CHROMIUM"'
step clone "git clone -q -b $BRANCH https://github.com/lukaskoebe/sandbox-studio && cd sandbox-studio && git log -1 --oneline"
cd sandbox-studio || { echo "## done"; exit; }
step 'make web' 'make web'
step 'make e2e-bin' 'make e2e-bin'
show disks 'df -h /workspace /home/agent / /tmp; git status --short'
step 'make check' 'make check'
if ! grep -q '^## ok.*make check$' /tmp/inner.log; then
make -n check >/tmp/steps/check.txt
# What make check runs, line by line, past the first failure.
while IFS= read -r line; do step "check: $line" "$line"; done < <(grep -v '^make' /tmp/steps/check.txt)
fi
step 'one e2e spec as documented' 'cd web && pnpm e2e e2e/studio-in-studio.spec.ts'
[ "$MODE" = old ] && { echo '## done'; exit; }
step 'make e2e' 'make e2e'
show 'a build to look at' '(setsid bin/studio-e2e -addr 127.0.0.1:7979 >/tmp/steps/studio-e2e.log 2>&1 &); sleep 8; bin/studio-e2e -addr 127.0.0.1:7979 login-url | sed "s/login=.*/login=…/"; curl -sS -o /dev/null -w "%{http_code}\n" http://127.0.0.1:7979/; tail -5 /tmp/steps/studio-e2e.log | sed "s/login=.*/login=…/"'
show 'the dev server' 'cd web; (STUDIO_URL=http://127.0.0.1:7979 setsid pnpm dev >/tmp/steps/dev.log 2>&1 &); sleep 12; curl -sS -o /dev/null -w "%{http_code}\n" http://127.0.0.1:3000/; curl -sS -w "%{http_code}\n" http://127.0.0.1:3000/api/auth/status; tail -8 /tmp/steps/dev.log'
show 'studio job' 'studio job list; studio help 2>&1 | head -5'
step 'make build' 'make build && bin/studio version'
cat >/tmp/real.sh <<'R'
export SANDBOX_STUDIO_HOME=/workspace/studio-real MSB_HOME=/workspace/msb
mkdir -p $SANDBOX_STUDIO_HOME $MSB_HOME
I=ghcr.io/lukaskoebe/sandbox-studio-base:v0.56.0
setsid bin/studio -image $I >/tmp/steps/studio-real.log 2>&1 &
for _ in $(seq 300); do grep -q 'sandbox studio listening' /tmp/steps/studio-real.log && break; sleep 1; done
bin/studio -image $I doctor
c=0
for n in 1 2 3; do echo "== $n"; t=$SECONDS; timeout 1500 bin/studio create inside$n --cpus 1 --memory 1 || c=$((c+1)); echo "took $((SECONDS-t)) s"; bin/studio stop inside$n; done
uptime
bin/studio quit
tail -30 /tmp/steps/studio-real.log | sed 's/login=.*/login=…/'
exit $c
R
step 'a real computer inside' 'bash -l /tmp/real.sh'
cat /tmp/steps/*real-computer* | tail -50 | sed 's/^/| /'
show disks 'df -h /workspace /home/agent / /tmp; free -m; du -sh ~/.cache ~/go ~/.local 2>/dev/null; git status --short'
echo "## done"
