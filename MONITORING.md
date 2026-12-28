# HypeBot monitoring

HypeBot exports OpenTelemetry metrics and can report its Discord connection
to Uptime Kuma. Both are optional. The collector, ingress and dashboards are
server infrastructure and are kept outside this repository.

## Metrics export

App Compose enables both exporters:

```dotenv
OTEL_METRICS_EXPORTER=prometheus,otlp
OTEL_EXPORTER_OTLP_ENDPOINT=http://otel-collector:4318
OTEL_METRIC_EXPORT_INTERVAL=60000
HYPEBOT_METRICS_ADDR=:9464
```

`otlp` pushes to a collector, `prometheus` serves `/metrics`, and `none`
disables both. Standalone runs default to disabled; standalone scraping
defaults to `127.0.0.1:9464`. `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT`, if set,
overrides the base URL and must include `/v1/metrics`. A configuration or bind
failure logs an error and lets the bot continue without metrics.
`--migrate-only` skips telemetry. SIGTERM gives the provider up to four
seconds to shut down.

Neither `/metrics` nor `/admin/stats` has authentication. Keep the Docker
network trusted and never proxy them publicly. To compare the two sources:

```sh
docker exec hypeserver wget -qO- http://hypebot:9464/metrics
docker exec hypeserver wget -qO- http://127.0.0.1:3001/admin/stats
```

Allow for the independent minute-long snapshot and export intervals.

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
| Website (HypeBot) | HTTP, 60 s | `https://hypebot.dev` |
| API (HypeServer) | Keyword, 60 s | `https://hypebot.dev/stats` |
| Discord bot (HypeBot) | Push, 120 s, zero retries | The bot is running and Discord acknowledged a heartbeat within 100 seconds |

The bot logs only when pushes start failing or recover.

To enable the bot monitor, create it paused, then set its HTTPS push URL as
`UPTIME_KUMA_PUSH_URL` in the private `~/hypebot/.env` and recreate the bot.
Resume the monitor once the release is running. The URL contains a token: keep
it out of Git and logs. An alert can also mean the VPS or the route to Kuma is
down; check for `Uptime Kuma push failed` in `docker logs hypebot`.
