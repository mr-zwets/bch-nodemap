# bch-nodemap

A live map and census of the Bitcoin Cash P2P network: how many nodes are reachable, which software and versions they run, where they are hosted, and whether they follow the chain tip.

It is a successor to Bitcoin Unlimited's [cashnodes](https://gitlab.com/bitcoinunlimited/cashnodes), whose crawler stopped on 2024-04-03. Its history (2020-11-28 → 2024-04-03) is imported so charts start years back.

## Layout

| Path | What |
|---|---|
| `crawler/` | Go. `cmd/crawler` crawls the network every 10 min and writes a snapshot; `cmd/import-cashnodes` imports the BU archive. Uses [`gcash/bchd/wire`](https://github.com/gcash/bchd) (master, for BIP155 addrv2). |
| `web/` | Nuxt app: API (server routes) and frontend. |
| `db/migrations/` | Postgres schema, the contract between crawler and web. |
| `archive/` | `fetch_cashnodes.py` downloads a sample of the BU snapshot archive into `archive/data/raw/`. |
| `scripts/` | `db.sh` (local Postgres without Docker), `geoip.sh` (DB-IP Lite databases). |
| `reference/` | Untouched clones of the original cashnodes repos (gitignored). |

## How the crawler works

1. Start from DNS seeds (the list BCHN ships, plus BCHD's for testnet4 and chipnet) plus every node seen reachable in the last 7 days.
2. For each endpoint: TCP connect, `version` → `sendaddrv2` → `verack` → `getaddr`, collect `addr`/`addrv2` replies, then disconnect. No blocks or transactions are downloaded, so no synced node is needed.
3. Queue every newly learned, routable address seen in the last 24h; repeat until nothing new turns up (~1 min for mainnet with 500 workers).
4. Drop nodes of other chains that share the network magic (`Bitcoin ABC`/eCash, `Bitcoin SV`, `Lotus`), add GeoIP and reverse DNS, store the snapshot.

Onion (Tor v3) nodes are probed when `-tor 127.0.0.1:9050` points at a Tor client's SOCKS port (the VPS setup installs one); without it they are only counted as discovered, like I2P/CJDNS addresses, which are never probed. Onion probes run on their own small pool (`-tor-workers`, default 8) with a 45 s dial timeout and two attempts, because a circuit to a hidden service is slow to build and often fails the first time. The onion phase gets 4 minutes per crawl; onion addresses still queued after that are skipped (and logged), so made-up addresses in gossip cannot stall a crawl. A snapshot is saved once both pools are done, so with onion nodes a crawl takes longer than the clearnet minute. Their latency is that of the Tor circuit, and they have no GeoIP data.

## Local development

Requirements: Go ≥ 1.26, Node 24 + pnpm, `psql` client. No Docker or root needed.

```sh
scripts/db.sh setup          # portable Postgres 17 on 127.0.0.1:5433, creates db + applies migrations
scripts/geoip.sh             # DB-IP Lite city + ASN databases into .local/geoip

cd crawler && go build -o bin/crawler ./cmd/crawler && go build -o bin/import-cashnodes ./cmd/import-cashnodes && cd ..
crawler/bin/crawler -once    # one mainnet crawl → snapshot in the db
crawler/bin/crawler          # keep crawling every 10 minutes

python3 archive/fetch_cashnodes.py   # BU archive sample (hours; resumable)
crawler/bin/import-cashnodes         # import whatever has been downloaded (idempotent)

scripts/db.sh psql           # poke at the data
```

Useful crawler flags: `-network mainnet|testnet4|chipnet|regtest`, `-dry-run`, `-debug`, `-connect host:port,...`, `-no-dns-seeds`, `-workers`, `-tor`, `-tor-workers`. Regtest example against a local node: `crawler/bin/crawler -network regtest -no-dns-seeds -connect 127.0.0.1:18444 -once -dry-run -debug` (use the port your regtest node listens on).

Tests: `cd crawler && go test ./...`

## Deployment

`deploy/` runs everything on one Debian 13 VPS without Docker: Postgres 17, the crawler and the Nuxt server as systemd services (user `nodemap`, checkout in `/opt/bch-nodemap`), and Caddy in front. The crawler needs a long-running process with many outbound TCP connections, so it cannot run on serverless platforms.

```sh
# from a checkout you trust: the scripts and unit files run from this copy,
# never from the nodemap-owned checkout on the server
scp -r deploy vps:
# once, after installing Node.js, Caddy and postgresql-17 (re-runnable):
sudo bash deploy/setup.sh [domain]    # no domain: plain HTTP on :80; a domain turns on HTTPS and is remembered
# every deploy, as the admin user (no password needed):
bash ~/deploy/deploy.sh               # pull, build, migrate, then switch and restart
```

Deploys build the crawler to `bin/*.new` and the web server into a copied release under `/var/lib/nodemap/web` (the last 3 are kept), and only switch over after the migrations succeed. Changes to `deploy/` itself are not picked up from the pull: review them, copy them over, and re-run `setup.sh` (which installs units but restarts nothing; the next deploy does).

The services reach Postgres over its Unix socket with peer auth, so there is no database password. GeoIP data refreshes monthly (`nodemap-geoip.timer`). Logs: `journalctl -u nodemap-web -u nodemap-crawler`. `docker-compose.yml` is an alternative container setup.

## Data notes

- `snapshot_nodes.height` is the start height a node reports in its `version` message, so being 0–1 blocks behind is normal. Nodes far behind the tip are most likely stuck at a past network upgrade (e.g. all BCH Unlimited nodes as of Oct 2026).
- Onion nodes are part of `snapshots.reachable` and counted separately in `snapshots.reachable_onion`. A node that listens on both an IP and an onion address is two rows, and nothing in the protocol links them, so the site and API leave onion nodes out unless asked (`tor=1`, the "Include Tor nodes" switch).
- GeoIP data by [DB-IP](https://db-ip.com) (CC BY 4.0). MaxMind GeoLite2 `.mmdb` files work as drop-in replacements.

## License

MIT, see [LICENSE](LICENSE). GeoIP data is not included; `scripts/geoip.sh` downloads it under its own CC BY 4.0 licence.
