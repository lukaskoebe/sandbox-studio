# Cutting a release

Releases are built by [`.github/workflows/release.yml`](../.github/workflows/release.yml).
A release is cut from a release branch, and its version tag is pushed only after everything
has built and passed on that branch:

Before a release, check main on this machine: whoever cuts it, a person or an agent, runs

```sh
make check   # gofmt, golangci-lint, vet, the Go tests, the app module, API schema drift, web typecheck/lint/format, install.sh
make e2e     # when the UI changed since the last release
make vulncheck  # known Go vulnerabilities in the binaries, as ci's govulncheck job; allow-list in scripts/govulncheck-allow.txt
```

and fixes what fails on main first. A push costs a ci run of six minutes or more, and a
release one of the dry run's too, so formatting, lint, a failing test or a stale schema
should never be what fails them. What only GitHub's runners can show (the macOS and Windows
builds, the app starting on macOS, the smoke tests) is what the branch's runs are for.

Then look for flaky tests since the last release, in the runs on main, the release branch and
the tag, the green ones too: Playwright retries a failed test once and a run that passed on the
retry is green, with `N flaky` in its summary.

```sh
gh run list --workflow ci.yml --limit 30   # every run since the last tag
gh run view <id> --log | grep -E -- '--- FAIL|✘|[0-9]+ flaky'
```

Each test that failed once is fixed on main before the release branch, or said in the
release's notes to be known and why it stays. Find out why it failed before making it wait
longer. The flakes so far came from:

- the machine running the test: a nearly full disk under a free-space check, the version a
  tag's build stamps (a release build, not a development one, which asks GitHub and may be
  refused);
- two things in the same second, ordered by a name that sorts differently;
- a change made between a page's first fetch and its event stream's subscription;
- a URL or state the test caught on its way past, where the page moves on to another;
- a focus the page moves by itself: a terminal takes the keys once it connects, and a
  shortcut pressed after that goes to the shell;
- a shared deadline on a slow runner (Windows), where a longer one costs a passing run
  nothing;
- a size measured while a popover still zooms in from 95%: wait for its animations to end.

Several of these were bugs in Studio as well, so check the app's side of the race before
fixing only the test.

Then look at what changed. Tests check that the UI works, not that it looks right: a long
address running out of a card passed every test. So every feature added or changed since the
last release that shows in the UI gets looked at, in the e2e Studio (`bin/studio-e2e`, with
the e2e specs' fakes), before the release branch:

- List them from the `## Unreleased` section of the changelog and `git diff <last tag>
  --stat -- web/src`: each new or changed screen, card, dialog, popover, menu and state
  (empty, loading, error, long content).
- Screenshot each one with a throwaway Playwright spec (`web/e2e/zz-*.spec.ts`, deleted
  afterwards), in **light and dark**, **wide and narrow** (1280 and 390 px), and in the
  **Pixel and Quiet** styles where its colours or type come from the style tokens. Give it
  long content on purpose: a long URL, name, path or message, many items.
- Look at every screenshot, not only the test's result: nothing overflows or is clipped,
  text truncates where it should, nothing overlaps, contrast holds in both themes, bars side
  by side line up (the sidebar's header and the page's top row), and it sits calmly with the
  rest of the app. Check scrollWidth against clientWidth where content
  could run out, and turn what broke into an assertion in the real spec.
- Interaction that a screenshot can't show (hover, focus rings, cursors, a popover's
  position, a transition) gets driven in the spec and screenshotted mid-way.
- Look for functionality that is now there twice: the same control or information twice on
  one screen (two switchers for the same computer, a status in the header and again in a
  panel, two buttons that do one thing), and a new feature that repeats one elsewhere in the
  app. A change that adds a way to do something often leaves the old one standing, and each
  test passes on its own. Keep one, or say in the design doc why both stay.

Fix what looks wrong on main like any other failure. A release whose UI changes weren't
looked at isn't ready.

1. Branch `release/v0.6.0` from main. On the branch, give the version's section in
   [CHANGELOG.md](../CHANGELOG.md) its date, commit, and push the branch:

   ```sh
   git switch main && git pull
   git switch -c release/v0.6.0
   # rename "## Unreleased" to "## v0.6.0 — YYYY-MM-DD" and commit it
   git push -u origin release/v0.6.0
   ```

2. The push runs ci and the release workflow's dry run. The dry run is every step below
   except publishing: it builds the images (pushed as `<version>-candidate`), the UI, the
   agents and all four binaries, and runs the smoke tests. Wait for both to pass on the
   branch's head:

   ```sh
   gh run list --branch release/v0.6.0
   gh run watch <id> --exit-status
   ```

   A fix goes onto the branch (and into main); push it and wait again. A flake is re-run with
   `gh run rerun <id> --failed`, and noted to be fixed on main after the release, as above.

