# Chainhound

Multi-chain investigation engine for on-chain detectives, OSINT researchers and law enforcement.

Chainhound automates the routine of crypto investigations: it traces fund flows on supported blockchains, groups observed co-spends, flags transaction patterns, applies local address labels and exports case reports - from a single binary with zero configuration.

Built by **d3xm0s** - null0x1sec@proton.me

English version · [Русская версия](README.ru.md)

![Chainhound dashboard](docs/dashboard.png)
![Chainhound risk engine](docs/risk-tab.png)

## Why Chainhound

On-chain investigators jump between 20+ disconnected services: explorers, bridge scanners, archive sites, graph tools. Chainhound combines graph exploration, sampled transaction analysis, address labels and case export in one local application. Its adapters use public endpoints and report coverage where supported.

## Capabilities

- **Auto chain detection** - identifies supported BTC / EVM / Solana / Tron / TON / XRP / LTC / DOGE / BCH address formats
- **Multi-chain scan** - one EVM address is probed across Ethereum, BSC, Polygon, Arbitrum, Optimism and Base in parallel, showing activity for the same address on each network
- **Fund tracing** - BFS over outflows builds the money flow graph hop by hop, aggregating by network and asset and applying the configured minimum amount
- **Risk engine** - transitive illicit exposure scoring: sampled funding paths followed within a network and asset, weighted by category (sanctioned / exploit / mixer) and distance, compressed into a 0-100 score with verdict bands and upstream coverage
- **Demix engine** - statistical Tornado Cash linkage: matches pool withdrawals against same-denomination deposits inside the time window, ranks observed candidates by an uncalibrated timing weight and reports scan coverage
- **Behavioral fingerprint** - 24h/7d activity histograms, burst patterns, counterparty shape and flow ratios per wallet, plus a descriptive similarity score when both samples have enough activity
- **Entity clustering** - common-input heuristic groups observed BTC input co-spends as an investigative lead
- **Laundering detection** - peel chains, equal-amount smurfing, consolidation points, mixer exposure, exchange cashout exits
- **Attribution database** - built-in labels for OFAC sanctioned addresses, exploiters (Lazarus Group operations), mixers (Tornado Cash) and major exchange wallets
- **24/7 watcher** - polls a bounded window of recent movements and tags labeled counterparties
- **Case reports** - one command produces a full markdown report: findings, fund flows, mermaid graph, explorer links, archived evidence
- **Evidence archiver** - submits pages to Wayback Machine and provides an Archive.today lookup
- **Web dashboard** - local interactive graph UI with node inspection, per-node cached tabs (info / profile / dossier / risk / demix), investigator flags, CSV export and a workspace that survives page refresh

## Install

```bash
git clone https://github.com/d3xm0s/chainhound
cd chainhound
go build -o chainhound .
```

The source supports Go 1.21+. Build releases with a supported Go toolchain at its current security patch level. The application uses only the Go standard library.

## Usage

### Scan - instant recon

```bash
chainhound scan 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
chainhound scan 0x098B716B8Aaf21512996dC57EB0615e2383E2f96 -chain ethereum -limit 25
```

Shows balances, attribution labels and recent activity with chain and transaction ID. For an EVM address, `-chain` selects `ethereum`, `bsc`, `polygon`, `arbitrum`, `optimism` or `base`. Leaving it unset queries all six. `-limit` sets the requested activity sample size from 1 to 100, default 10. The adapter may sample transactions, signatures or transfer events depending on the provider.

### Trace - follow the money

```bash
chainhound trace <address> -depth 2 -max 60 -min 0.001 -timeout 2m -json graph.json
```

Builds a graph of the root address's sampled inflows and outflows, then follows downstream outflows up to the configured depth. The trace requests a sample of up to 25 per visited address and groups flows by network and asset. Later EVM hops read the network of the incoming graph edge. The JSON export includes provider read outcomes and reported limits under `graph.coverage`.

The addresses of one hop are read side by side on EVM networks and one at a time on networks served by a single public API. Every read has a 30 second deadline and the whole trace a time budget (`-timeout`, 2 minutes by default, 90 seconds in the dashboard): when it ends, what was read by then is reported. Attributed shared services - exchanges, pools, routers, bridges, mixers - stay on the graph but are not walked into, because what leaves them is not the money that entered. Such a node carries `not_followed` with the reason, and so does an address whose history did not arrive in time. Trace a service directly to read it as the subject. Names chosen by the holder, such as ENS records, never make an address a service.

### Cluster - one entity, many addresses

```bash
chainhound cluster bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h -tx 25
```

