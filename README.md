# Chainhound

Multi-chain investigation engine for on-chain detectives, OSINT researchers and law enforcement.

Chainhound automates the routine of crypto investigations: it traces fund flows across blockchains, clusters addresses into entities, detects laundering patterns, attributes known actors and produces ready-to-publish case reports - from a single binary with zero configuration.

Built by **d3xm0s** - null0x1sec@proton.me

![Chainhound dashboard](docs/dashboard.png)
![Chainhound context menu](docs/context-menu.png)

## Why Chainhound

On-chain investigators jump between 20+ disconnected services: explorers, bridge scanners, archive sites, graph tools. Chainhound fuses the whole workflow into one engine that runs entirely on free public APIs - no API keys, no accounts, no paid tiers.

## Capabilities

- **Auto chain detection** - paste any address, the engine identifies BTC / EVM / Solana / Tron by format
- **Multi-chain scan** - one EVM address is probed across Ethereum, BSC, Polygon, Arbitrum, Optimism and Base in parallel, exposing cross-chain actors instantly
- **Fund tracing** - BFS over outflows builds the money flow graph hop by hop, aggregating repeat flows and capping dust
- **Entity clustering** - common-input heuristic groups BTC addresses controlled by the same key holder (the same technique behind commercial blockchain forensics)
- **Laundering detection** - peel chains, equal-amount smurfing, consolidation points, mixer exposure, exchange cashout exits
- **Attribution database** - built-in labels for OFAC sanctioned addresses, exploiters (Lazarus Group operations), mixers (Tornado Cash) and major exchange wallets
- **24/7 watcher** - polls an address and alerts on every new movement, with attribution tags on counterparties
- **Case reports** - one command produces a full markdown report: findings, fund flows, mermaid graph, explorer links, archived evidence
- **Evidence archiver** - preserves scam pages on Wayback Machine and Archive.today before they get deleted
- **Web dashboard** - local interactive graph UI with physics layout, node inspection and findings panel

## Install

```bash
git clone https://github.com/d3xm0s/chainhound
cd chainhound
go build -o chainhound .
```

Requires Go 1.21+. No third-party dependencies.

## Usage

### Scan - instant recon

```bash
chainhound scan 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
```

Detects the chain, shows balances per network, attribution tags and recent counterparties with labels.

### Trace - follow the money

```bash
chainhound trace <address> -depth 2 -max 60 -min 0.001 -json graph.json
```

Builds the outflow graph and runs every detector against it.

### Cluster - one entity, many addresses

```bash
chainhound cluster bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h -tx 25
```

Common-input union-find over the address history. Addresses co-spent as inputs share one owner.

### Profile - who is the holder

```bash
chainhound profile 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
```

Identity signals: first funder (often the holder's other wallet or his exchange), KYC leverage points (every exchange the wallet touches holds identity records), activity timezone, bot-vs-human detection, burner wallet age, reverse ENS records.

### Deanon - the full dossier

```bash
chainhound deanon <address> -json dossier.json
```

Everything about the subject in one report: balance and volumes per asset, top money sources and destinations with attribution, exact mixer identification (Tornado pool by denomination, CoinJoin signatures), the funding chain walked back to a legally identifiable entity, entity type, region hint, ENS, and ready OSINT pivots (Twitter, GitHub, Google, Chainabuse).

### Watch - never miss a movement

```bash
chainhound watch <address> -interval 60s -min 0.01 -log case.log
```

Alerts on balance changes and new transactions, tags known counterparties, logs to file.

### Report - publish-ready case file

```bash
chainhound report <address> -name my-case -depth 2 -evidence "https://scam.site,https://t.me/scamchannel"
```

Produces `my-case-report.md` with findings, flow tables, a mermaid graph and archived evidence links.

### Serve - interactive dashboard

```bash
chainhound serve -listen 127.0.0.1:8080
```

Open http://127.0.0.1:8080 - paste an address, watch the graph build itself.

### Archive - preserve evidence

```bash
chainhound archive https://scam-site.com
```

Submits the page to Wayback Machine and prints both archive links.

## Data sources

| Chain | Provider | Keys required |
|---|---|---|
| Bitcoin | mempool.space | no |
| Ethereum + EVM | Blockscout instances (6 networks) | no |
| Solana | public mainnet RPC | no |
| Tron | TronGrid | no |
| TON | toncenter | no |
| XRP | public ledger cluster | no |
| Litecoin / Dogecoin / Bitcoin Cash | Blockchair | no |

## Detection heuristics

| Detector | What it catches |
|---|---|
| mixer-exposure | direct hops to mixers, sanctioned entities, known exploiters |
| peel-chain | chains where bulk value keeps moving to a fresh address while small amounts peel off |
| equal-amounts | repeated identical flows - mixing or structured smurfing |
| common-funder | graph nodes funded by one source - links wallets to one entity |
| consolidation | collection points gathering from many sources before cashout |
| exchange-exit | flows terminating at labeled exchanges - subpoena targets |

## License

MIT - free for the community, forever.

---

**d3xm0s** - null0x1sec@proton.me
