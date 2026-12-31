# Updates

`internal/updates` checks GitHub for a newer release and, if the user chose so, installs it.
The setting is under **Settings → Updates** (`PUT /api/system/updates`):

| Mode | What Studio does |
|---|---|
| `off` | nothing |
| `tell` (the default) | asks GitHub's API for the latest release at most once a day and shows a newer one in Settings and the sidebar, where **Update available** opens what it is and installs it (`components/studio-update.tsx`) |
| `install` | also installs it, as below |

A row saved before the modes keeps its choice: `{"enabled":false}` is off, `{"enabled":true}`
tells. Development builds (`git describe` versions, `-dirty`) never check, since no release
is newer than them for `updates.Newer`, and can't choose `install` (`canInstall` is false), nor
can a Studio that can't find its own binary or runs from `/nix/store`, which only Nix
changes. Those say why in `cannotInstall`, and Settings shows it.

A new binary that doesn't run because the system can't find its loader (ENOENT) fails its
`studio version` check; on NixOS (`/etc/NIXOS`) the error says that prebuilt binaries need
`programs.nix-ld`.

## Installing

`Installer` (`install.go`) runs in the background once a check finds a newer release in the
`install` mode, or when the user clicks **Update now** beside a newer release in Settings
(`POST /api/system/updates/install`, `Checker.InstallNow`). Update now works in every mode: it
asks GitHub right away, answers 409 if Studio is up to date or can't install, and tries a
release again at once although its install failed less than a day ago, which the `install`
mode waits out. While an install waits for idle, **Restart now** (`{"restart": true}`) ends the
wait (`Installer.Hurry`), cutting off what runs.

**Check for updates** beside the running version (`POST /api/system/updates/check`,
`Checker.CheckNow`) asks GitHub right away, in every mode and however recent the last check,
and in the `install` mode starts installing what it finds. A failed check is the state's
`error`, not a failed request. While the mode is `off`, the result of a check the user asked
for shows until the mode changes (`asked` in the saved row). A development build answers 409.

1. **Download.** Only a release that isn't a pre-release and is newer than the running one.
   The archive for this OS and architecture (`sandbox-studio_<tag>_<os>_<arch>.tar.gz`, `.zip`
   on Windows) and `checksums.txt` must be assets of that release on
   `github.com/<repo>/releases/download/<tag>/`. They go to `<data>/updates/<tag>/`.
2. **Verify.** The archive must match its line in `checksums.txt`, and GitHub must have a build
   provenance attestation for its digest (`verify.go`): a Sigstore bundle whose certificate
   GitHub Actions issued to `.github/workflows/release.yml@refs/tags/<tag>` of this repository,
   with a signed certificate timestamp and a Rekor entry, checked against Sigstore's
   public-good trusted root (fetched with TUF, cached in `<data>/updates/tuf`). The binary is
   then unpacked next to the running one (the directory must be writable) and must answer
   `studio version` with the tag.
3. **Wait for idle.** No chat turn, template build, sign-in, fork, rebase, disk resize, export,
   restore or import may be running; Studio checks again every two minutes and the UI says what
   it waits for, until the user restarts now. An agent working in a terminal doesn't hold an
   update: its VM is detached, so it keeps running and only its connections drop for a moment.
4. **Back up** the database with `VACUUM INTO` to `<data>/updates/<tag>/studio-<old>.db`, and
   the Studio repositories beside it as `studio-<old>.repos` (`internal/repobackup`). If
   something started during the backup, Studio goes back to waiting and backs up again later.
5. **Swap.** The running binary moves to `studio.old` (`studio.old.exe`) and the new one takes
   its name. Renaming first works on Windows too, where a running executable can't be
   replaced. The install record `<data>/updates/install.json` (`Pending`) is written. The
   tray and the app next to it are swapped the same way. The `.old` binary an earlier update
   left goes first; on Windows a tray or app still running from it, not started again since,
   keeps it from being removed, so it moves aside to `studiow.old-<time>.exe` and the like,
   which a later Studio start removes once nothing runs from it.
6. **Restart.** Studio shuts down as on Ctrl-C. Under systemd it exits with status 75 and the
   unit (`Restart=on-failure`, see `internal/autostart`) starts the new binary. Studio is under
   systemd when `INVOCATION_ID` is set and Studio is the process systemd started:
   `SYSTEMD_EXEC_PID` is its PID, or, before systemd 248, systemd is its parent. A shell in a
   terminal that a systemd service started inherits `INVOCATION_ID`, and nothing would start
   Studio again there. Otherwise, on Linux and macOS, the process becomes the new binary
   (`execve`, `Restart`) with `-no-browser`: it keeps its PID, its terminal and Ctrl-C, and the
   record notes `inPlace`. On Windows the old process starts the new binary detached, outside
   the job, and waits; once the new one serves, the old one exits and logs the new one's PID.
   The console gets its prompt back, and `studio quit` stops the Studio that runs on.

## Health and rollback

The new binary reads the record before it opens the database (`ResumeInstall`) and counts
its start. Once its own `/api/auth/status` answers, it marks the record installed, removes the old
binary and the downloads of earlier installs; the backup of this install stays.

