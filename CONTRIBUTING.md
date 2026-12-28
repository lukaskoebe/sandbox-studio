# Contributing

Issues and pull requests are welcome. For anything larger than a fix, open an issue first:
Studio has one opinionated way to do each thing (see [principles](docs/architecture.md#principles)), so a new
option or alternative needs a good reason. Feedback and questions go in
[GitHub issues](https://github.com/lukaskoebe/sandbox-studio/issues) too; what comes next is in
the [roadmap](ROADMAP.md). Report security problems privately, as described in
[SECURITY.md](SECURITY.md). Everyone taking part follows the
[code of conduct](CODE_OF_CONDUCT.md).

## Setup

Go 1.26, Node 22 with pnpm 11, a C toolchain (the microsandbox SDK needs CGO) and, for the
base image, Docker. See "Building from source" in [README.md](README.md).

## Checks

Run `make check` before sending a change: it runs what CI checks that this machine can
(golangci-lint at CI's version, without installing it). Or one by one:

```sh
gofmt -l .                                    # must print nothing
golangci-lint run                             # the linters CI runs; see .golangci.yml
go vet -tags nobadger,nomysql,nopgx ./...
go vet -tags e2e,nobadger,nomysql,nopgx ./... # the e2e build, see below
go test -tags nobadger,nomysql,nopgx ./...
make api                                      # commit web/openapi.json and schema.gen.ts if they change
sh scripts/test-install.sh                    # when install.sh changes

cd web
pnpm typecheck && pnpm lint && pnpm check     # pnpm format fixes formatting
pnpm e2e                                      # needs bin/studio-e2e: make e2e-bin
```

The `nobadger,nomysql,nopgx` build tags leave out the storage backends of Caddy's PKI app,
which Studio doesn't use; release builds use them too. Tests use fakes and never start VMs.
Real VMs are booted by the smoke workflow (`.github/workflows/smoke.yml`), nightly and on
demand: it builds Studio on Linux, macOS and Windows, starts it, and creates and deletes a
sandbox with the `studio` commands. Each host that boots VMs then runs the Playwright tests in
`web/e2e-live` against that Studio. On a microsandbox-capable host, the same by hand:

```sh
make build image
bin/studio &
bin/studio create smoke && bin/studio rm smoke --yes
```

The parsers of untrusted input have fuzz targets: `FuzzSniffTLS` and `FuzzSniffHTTP`
(`internal/gateway`), `FuzzSOCKSHandshake` (`internal/gateway`), `FuzzParseRepoURL`
(`internal/gitreview`) and `FuzzCompile` (`internal/caddyrule`). Their seeds run in every
`go test`. To fuzz one for a minute, run it alone:

```sh
go test -run='^$' -fuzz='^FuzzSniffTLS$' -fuzztime=60s ./internal/gateway/
```

A failing input is written to `testdata/fuzz/` and then runs as a regression test.

## End-to-end tests

`make e2e` builds the web UI and a Studio with the `e2e` build tag, then runs the Playwright
suite in `web/e2e` with one worker per two cores (at least two), each with its own Studio. The
e2e build keeps the real gateway, approvals, secrets and stores, but replaces the VM runtime and
the guest agent with in-process fakes, so no VM or network access is needed. In the tests the
web app polls a tenth as often as usual (`web/src/lib/query-client.ts`), so a test doesn't sit
out a page's refresh; `STUDIO_E2E_POLL_SCALE=1` runs them at the real pace, and a spec that
needs it says `test.use({ pollScale: 1 })`. Shared set-up, such as an agent's call
(`api.agentCall`) or a started browser (`api.startBrowser`), lives in `web/e2e/fixtures.ts`:
add helpers there rather than copying one into a second spec. To use an installed Chromium
instead of Playwright's download, set `PW_CHROMIUM`:

```sh
PW_CHROMIUM=/usr/bin/chromium-headless-shell make e2e
```

The headless shell is what Playwright downloads. In a full Chromium, the test of a service worker
in a framed preview fails.

The fakes and the scenarios are described in [frontend](docs/frontend.md#end-to-end-tests).
CI runs the suite on every push.

## Studio in Studio

A teammate can work on Studio in a computer of your own Studio. Build a template from the
**Studio dev** example ([template builds](docs/template-builds.md)), create a computer from it and
clone the repository into `/workspace` there. The checks and the end-to-end tests above run in it
as they are: the template has the tools they need, and points the end-to-end tests at its own
Chromium (`PW_CHROMIUM`). A template built from an older example lacks some of them: build it
again. Start with `make web`, which installs the npm packages that `make check` uses.

**Network.** At the security level Guarded, a new environment's, nearly all that the build and the
checks download is on the [curated list](docs/network.md#curated-list). One host asks: the Go
module proxy sends large modules on to its storage at `storage.googleapis.com`, which serves
others' files too. Allow only the proxy's, on your own computer:

```sh
studio allow storage.googleapis.com --method GET --path '/proxy-golang-org-prod/*'
```

`make e2e` asks for `example.com`, `llm.example.com` and `api.anthropic.com` too, which some tests
try. At Locked, allow `github.com`, `proxy.golang.org`, `sum.golang.org` and `registry.npmjs.org` too.

**Pushing.** Add your forge with a token under Settings → Git forges, for GitHub one that may
write the repository or your fork, and `.github/workflows` too when a change touches it. A
`git push` in the computer then waits for your review in Studio. `studio pr create` proposes the
pull request, and `studio pr checks --wait` shows its CI ([git review](docs/git-review.md)).

To see a build, start it as a job, so that it outlives the turn:

```sh
make web e2e-bin
studio job start --name studio --port 7979 -- bin/studio-e2e -addr 127.0.0.1:7979
bin/studio-e2e -addr 127.0.0.1:7979 login-url
```

The login link opens in a chat as a preview, in the panel or in a tab. For the UI alone, run
`STUDIO_URL=http://127.0.0.1:7979 pnpm dev` in `web` as a second job, on port 3000, and open the
link on that port.

Studio notices that it runs in a computer by `/etc/sandbox-studio`, and `internal/inner` then makes
its login work through the outer Studio's preview. `STUDIO_IN_STUDIO=0` turns that off and `=1`
on. Two things don't work through a preview:

- Previews and DevTools of the inner Studio's computers, whose addresses lead to the outer one.
- Signing in from the panel in Safari and the desktop app, which refuse its cookies: use a tab.

For these, connect the outer Studio to the inner one over the computer's SSH, as to one on another
computer ([connected Studios](docs/design/connected-studios.md)). On your own computer, turn on
**SSH access** in Settings → General. Then choose **Connect a Studio…** in Settings → Other Studios
and give `<computer>.studio` as the SSH name, and under **It uses another port or place** the port
7979 and the command `/workspace/sandbox-studio/bin/studio-e2e`, where the clone is.

For real computers inside, tick **Nested virtualization** when you create the computer, and give
the host room: 8 GB of memory for it and about 30 GB of disk. `make build`, then start `bin/studio`
with `-image` and a published base image, as a development build has none of its own. Keep its data
(`SANDBOX_STUDIO_HOME`) and microsandbox's home (`MSB_HOME`) on `/workspace`. Don't count
on it yet: on GitHub's runners, themselves VMs, one start in five worked and the others timed out,
and nobody has tried it on a computer of their own
([S12](docs/spikes.md#s12--studio-inside-a-studio-computer-2026-12-05)).

## Conventions

- Commit messages are a single line.
- User-facing behaviour is documented in `site/src/content/docs/`, implementation notes in
  `docs/`; update them with the change.
- No new dependencies without a discussion in the issue. A change to a Go module or to the web
  app's npm dependencies also updates `THIRD_PARTY_NOTICES`: run `make notices` and commit it.
