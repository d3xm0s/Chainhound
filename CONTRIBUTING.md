# Contributing to Chainhound

Chainhound is an investigation tool. People run it on live cases, sometimes on machines with sensitive evidence. Contributions are welcome - and they are reviewed with one question first: **can this change hurt the user who runs the build?** Every pull request goes through this filter before code review starts.

## The hard rules - what never gets merged

These exist so that nobody can plant a payload in the tool:

- **No telemetry.** Nothing phones home. No analytics, no crash reporters, no "usage stats" calls, no hidden endpoints. Every network call must belong to a data source the user can see and understand.
- **No secret harvesting.** Do not read, log, store or transmit anything the user did not explicitly type into the feature you are building. No environment dumps, no credential collection, no fingerprinting.
- **No obfuscated code.** No packed loaders, no generated-at-runtime payloads, no base64 blobs, no minified bundles without source. If a reviewer cannot read it line by line, it does not ship.
- **No executable downloads.** The tool never fetches and runs binaries or scripts from the network. Assets are compiled in or embedded at build time.
- **No dependency without justification.** The project runs on the Go standard library. A new dependency needs a written reason in the pull request and must be pinned and vendored.
- **User state stays local.** Everything under `~/.chainhound` (keys, watchlists, cases) is written with owner-only permissions and never leaves the machine. Features that would move it off the machine are rejected.
- **No lures.** Do not name files, tokens or links after brands or people to make a victim click them. That is exactly what this tool hunts down.

## How to contribute

1. **Open an issue first** when the change is bigger than a typo: what it does, which command or page it touches, how you verified it on a public address.
2. Fork, branch from `main`, keep the patch focused. One feature or one fix per pull request.
3. Match the existing style: short hyphens in comments, comments that explain why rather than restate the code, no test frameworks invented on top of what the repo already uses.
4. Verify on live data before opening the pull request: run the affected command against a well-known public address (an OFAC-listed address, an exchange hot wallet, a Tornado depositor) and paste the result summary into the description.
5. `go build ./...`, `go vet ./...` and `gofmt` must be clean.

## Review checklist (what maintainers verify)

- every new outbound URL is a data source documented in README or in code comments - no second channel
- no writes outside the data directory
- no new permission request, startup hook or shell invocation
- no secret material in commits - keys, tokens, credentials do not belong in git, ever
- the change degrades honestly: offline, rate-limited and malformed responses fail visibly, never silently

## Good first improvements

- new verified address labels (only with a public source link)
- additional free data sources with failover for an existing chain
- accessibility and readability of the dashboard

---

Questions and security reports: **d3xm0s** - null0x1sec@proton.me
