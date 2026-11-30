# Security policy

## How to report a vulnerability

The preferred channel is **Report a vulnerability** on the Security tab of this repository (GitHub private vulnerability reporting). It stays private between you and the maintainers and supports discussion in place.

If that channel is unavailable, write to the author directly: **null0x1sec@proton.me**.

## What to include

- the version you run: the output of `chainhound version`, or the commit hash you built from
- reproduction steps: what you did, on which address, page or input
- expected behavior and the actual behavior you observed
- the impact: what it does to the user's machine, session, keys or data

A report with these four points gets triaged. You receive a first answer within **7 days**.

## Ground rules

- **Do not open a public issue** before the fix ships. A public thread puts every user of the tool at risk while the patch is not ready.
- **Text only.** Do not attach archives, binaries or links to third-party repositories that must be built or executed. Vulnerability reports written in plain text are accepted; anything that must run to be understood is not.

## Scope

In scope: code execution through decoded documents, credential or session disclosure, file access outside the data directory, server-side request forgery, permissions wider than owner-only.

Out of scope: wallet, token or website findings (that is what the tool is for), provider rate limits and coverage gaps, anything requiring a compromised operating system.
