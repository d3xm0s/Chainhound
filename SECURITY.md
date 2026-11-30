# Security policy

Chainhound reads untrusted data: pages, provider answers and documents written by the person under investigation. Treating all of it as hostile is the design rule, not an afterthought.

## Reporting a vulnerability

Do not open a public issue. Write to **d3xm0s** - null0x1sec@proton.me with:

- what you found and which version or commit
- how to reproduce it on a public address or a synthetic input
- what it does to the user's machine, session or data

You get an acknowledgment within 72 hours. Real vulnerabilities are fixed in a dedicated release and credited (unless you prefer to stay anonymous).

## Scope of concern

- code execution or script injection through decoded documents (provider responses, pages, token metadata, ENS, labels)
- credential or session disclosure: password storage, session cookies, keys.json, notification tokens
- local file access outside `~/.chainhound` or the explicitly configured `CHAINHOUND_HOME`
- server-side request forgery through the archive, bridge and provider modules
- data written with permissions wider than owner-only

## Out of scope

- findings that describe a wallet, token or website - that is what the tool is for
- rate limits, partial coverage and unavailable public providers
- issues requiring physical access to the machine or a compromised operating system