3. Tag the head that passed and push the tag, which builds again and publishes. A tag's run
   first checks that ci passed on the tagged commit, and stops before it pushes an image if
   not:

   ```sh
   git tag -a v0.6.0 -m v0.6.0 release/v0.6.0   # a tag with a hyphen (v0.6.0-rc.1) becomes a pre-release
   git push origin v0.6.0
   ```

4. Merge the branch back into main, so main has the dated changelog and any fixes, and delete
   it:

   ```sh
   git switch main && git pull && git merge release/v0.6.0 && git push
   git push origin --delete release/v0.6.0
   ```

The branch's name gives the version (`release/v0.6.0-rc.1` for a pre-release); the workflow
refuses one that doesn't name a version. A patch release branches from the release it fixes,
e.g. `git switch -c release/v0.6.1 v0.6.0`, with the fixes cherry-picked from main.

Each run of the workflow:

1. Builds `images/base` and `images/browser` for linux/amd64 and linux/arm64. It pushes them
   to `ghcr.io/lukaskoebe/sandbox-studio-base:<tag>` and
   `ghcr.io/lukaskoebe/sandbox-studio-browser:<tag>` (`<version>-candidate` from a release
   branch) and attests both. The resulting
   `…@sha256:` references are the images that release uses.
2. Builds the web UI and both Linux guest agents once.
3. Builds `studio` on a native runner for each target: linux/amd64, linux/arm64,
   darwin/arm64 and windows/amd64. The microsandbox SDK needs CGO, so nothing is
   cross-compiled. The build embeds the UI and the agents. Its ldflags set
   `internal/version.Version` to the version, and `internal/version.BaseImage` and
   `internal/version.BrowserImage` to the image digests.
4. Signs and notarizes the macOS binary, and signs the Windows binary, when the secrets below
   exist. Without them those steps are skipped and the binaries are unsigned. Then it runs
   what it signed: `studio version` must name the version and the base image's digest, and
   on macOS `Sandbox Studio.app` runs its `-selftest` with the signed `studio`, and, when it
   was signed, `spctl --assess` must accept the stapled app.
5. Runs [`smoke.yml`](../.github/workflows/smoke.yml) with the pushed base image: on Linux,
   macOS and Windows runners, Studio built from the tag or branch creates a sandbox from that
   image and waits for its guest agent, Linux and Windows run the live browser tests
   (`web/e2e-live`), and every host embeds with the real local model. The macOS runners have
   no Hypervisor.framework, so they skip the boot with a warning. Its `upgrade` job upgrades
   from the latest release to this build on each host OS. On Linux and macOS it installs the
   release with `install.sh`, then installs this build with it too, from a local release that
   `install.sh` restarts Studio from. On Windows it quits Studio and moves the new
   `studio.exe` in. [`scripts/upgrade-test.sh`](../scripts/upgrade-test.sh) runs before and
   after the upgrade. It checks that the new build is the one running, and that the
   release's teammate is still there. On the hosts that boot, it also checks that a sandbox
   the release made keeps running with the file the release wrote, and that it still stops,
   starts and forks. On Linux (`FULL=true`) it also runs, over SSH and under both releases,
   what updates of microsandbox broke before: the guest's network and its limits, a CPU and
   memory change, suspend and resume, checkpoints, a larger disk, a rebase, requests cut off
   halfway and Studio's restart beside a running VM, with a second sandbox suspended through
   the upgrade. Nothing is published unless this passes; if it fails on a flake, re-run
   the failed jobs.
6. Packages `.tar.gz` (Linux and macOS) and `.zip` (Windows) archives named
   `sandbox-studio_<tag>_<os>_<arch>`, each holding a directory of the same name with
   `studio`, `studio-app` (the [Studio app](app.md); on macOS `Sandbox Studio.app`, signed,
   notarized and stapled when the signing secrets are set, else unsigned with a warning on the
   run), `LICENSE`, `THIRD_PARTY_NOTICES` and `README.md`, and on Windows also `studiow.exe`,
   the tray launcher. It writes `checksums.txt`, adds build provenance
   attestations, and creates the GitHub release. Its notes start with the tag's section of
   `CHANGELOG.md` (from `## vX.Y.Z — date` to the next `## `; a missing section is a warning
   on the run), then the install line, the image digests and how to verify the downloads,
   then GitHub's generated notes. A release is never marked as a pre-release unless its tag
   has a `-` (`v0.44.0-rc.1`), since `install.sh` and the updater take the latest release.
   Only a tag's run does this; a release branch's run keeps the archives as workflow
   artifacts.

