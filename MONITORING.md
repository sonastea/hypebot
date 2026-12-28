# HypeBot monitoring in SigNoz

## Data flow

One collector on the HypeBot VPS sends OTLP/HTTP over NetBird to the
dedicated SigNoz server. Only this collector needs a SigNoz destination.
All pipelines set `host.name=hypebot` and `deployment.environment.name=production`.

| Input | `service.name` | What reaches SigNoz |
| --- | --- | --- |
| HypeBot → `http://otel-collector:4318/v1/metrics` | `hypebot` | Application metrics and cached SQLite aggregates |
| Host `/hostfs`, read-only | `hypebot-host` | CPU, memory, disk I/O and root filesystem every 30 seconds |
| Docker stats through a private Unix socket | `hypebot-host` | Container metrics every 30 seconds; select `container.name` |
| Caddy `hypebot.log` | `hypebot-caddy` | HTTP requests, status, duration, size, client address and normalized path |
| Docker journal | `hypebot` or `hypeserver` | Fixed event descriptions, grouped by container name |
| Kernel journal | `hypebot-host` | `Kernel OOM kill` for matching kernel kill messages |

The collector and bot publish no monitoring ports. Other containers on
`caddy_default` can reach the unauthenticated OTLP receiver and, during
dual export, the bot's `/metrics`. Keep this network trusted. Never proxy
these endpoints or `/admin/stats` through Caddy. The [private activity
endpoint](README.md#private-activity) stays on HypeServer loopback.

## Collector installation and changes

The [collector files](monitoring/otel-collector/) are deployed separately
from the app release. Keep the VPS copy in `~/docker/otel-collector` and the
operations copy in `~/fun/kpoppop-grafana-backup/signoz/hypebot` synchronized
with this directory, including `.dockerignore`. Never copy runtime secrets.
The collector requires the external `caddy_default` network, Docker's socket
at `/run/docker.sock`, a persistent journal and a NetBird route permitting
TCP 4318 to SigNoz. A GET to the receiver's `/v1/metrics` should return 405.

1. In the VPS collector directory, set `SIGNOZ_ENDPOINT` to the private
   HTTP base URL including port 4318 and `JOURNAL_GID` to the result of
   `stat -c %g /var/log/journal` in a private mode-0600 `.env`. Do not add
   `/v1/metrics` to this URL; the exporter also sends `/v1/logs`.
2. The Caddy Compose override binds `../caddy/logs` to `/var/log/caddy`.
   The directory and active file must be readable by UID 0 without DAC
   override (production uses root ownership, modes 0700 and 0600). Back up
   container-local logs before applying a new mount. Recreate Caddy only
   when its configuration requires it, then check `/stats` and public
   denial of `/admin/stats`.
3. From `~/docker/otel-collector`, validate the exact build before startup:

   ```sh
   docker compose config -q
   docker compose build otel-collector
   docker compose run --rm --no-deps docker-stats-proxy haproxy -c -f /usr/local/etc/haproxy/haproxy.cfg
   docker compose run --rm --no-deps otel-collector validate --config=/etc/otelcol/config.yaml
   docker compose up -d --no-build --wait
   docker stats --no-stream otel-collector
   docker exec otel-collector cat /sys/fs/cgroup/memory.events
   ```

   For edits to bind-mounted configuration files, recreate the affected
   service after validation so that it loads the new file. Check SigNoz
   after two collection intervals; container startup alone cannot prove delivery.

The image copies contrib **0.167.0** into Debian trixie with `journalctl`
(systemd 257, matching the host series). The stock image lacks this command.
The readers follow new messages and store cursors alongside Caddy file offsets
in the `state` volume. Only the active Caddy file is ingested on first start.
The collector drops raw application messages and journal metadata, including
command lines. Caddy drops headers, query strings and arbitrary paths.
Client IPs remain for the existing visitors/IP panels; restrict access and
retention accordingly. Raw local logs may contain sensitive data.

Only HAProxy mounts Docker's root-equivalent socket. It has no network,
accepts GET/HEAD on an allowlist of Docker API paths and shares a private
Unix socket with the collector. Inspect responses can still contain secrets.
Never grant another workload access to either socket. The collector drops
all capabilities and masks the host runtime, home and Docker data directories.
Treat the remaining read-only host and journal access as privileged.

The collector has a 250 MiB container limit, 150 MiB memory limiter with
40 MiB spike allowance and `GOMEMLIMIT=120MiB`. HAProxy is limited to 32 MiB.
The Go limit excludes journal readers and file cache. Check `memory.stat`,
`memory.peak` and `memory.events` alongside Docker's working-set estimate.
The exporter queue is bounded and in memory; prolonged outages can lose data.

## Bot release and verification

v3.5.0 predates instrumentation. Pushing the feature to `master` triggers
the normal release workflow, including a bot reconnect and HypeServer restart.
There is no new schema migration. During the comparison period Compose sets:

```dotenv
OTEL_METRICS_EXPORTER=prometheus,otlp
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318
OTEL_METRIC_EXPORT_INTERVAL=60000
HYPEBOT_METRICS_ADDR=:9464
```

Standalone runs default to disabled; standalone scraping defaults to
`127.0.0.1:9464`. `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, if set, overrides
the base URL and must include `/v1/metrics`. A configuration or bind failure
logs an error and lets the bot continue without metrics. `--migrate-only`
skips telemetry. SIGTERM gives the provider up to four seconds to shut down.

After two exports, filter SigNoz metrics by `service.name = 'hypebot'` and
`host.name = 'hypebot'`. Compare latest values with the two private sources:

```sh
docker exec hypeserver wget -qO- http://hypebot:9464/metrics
docker exec hypeserver wget -qO- http://127.0.0.1:3001/admin/stats
```

Start with installed guilds, unique users, configured songs and queue depth.
Allow for the independent minute-long snapshot and export intervals. The
legacy monitoring stack does not scrape HypeBot itself.

## Application instruments

These are the SDK names sent over OTLP. The comparison endpoint converts
dots to underscores, adds `_total` to counters and `_seconds` to time
instruments. Histogram series appear after the first observation.

| OTLP name | Meaning |
| --- | --- |
| `hypebot.guilds` | `state`: total, installed, configured, removed |
| `hypebot.active.guilds` | `window`: 24h, 7d, 30d; installed guilds with successful playback |
| `hypebot.users` | `kind`: recorded guild/user pairs, unique accounts, configured users |
| `hypebot.themesongs` | Configured songs in installed guilds |
| `hypebot.stats.plays.today` | Successful plays since midnight UTC |
| `hypebot.stats.playbacks.lifetime` | SQLite totals by `outcome` since activity tracking began |
| `hypebot.stats.last.success` | Unix seconds of last good SQLite refresh; zero before first success |
| `hypebot.playbacks` | Process counter by `outcome`: played, failed, dropped |
| `hypebot.voice.sessions` | `operation`: join or leave; `result`: ok, error, timeout (including late acknowledgements) |
| `hypebot.voice.join.duration`, `hypebot.voice.leave.duration` | Attempt duration histograms in seconds |
| `hypebot.voice.connections`, `hypebot.queue.depth` | Connected players and pending tracks |
| `hypebot.queue.wait` | Enqueue to dequeue, before joining, in seconds |
| `hypebot.downloads.active`, `hypebot.downloads.waiting` | Occupied slots and requests waiting for a slot |
| `hypebot.downloads`, `hypebot.download.duration` | Completions by `result` (ok, validation, fetch, encode) and duration in seconds excluding slot wait |
| `hypebot.gateway.events` | `kind`: ready, resumed, disconnect |
| `hypebot.stats.write.errors` | `operation`: activity, membership, reconcile, user, themesong |

SQLite refreshes happen off the scrape path. Failures retain the last good
snapshot. Process counters include playback outcomes even if writes fail.
Use counter increases for recent events and the SQLite gauges for exact totals.

## Uptime checks

Uptime Kuma sends the down alerts. Attach a notification channel to each monitor.

| Monitor | Type | What it checks |
| --- | --- | --- |
| Website (HypeBot) | HTTP, 60 s | `https://hypebot.dev` through the tunnel and HAProxy |
| API (HypeServer) | Keyword, 60 s | `https://hypebot.dev/stats` |
| Discord bot (HypeBot) | Push, 120 s, zero retries | The bot is running and Discord acknowledged a heartbeat within 100 seconds |

The bot logs only when pushes start failing or recover.

To enable the bot monitor, create it paused, then set its HTTPS push URL as
`UPTIME_KUMA_PUSH_URL` in the private `~/hypebot/.env` and recreate the bot.
Resume the monitor once the release is running. The URL contains a token: keep
it out of Git and logs. An alert can also mean the VPS or the route to Kuma is
down; check for `Uptime Kuma push failed` in `docker logs hypebot`.

## Dashboard and alert follow-up

After live bot verification, extend Web requests with `/stats` traffic and
latency. Keep private statistics separate: compare installed and active guilds,
user and song counts, playback outcomes, peak connections, queue wait, p95 join,
downloads, gateway events and write errors. For host and container panels use
`system.cpu.utilization` by state, `system.memory.limit`,
`system.linux.memory.available`, `system.filesystem.usage` by state and
mountpoint, `container.cpu.utilization` and `container.memory.usage.total`.
Group containers by `container.name`. Docker totals can include cache.

Planned alerts, pending live query validation:

- No `hypebot.stats.last.success` samples for three minutes (two missed
  60-second exports plus scheduling allowance).
- Last successful refresh older than 120 seconds; require persistence across
  evaluations to tolerate export/refresh alignment.
- Any `Kernel OOM kill` event. Only kills recorded by the kernel journal are
  visible; Docker stats alone do not establish a kill or attribute it to a bot.
- `system.linux.memory.available` below 300 MiB for five minutes.
- Repeated `hypebot.stats.write.errors` increases. For playback failure
  percentage require at least 20 played + failed attempts. Exclude drops.

## Cutover and rollback

Keep both stacks until explicit approval. At cutover set
`OTEL_METRICS_EXPORTER=otlp`, recreate the bot during a quiet period and
verify SigNoz before stopping the five legacy services. Keep their volumes,
configs and the collector state. A bot recreation drops active voice sessions
and queues. Use the deployed `HYPE_RELEASE` tag when running app Compose.

To roll back, start any previously stopped legacy services from `~/docker`,
restore dual export or set `OTEL_METRICS_EXPORTER=prometheus` to stop pushing.
`none` disables both. Recreate only the bot with approval. Stop the collector
and proxy from their own Compose directory if needed. Restore the previous
collector configuration from the pre-rollout backup and validate it before
restarting. Caddy can continue writing its local file independently. To undo
the mount, back up logs and recreate Caddy using only its base Compose file.
No SQLite restore is involved.

## Capacity and history

On this 2-vCPU, 1.9-GiB VPS without swap, keep two download slots initially.
Measure CPU throttling, memory, queue wait and playback errors under concurrent
conversions before trialing caps (bot 1 CPU / 768 MiB; server 0.25 CPU /
128 MiB). Reduce download concurrency first if memory pressure rises.

Activity windows are partial for the first 30 days. `DailyGuildStats` also
backs lifetime totals; preserve them before pruning. A future history endpoint
should remain private, with bounded UTC date ranges and zero-filled days.
Reconciliation assumes a single shard. Revisit queue bounds, subprocess
deadlines and Gateway budgets as usage grows.