Lists distinct co-inputs from sampled transactions that include the subject as an input. Co-spend is a lead that can include participants in a collaborative transaction.

### Profile - observed wallet activity

```bash
chainhound profile 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
```

Sampled funding source, activity window, labeled counterparties and reverse ENS records when available.

### Deanon - the full dossier

```bash
chainhound deanon <address> -json dossier.json
```

Summarizes the observed flows, labeled counterparties, funding leads, ENS records and external research links.

### Risk - illicit exposure score

```bash
chainhound risk <address> -depth 2 -timeout 2m -json risk.json
```

Walks sampled funding sources back hop by hop, weighs touchpoints with sanctioned entities, exploiters and mixers by distance, and compresses observations into a 0-100 score with verdict bands. Missing reads, reported coverage limits or a funding search cut short by the source cap produce INCOMPLETE. NO FLAGS describes the retrieved sample.

The funding sources of one hop are read together inside a time budget (`-timeout`). A source that does not answer within 30 seconds or is not reached in time is reported and makes the result INCOMPLETE. Attributed shared services among the sources are set aside instead of examined: the funders of an exchange or a pool are its other customers, not the subject, and counting them would turn the money of strangers into exposure. Direct contact with such a service is still scored. Everything left unexamined is listed under `not_followed` with the reason. When public labels cannot be reached the walk goes on without them and says so in `coverage.samples`.

### Demix - Tornado Cash linkage

```bash
chainhound demix 0x104f4A9204a28536c0Bf548eE9F14A7c16c1FE05
```

Lists the subject's own mixer deposits, and for every withdrawal from a Tornado pool ranks the candidate depositors by a relative timing weight within the observed candidates. Reports truncated or failed provider reads. Ethereum mainnet.

### Fingerprint - activity similarity

```bash
chainhound fingerprint <address> -compare <other address>
```

Extracts the behavioral signature (activity hours, weekdays, burst rate, counterparty shape, flow ratio) and compares observed patterns on a 0-100 scale. Each address needs at least 10 distinct dated transactions across three active days.

### Watch - poll recent activity

```bash
chainhound watch <address> -interval 60s -min 0.01 -log case.log
```

Alerts on balance changes and newly observed transfers, tags labeled counterparties and can write a log. Each poll reads a bounded provider window and the checkpoint lives in memory for the running process.

### Report - publish-ready case file

```bash
chainhound report <address> -name my-case -depth 2 -evidence "https://scam.site,https://t.me/scamchannel"
```

Produces `my-case-report.md` with findings, flow tables, a Mermaid graph, sampled transaction IDs, provider coverage and archive references. UTXO outputs that lack an attributable sender appear in a separate table.

### Serve - interactive dashboard

```bash
chainhound serve -listen 127.0.0.1:8080
```

Open http://127.0.0.1:8080 and trace a public address. Estimated USD values use current CoinGecko quotes where available. The price API returns the oldest included quote timestamp in `X-Prices-As-Of` and omits quotes older than 15 minutes.

Click or tap a graph line to inspect its transfers, amounts, UTC times and explorer links. Graph filters select a network, asset or UTC date range within the loaded history. Edge totals and the CSV reflect that selection. Graph data sources follows the network filter and lists successful reads, provider errors and unqueried block ranges. Expanding a node uses the selected network, or the only network observed on its connections. Nodes with ambiguous EVM connections use multi-network discovery.

On Ethereum mainnet a contract payout appears as an internal ETH transfer from the contract to the recipient. Open the line to see each payment, its exact amount, its call index and the parent transaction. Deposits and payouts of a shared pool have separate transaction records. Their presence on the same graph does not establish which deposit funded a payout.

### Archive - preserve evidence

Use `chainhound archive -lookup https://bitcoin.org/bitcoin.pdf` to look up an existing snapshot without submitting a capture request.

```bash
chainhound archive https://scam-site.com
```

The default action submits the page to Wayback Machine. Use `chainhound archive -lookup <url>` to find an existing snapshot without submitting the page. Both modes include an Archive.today lookup link.

## Investigation hub

The dashboard started by `chainhound serve` also serves an investigation hub at `/hub`, next to the graph. The inspector, bridge lookup and address attribution are also available from the terminal.

| Tool | Terminal | What it does |
|---|---|---|
| Inspector | `chainhound tx <hash>` | finds a transaction by hash on every network its format allows and decodes it into one shape: initiator, target, every value movement, fee and USD value at the moment it settled |
| Bridges | `chainhound bridge <hash or address>` | resolves both sides of a cross-chain transfer, or lists the bridge history of a wallet |
| Attribution | `chainhound intel <address>` | names and risk flags of an address collected from public sources |
| Monitor | hub only | watchlist with alerts on new movements |
| Cases | hub only | case files with subjects, evidence and export |

