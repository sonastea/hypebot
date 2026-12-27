# Private monitoring rollout

The application now records activity in SQLite and serves a private snapshot.
The network, telemetry, dashboards and resource limits below are proposed
changes. They are separate from the database rollout in [README.md](README.md).

## 1. Access through NetBird

1. Enroll the VPS as its own NetBird peer using a one-use enrollment key.
   Keep the management and recovery console available. Record the peer IP and
   DNS name. Do not advertise a route to the home LAN or Docker subnets.
2. Create groups for owner devices, the VPS and the Grafana host. Review the
   default all-to-all policy and any other overlapping grants. Allow owner
   devices to reach the VPS on TCP 22. Test SSH over NetBird from each
   device before restricting public SSH. Keep SSH key authentication.
3. Query the endpoint using the SSH command in the README, with the NetBird
   peer name as the SSH destination and the existing VPS key. This needs no
   separate API secret. Docker privileges grant host-level control; keep them
   with the operator. Do not give Grafana a Docker socket.
4. For direct HTTP access later, add a separate proxy in HypeServer's network
   namespace reaching `127.0.0.1:3001`. Publish the proxy's port on the VPS
   NetBird IP only. Restrict inbound TCP to the owner group in NetBird and
   enforce the interface restriction in Docker's forwarding firewall. Allow
   only `GET /admin/stats`, disable caching and reject other paths. A host
   port mapping alone cannot reach container loopback. Keep the public
   Caddy route limited to `/stats`. Use an authenticated proxy if other
   workloads in that namespace or other local users are untrusted.
5. Verify success from an owner device and denial from another peer and a
   public client, including IPv6. Repeat after reboot and with NetBird stopped;
   no service should fall back to a wildcard interface.

## 2. Telemetry and infrastructure

Run Grafana on the home Proxmox host. Keep the existing Prometheus on the VPS
so ingestion continues during a home outage. Give only the Grafana peer access
to a read-only query proxy over NetBird. Bind Prometheus and Loki to loopback
or internal Docker networks after checking existing clients. Keep Loki private:
it includes authentication and application logs. Disable anonymous Grafana
access. Check Prometheus retention and disk use before increasing scrape volume.

Instrument HypeBot with the OpenTelemetry Go metrics SDK and Prometheus
exporter. Scrape `hypebot:9464/metrics` every 15 seconds over a dedicated
Docker network with Prometheus. Remove the bot from the shared Caddy network
if it has no dependencies there; retain outbound Discord and download access.
Do not publish 9464. Start without a Collector. Add OTLP and a Collector only
if traces or another backend are needed.

| Proposed exported series | Instrument and event |
| --- | --- |
| `hypebot_playbacks_total{outcome}` | Counter at `playOrQueue`: played, failed or dropped, once per outcome |
| `hypebot_voice_sessions_total{operation,result}` | Counter per join or leave attempt, including timeouts |
| `hypebot_voice_join_duration_seconds`, `hypebot_queue_wait_seconds` | Histograms from join request to ready, and enqueue to start |
| `hypebot_voice_connections`, `hypebot_queue_depth` | Gauges for open connections and pending tracks across guilds |
| `hypebot_downloads_active`, `hypebot_downloads_waiting` | Gauges around semaphore acquisition and release |
| `hypebot_downloads_total{result}`, `hypebot_download_duration_seconds` | Completion counter and duration histogram; bounded results such as ok, validation, fetch, encode |
| `hypebot_gateway_events_total{kind}` | Counter for READY, RESUMED and disconnect; track outgoing voice updates separately from received events |
| `hypebot_stats_write_errors_total{operation}` | Counter for membership, reconciliation and activity write errors |
| `hypebot_guilds{state}`, `hypebot_active_guilds{window}`, `hypebot_users{kind}`, `hypebot_themesongs` | Observable gauges from a cached `guild.Store.Activity` snapshot refreshed once a minute, with a last-success timestamp |

Use fixed label sets. Never label with IDs, URLs, paths, usernames, IPs or
raw errors. Count playback outcomes even if the SQLite write fails. Use
Prometheus `increase()` for recent events and SQLite for persistent totals.
Use duration buckets covering 0.1 through 30 seconds and extend queue/download
buckets to 120 seconds. Test that a scrape never blocks playback or waits for
the database, and check actual exporter names before provisioning dashboards.

Build panels for installed vs. active guilds, daily outcomes, peak connections,
queue wait, p95 join time, download backlog and memory. Combine them with
cAdvisor and Node Exporter CPU throttling, available RAM, CPU steal and disk.
Start alerts for scrape failure over two minutes, any OOM kill, sustained
available RAM below 300 MiB, or repeated stats write errors. Require at least
20 attempts before alerting on a playback failure percentage; chart dropped
requests separately.

## 3. Capacity and backend follow-up

On the observed 2-vCPU, 1.9-GiB VPS without swap, start with two download
slots. Stage these **trial ceilings**, monitoring the whole host during two
simultaneous 15-second conversions alongside playback:

| Container | CPU | Hard memory limit |
| --- | ---: | ---: |
| HypeBot | 1.0 | 768 MiB |
| HypeServer | 0.25 | 128 MiB |

Measure peak memory, CPU throttling, download wait and playback errors for
a week. If memory pressure increases, reduce downloads to one before raising
limits. Revert a CPU cap if it introduces audible gaps. Keep new dashboard and
trace storage off this VPS.

For history, add a private `GET /admin/stats/history?days=30` with a bounded
1–90 day range, UTC zero-filled days and aggregate outcomes from
`DailyGuildStats`. Keep per-guild data out of public responses. Decide a
retention policy before pruning daily rows: today's all-time outcome totals
sum those rows. Preserve totals separately if pruning. Record the rollout
date on dashboards because the first 30 days are a partial activity window.
Before sharding, implement shard-scoped reconciliation; the current snapshot
assumes a single Discord shard. Consider bounded download queues, subprocess
deadlines and an outbound Gateway budget based on observed load.