It is rolled back, meaning the old binary moves back, the new one stays as `studio.failed`,
the backup replaces the database and its WAL is dropped, when:

- it exits before serving, or doesn't serve within 15 minutes, while the old process watches
  it (`RestartUnsupervised`, Windows); the old process then starts the old binary. An exit
  without an error is a start that found another Studio on the same data, such as one the
  tray started on the new binary too: the old process waits for that one to serve instead;
- it took the old process's place and can't run, stops with an error before serving
  (`StoppedBeforeServing`; not when Ctrl-C, a closed terminal or a service manager stopped
  it, nor when another program holds its address), doesn't serve within 15 minutes (`Watchdog`) or starts a fourth
  time without having served; the process becomes the old binary again;
- under systemd, it hasn't served 15 minutes after starting (`Watchdog`), or starts a fourth
  time without having served; it exits with 75 and systemd starts the old binary;
- the old binary starts while the record still says the new one hasn't served.

A rollback reads the record first and leaves it alone once it no longer says the new binary
waits to serve, such as one another Studio marked installed meanwhile.

The 15 minutes leave room for a slow first start: it migrates the database, checks and backs
up msb's, may download msb and finds every sandbox before it serves. A binary that crashes
is rolled back as soon as it exits, so the wait only bounds one that hangs.

`store.Open` refuses a database with a newer schema than the binary knows, which is why a
rollback restores the backup instead of running the old binary on the migrated database.
It leaves the Studio repositories as they are: git only adds, a push that came in meanwhile would
be lost with them, and the older Studio writes its own generated files again and applies what main
has that its rows don't.
The outcome, installed or rolled back with the reason, shows under Updates.

## Backups before migrations

Every start, however Studio was updated (in the app, by `install.sh`, which runs
`studio restart`, or by hand), opens the database with `store.OpenBackedUp`. When the
database exists and an older Studio left it at a lower schema (`PRAGMA user_version` below
the number of migrations), it first writes a copy with `VACUUM INTO` to
`<data>/backups/studio-before-schema-<from>-to-<to>-<time>.db` (`paths.Backups`), owner-only,
and logs it. The copy is written as `<name>.tmp`, synced, renamed and the folder synced, so a
crash leaves at most a `.tmp`, which isn't listed and goes with the next prune. A new database
(no file, or `user_version` 0) and one already at this binary's schema get no copy, so tests
and the e2e Studio, which open fresh databases, pay one `PRAGMA` read.

- **Partly upgraded databases.** Each migration commits on its own, so a start that fails at
  one leaves the database between the two schemas, and a service manager starts it again.
  While the migrations run, `<data>/backups/upgrading` names the copy made before them; it
  goes once they all ran. A start that finds it, on a database above that copy's schema and
  below its target, keeps that copy instead of copying the partly upgraded database, which
  no released Studio could open.
- **The repositories.** Each copy `x.db` has the Studio repositories beside it as `x.repos`
  (`internal/repobackup`): objects and packs, which git never changes, are hard links, refs, HEAD
  and config copies. Refs are read before objects, so the updater's copy of a running Studio is
  whole too. The copy goes when its database's does.
- **Before the move into git.** `internal/gitdefault` makes `studio-before-git-<time>.db` the same
  way before its first move (`store.BackUpBeforeGit`), and moves nothing without it. It is never
  pruned.
- **`studio restore-data [copy]`** lists the copies, those in `<data>/updates` too, or puts one back
  (`store.RestoreData`): with Studio's lock held, it writes both beside their places, moves what is
  there to `<data>/backups/replaced-<time>`, and renames them in, all or nothing.
- **Pruning.** Of each schema the copies were made from only the newest stays; of those the
  three newest (`store.BackupsKept`), and the one from the oldest schema, so that a few
  upgrades in quick succession still leave the copy the Studio from before them opens.
- **Space.** The copy needs about the database's used pages plus 64 MiB for the migrations
  that follow. Without that much free in `<data>/backups`, Studio refuses to start and says
  how much it needs: migrating without a copy could leave a database no older Studio can
  open, and a disk that full would likely fail the migrations too. An in-app update in place
  rolls back on that error like on any other before serving.
- **The updater's copy.** An in-app install has just written `<data>/updates/<tag>/studio-<old>.db`
  (owner-only; `Resume.Backup`). When that copy has the database's schema, it is hard-linked
  into `<data>/backups` instead of copied again, which costs no time or space; the updater's
  cleanup of earlier installs later removes only its own name. A failed link (another file
  system) falls back to `VACUUM INTO`.
- **Errors.** A migration that fails names the copy from before the upgrade. An older binary
  refusing a newer schema (`ErrNewerSchema`, from `store.OpenBackedUp` and from
  `store.SchemaFits`, which `studio restart` asks first) names the newest copy made from its
  own schema, else from the highest below it. The way back is to stop Studio, run
  `studio restore-data <copy>` and start the older Studio. Releases up to v0.43.0 name no copy: their message
  says "this one knows N", and the copy is the newest `studio-before-schema-N-…`.