[`install.sh`](../install.sh) depends on those names: it downloads
`sandbox-studio_<tag>_<os>_<arch>.tar.gz` and `checksums.txt` from the release, so keep them
in step when changing the workflow. It installs the newest non-prerelease, or the tag in
`SANDBOX_STUDIO_VERSION`, and it refuses one older than the installed version unless
`SANDBOX_STUDIO_ALLOW_DOWNGRADE=1`. It refuses to run as root, as `curl … | sudo sh`, which
would put root-owned binaries into the user's `~/.local/bin` and restart Studio as root on
their data, unless `SANDBOX_STUDIO_ALLOW_ROOT=1`. `sh scripts/test-install.sh` tests it offline
against a fake release.

Locally, `make build BASE_IMAGE=ghcr.io/…@sha256:…` sets the same ldflag.

`THIRD_PARTY_NOTICES` lists the licences of what the archives embed: the Go modules of
`studio`, `studiow`, both guest agents and `studio-app` for every release target, the web
app's npm packages (`web/package.json`'s dependencies and theirs), and the fonts and
libraries of artifact pages. [`scripts/notices`](../scripts/notices/main.go) writes it from
`go list -deps` per target and `web/node_modules`, with each distinct licence text once and
the Apache License 2.0's terms once at the end. It is committed rather than written during the
release, so a dependency change shows its licences in review: ci's `notices` job fails when
the file is out of date, and `make notices` updates it.

Once a tag's run succeeds, [`screenshots.yml`](../.github/workflows/screenshots.yml) takes the
docs screenshots with that release's Linux binary on a KVM runner (`site/scripts/screenshots.mjs`,
with main's script) and opens a pull request `screenshots/<tag>` with the images whose pixels
changed (`site/scripts/screenshots-changed.py`: more than 0.2% of the pixels). Run it by hand
for any release from the Actions tab. It needs "Allow GitHub Actions to create and approve
pull requests" under Settings → Actions → General. Checks don't start on a pull request the
workflow opened; push to it, or close and reopen it, to run them.

## First release

- The ghcr packages are created on the first push and start private. Make both
  (`sandbox-studio-base` and `sandbox-studio-browser`) public under each package's settings
  (Package settings → Change visibility); otherwise users cannot pull the images.
- Artifact attestations on a public repository need no setup.
- Turn on private vulnerability reporting (Settings → Code security → Private vulnerability
  reporting); [SECURITY.md](../SECURITY.md) points reporters to it.
- After the release, install it with `install.sh` on Linux and on a Mac, run
  `studio version` and `studio doctor`, and create a sandbox, which pulls the base image
  anonymously from ghcr.io.

## Secrets

Set these under Settings → Secrets and variables → Actions. Each group is optional.

**macOS signing and notarization** need a "Developer ID Application" certificate from a paid
Apple Developer account:

| Secret | Value |
|---|---|
| `APPLE_CERTIFICATE_P12` | The certificate and private key exported as `.p12`, base64-encoded (`base64 -i cert.p12`) |
| `APPLE_CERTIFICATE_PASSWORD` | The `.p12` export password |
| `APPLE_SIGNING_IDENTITY` | e.g. `Developer ID Application: Your Name (TEAMID)` |
| `APPLE_ID` | The Apple ID used for notarization |
| `APPLE_TEAM_ID` | The 10-character team ID |
| `APPLE_APP_PASSWORD` | An app-specific password for that Apple ID (appleid.apple.com) |

The binary is signed with the hardened runtime and
[`packaging/macos/studio.entitlements`](../packaging/macos/studio.entitlements). That file turns
off library validation, because Studio loads the microsandbox and llama.cpp libraries at
runtime. A bare executable cannot be stapled, so Gatekeeper checks the notarization ticket
online on first launch.

**Windows signing** needs a code-signing certificate as a `.pfx`:

| Secret | Value |
|---|---|
| `WINDOWS_CERT_PFX` | The `.pfx`, base64-encoded |
| `WINDOWS_CERT_PASSWORD` | Its password |

A certificate whose key must stay on a hardware token or in a cloud HSM (most certificates
issued since 2023) cannot be exported as a `.pfx`. In that case, replace the signing step with
the vendor's signing action, such as Azure Trusted Signing.

## Updating pinned actions

Actions are pinned by full commit SHA, with the version in a comment. To update one, look up
the SHA that the new version's tag points to:

```sh
gh api repos/actions/checkout/commits/v7.0.1 --jq .sha
```

Then run `actionlint` on the workflow.
