# Security policy

Sandbox Studio's job is to contain untrusted agents, so a way for a sandbox to reach the
network without passing the gateway, read a secret, push without review, control the
browser outside the broker's policy, or reach the Studio UI or API is a vulnerability.

## Reporting

Report vulnerabilities privately through GitHub:
[Security → Report a vulnerability](https://github.com/lukaskoebe/sandbox-studio/security/advisories/new).
Please don't open a public issue. Include the Studio version (`studio version`), the host OS,
and steps to reproduce.

The maintainer aims to acknowledge a report within 7 days, and for a high or critical severity
issue to release a fix, or agree a plan for one with you, within 30 days. These are aims, not
promises. Fixes are released as soon as they are ready, and the advisory is published with the
release, crediting you unless you prefer otherwise.

Studio runs sandboxes on [microsandbox](https://github.com/superradcompany/microsandbox), which
boots them with libkrun and its own guest kernel. If a bug lies there, such as a way out of
the VM, report it to that project too, through its repository's
[security page](https://github.com/superradcompany/microsandbox/security).

## Known limits

These are by design, so they aren't vulnerabilities on their own:

- A Claude subscription that signs in on the computer is the one secret a computer holds: Claude
  Code keeps its sign-in in the computer's home, where the agent can read it, and Studio never
  holds it. Studio doesn't read, copy or export it, refuses to hand it out through its own
  channels, and holds requests carrying its shape to other hosts on connections it terminates;
  a spliced connection, or an encoded copy, gets past that. Sign out on the computer ends it.

- A browser session lasts 30 days unless it's ended. Each `studio_session` cookie names a row
  in Studio's database, checked on every request: logging out deletes it, and Settings →
  General lists the sessions and has Sign out everywhere, which ends them all. Until then, a
  stolen cookie works against that computer's loopback address. Stealing it takes access to
  the user's browser profile or files.
- The one-time login ticket shows in `studio.log` (mode 0600) and in the arguments of the
  command that opens the browser. It works once, for ten minutes, on a server that answers
  only loopback names.

See [docs/api.md](docs/api.md#auth) for how Studio authenticates.
[What Studio protects, and what it doesn't](https://lukaskoebe.github.io/sandbox-studio/threat-model/)
lists the other limits, such as data leaving through hosts you allowed.

## Supported versions

Studio is an alpha: only the latest release gets security fixes. Upgrade before reporting
when you can.

## Audits

Studio hasn't been independently audited. Treat it as alpha software: its isolation rests on
the microVM boundary and on the policies described in [docs/](docs/), which have been tested
but not reviewed by a third party.