Bridge lookups run on every installation. The dashboard and its API show the route, transfer receipts and aggregate coverage. Run `chainhound bridge <hash or address> -json report.json` for local adapter diagnostics. For an existing API client that needs the adapter catalog and per-adapter results, start its server with `CHAINHOUND_BRIDGE_DIAGNOSTICS=1`. This adds those fields to all responses from `/api/v1/meta` and `/api/v1/bridge` on that installation.

The local command `chainhound tools [subject]` reads a private JSON catalog from `~/.chainhound/arsenal.json`, or from `$CHAINHOUND_HOME/arsenal.json` when that directory is configured. The repository and binary contain only the loader. Keep the file outside the checkout with owner-only permissions. It is optional for all other commands and the dashboard.

```bash
chainhound tx 0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b
chainhound tx 7116d3611805d105ef4550d358bec903f5439f0631e4d817475d861e0642c13a -chain tron
chainhound bridge 0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2
chainhound intel 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
```

Two lookups you can reproduce without an API key.

- Run `chainhound bridge 6e83f4d4b792321df2d60070a0d588a988e6360afb73176014962a1b8c9b2acb` to see Allbridge Core link a transfer of 850 USDT on TRON to a payout of 847.28124 USDC on Base. [Source transaction](https://tronscan.org/#/transaction/6e83f4d4b792321df2d60070a0d588a988e6360afb73176014962a1b8c9b2acb) · [Destination transaction](https://basescan.org/tx/0x81a9fdae79353629cc123d0be11987bc98d6e85aef7a8fe76cd843b353edfa6c)
- Run `chainhound intel -chain ethereum 0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2` to match the Ethereum contract to Wrapped Ether (WETH) in the Uniswap Default Token List. [Uniswap's Ethereum list](https://github.com/Uniswap/default-token-list/blob/main/src/tokens/mainnet.json)

**Ethereum address connections.** Open the connection search on the graph dashboard and enter two full Ethereum addresses. Select 0, 1 or 2 intermediaries and optionally an inclusive block range. Both directions are searched using successful value transfers, including internal ETH, ERC-20, ERC-721 and ERC-1155. The legs must share an asset contract and, for NFTs, a token ID. Transfers must be ordered by their on-chain positions. A path in ETH or other fungible tokens shows a sequence of transfers. Intermediary balances may contain funds from other sources.

The common-service filter skips labelled intermediaries and provides links for the exclusions. Unknown addresses are eligible. The upper bound defaults to a finalized block covered by the index. The result distinguishes a witnessed path, no path in the indexed range, and incomplete data. Source failures, ambiguous ordering and search limits appear in coverage. Select a path and click an edge to inspect its transaction.

Transaction inspector coverage:

- EVM networks from the built-in registry - native value, internal transfers where a public trace or Blockscout serves them, ERC-20, ERC-721 and ERC-1155 movements, decoded method names
- Bitcoin, Litecoin, Dogecoin and Bitcoin Cash - one movement per output. The sender is set only when every input belongs to one address; jointly spent inputs are listed in the notes instead of being reduced to a guessed sender
- Solana - System and SPL Token transfers from outer and inner instructions, token accounts replaced by their owners
- TRON - TRX, TRC-10, TRC-20 and TRC-721 movements plus internal TRX transfers
- XRP Ledger - payments with the delivered amount and destination tag
- TON - the value an account received and sent in one step of a message chain, by transaction or message hash

A bare 64-character hex hash is checked on every network that uses this format. Networks whose answer is uncertain are reported separately from a clean "not found", so an unanswered source never looks like an absent transaction.

Watchlists, case files and cached lists are stored in `~/.chainhound`. Set `CHAINHOUND_HOME` to a private directory outside the checkout to keep them elsewhere.

### Access

The dashboard is a single-user tool. Without a password it answers on loopback addresses only: started with a network address in `-listen`, it refuses every request.

```bash
chainhound passwd          # set or change the password, asked twice without echo
chainhound passwd -clear   # remove it
```

With a password set, the graph, the hub and both APIs ask for it at `/login`:

- the password is stored as a salted PBKDF2-SHA256 hash (600,000 iterations) in the data directory, never in the clear and never as a command argument
- a session lives in an HttpOnly, SameSite=Strict cookie, ends after 12 idle hours or 7 days, and every session ends when the password changes
- after five wrong attempts from one address each further one doubles the wait, up to 15 minutes; an IPv6 /64 counts as one address, and while wrong passwords arrive from many addresses at once each of them gets a single free attempt
- a new password must be at least 10 characters and is refused when a dictionary reaches it at once: one repeated character, plain digits, keyboard runs, common passwords
- remote password-protected sessions require HTTPS. You can also forward the loopback port with `ssh -L 8080:127.0.0.1:8080 user@host` and visit `http://127.0.0.1:8080` locally
- a TLS reverse proxy must preserve the public `Host` and overwrite `X-Forwarded-Proto` with `https`. A loopback proxy is recognized automatically. For a proxy on a separate machine, set `CHAINHOUND_TRUSTED_PROXY` to its immediate source IP and restrict backend access to that proxy
- choose a dedicated data directory owned by the service account. On Unix, keep it and its parent directories protected from writes by other users. The dashboard denies access when its authentication store is unavailable

`CHAINHOUND_ALLOW_NETWORK=1` serves a network address without any password. Use it only on a network where every peer is trusted.

### Hardening

The engine reads documents written by third parties and by whoever sent the transaction under investigation, so it treats all of them as hostile:

- a decoder that breaks down on a malformed document costs one answer: the fault is contained, logged with its stack and reported as a failed read, the server and the watchlist keep running
- every answer of a data source is capped in size, and the response cache is bounded in memory
- notification delivery uses the configured destination directly. Provider redirects reject HTTPS downgrades and cross-origin uploads. Cross-origin reads require a public destination verified at connection time
- request bodies are bounded in size and in time, request headers in size
- reports written by the command line tools and the watch log are readable by their owner only
- the decoders are covered by fuzz tests (`go test -fuzz`), which feed them arbitrary documents

## Data sources

A fresh installation uses public provider endpoints with their shared rate and history limits. The server reads optional provider tokens and private RPC URLs from its own process environment at runtime. Enter notification credentials in the local dashboard for each installation. Reusing a data directory on the same machine also reuses its notification settings.

| Network | History source | Balance source and any history fallback |
|---|---|---|
| Bitcoin | [mempool.space](https://mempool.space/api/) | mempool.space |
| Ethereum (`ethereum`) | [Blockscout](https://eth.blockscout.com/api/v2/) for direct ETH, internal ETH and ERC-20 transfers. [Routescan](https://docs.routescan.io/api/addresses) provides fallback history for direct ETH and ERC-20 | Blockscout |
| BNB Smart Chain (`bsc`) | [SQD `binance-mainnet`](https://portal.sqd.dev/datasets/binance-mainnet/finalized-head) | [PublicNode](https://bsc.publicnode.com) and [BlastAPI](https://bsc-mainnet.public.blastapi.io) for historical token metadata |
| Polygon (`polygon`) | [SQD `polygon-mainnet`](https://portal.sqd.dev/datasets/polygon-mainnet/finalized-head) | [PublicNode](https://polygon.publicnode.com) and [dRPC](https://polygon.drpc.org) for historical token metadata |
| Arbitrum One (`arbitrum`) | [SQD `arbitrum-one`](https://portal.sqd.dev/datasets/arbitrum-one/finalized-head) | [Arbitrum RPC](https://arb1.arbitrum.io/rpc) and [Nodies](https://arb-pokt.nodies.app) for historical token metadata if the primary RPC cannot read the event block |
| Optimism (`optimism`) | [Blockscout](https://optimism.blockscout.com/api/v2/) | Blockscout |
| Base (`base`) | [SQD `base-mainnet`](https://portal.sqd.dev/datasets/base-mainnet/finalized-head) | [PublicNode](https://base.publicnode.com) |
| Solana | [Solana mainnet RPC](https://api.mainnet.solana.com) | Solana mainnet RPC |
| Tron | [TronGrid](https://api.trongrid.io) | TronGrid |
| TON | [Toncenter](https://toncenter.com/api/v2/) | Toncenter |
| XRP Ledger | [Public ledger RPC](https://s1.ripple.com:51234/) | Public ledger RPC |
| Litecoin | [BlockCypher](https://api.blockcypher.com/v1/ltc/main) and [Litecoin Space](https://litecoinspace.org/docs/api/rest) | BlockCypher with Litecoin Space fallback |
| Dogecoin | [BlockCypher](https://api.blockcypher.com/v1/doge/main) and [Dogechain](https://dogechain.com/developers/api) | BlockCypher with Dogechain fallback |
| Bitcoin Cash | [Blockchain.com Haskoin](https://api.blockchain.info/haskoin-store/bch) | Blockchain.com Haskoin |

### Provider configuration

| Environment variable | Behavior |
|---|---|
| `ENVIO_API_TOKEN` | Optional server-side token for [HyperSync](https://docs.envio.dev/docs/HyperSync/hypersync-curl-examples). When set, Chainhound tries this index first after an SQD 529. |
| `CHAINHOUND_BLOCKBOOK_BSC`, `CHAINHOUND_BLOCKBOOK_POLYGON`, `CHAINHOUND_BLOCKBOOK_ARBITRUM`, `CHAINHOUND_BLOCKBOOK_BASE` | Optional base URL of a Blockbook instance for that network. |
| `CHAINHOUND_EVM_LOOKBACK_BLOCKS` | Maximum finalized block range for SQD searches on `bsc`, `polygon`, `arbitrum` and `base`. The default is `1048576`. Use a nonnegative integer. `0` sets the search floor to block 0, subject to the request timeout and provider coverage. |
| `CHAINHOUND_SOLANA_RPC` | Optional Solana mainnet JSON-RPC URL. Defaults to the public Solana endpoint above. The configured endpoint receives `getBalance`, `getSignaturesForAddress` and `getTransaction` requests. |

### History and coverage

- On the graph, select an EVM address, open **History**, choose one network or all six, and select **Load full history**. Chainhound follows native and ERC-20 transfers back to the earliest indexed activity on Ethereum, Optimism, BNB Smart Chain, Polygon, Arbitrum and Base. Ethereum also includes internal ETH transfers. Each native and ERC-20 feed pins its own finalized block.
- The progress display shows completed feeds, pages and unique transfers. Pause and resume in the same browser, including after reloading the dashboard. A failed page keeps its continuation for a retry. An active download continues as you inspect another node or line. Use **Return to history** to reopen it. **Show on graph** frames both full wallet addresses and highlights the selected transfer. If a graph filter hides that transfer, Chainhound adjusts the conflicting filter.
- `coverage.samples` describes a requested recent sample. An individual failure marked `recovered` was filled by a reserve provider. Outstanding failures and unread intervals keep the result incomplete.
- `coverage.attempted`, `succeeded` and `failed` count provider read outcomes in the requested sample. `failures` provides error details and `limits` lists reported constraints. A successful read can return zero matching records. Address history is bounded by the query and by provider retention.
- After an SQD HTTP 529, Chainhound keeps the last confirmed block and reads the remaining finalized range through a reserve index. BNB Smart Chain uses Ledger and BNBScan, Polygon uses Ledger and 3xpl, Arbitrum uses 3xpl, and Base uses Blockbook and 3xpl. Blockbook can also serve the other three networks. These reads cover successful direct native transfers and ERC-20 Transfer logs. Index coverage, pagination and RPC receipts are checked before advancing the cursor. If SQD cannot return its finalized head during overload, the network RPC supplies the finalized height.
- The dashboard and trace JSON distinguish provider failures, intervals verified by reserve indexes (`coverage.backfilled`), and ranges still unread (`coverage.limits[].unread_blocks`). If the indexes cannot verify a range, RPC can still sample up to 8 blocks for native transfers and 128 for configured token contracts. This sample leaves the missing range visible. For recent traces, the per-address result limit applies. The default lookup on these four networks tries indexed address history first. An explicitly configured positive lookback restricts the block search in recent traces. The full History tab uses its own cursors to reach the oldest available transfers.
- Solana reads finalized signatures that reference the specified address. Use a case-sensitive base58 wallet or token account public key. Wallet history can omit transactions referencing only a related token account. The adapter decodes explicit System Program, SPL Token and Token-2022 transfers from returned outer and inner instructions. The total transaction count is reported as unknown if the 1,000-signature response is full or the count request fails.
- Bitcoin, Litecoin, Dogecoin and Bitcoin Cash attribute a sending address when the available UTXO inputs resolve to one address. Mixed or truncated inputs can leave an incoming output without an attributed sender and limit which flows appear in the graph.

## Detection heuristics

| Detector | What it catches |
|---|---|
| mixer-exposure | an address labeled as a mixer on an observed network |
| sanctioned-exposure | a sanctions label for an address on an observed network |
| exploit-exposure | an address labeled in connection with an exploit on an observed network |
| peel-chain | chains where bulk value keeps moving to a fresh address while small amounts peel off |
| equal-amounts | repeated identical flows - mixing or structured smurfing |
| common-funder | distinct graph nodes with a shared observed funding source |
| consolidation | collection points gathering from many sources before cashout |
| exchange-exit | flows reaching addresses with a local exchange label |

## License

MIT - free for the community, forever.

---

**d3xm0s** - null0x1sec@proton.me
