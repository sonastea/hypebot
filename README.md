# HypeBot

> HypeBot is a discord bot that plays a user selected song upon entering a voice channel.

## Running HypeBot

Download the latest binaries

1. Go to [releases](https://github.com/sonastea/hypebot/releases) and download the latest version.
2. Follow the provided instructions and you are set.

Building from source

1. Clone this repository.
2. Build the binary with `go build ./cmd/hypebot`
   and an executable named "hypebot" will be created.
3. Export your cookies as a `cookies.txt` in the root directory. [(Required)](https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies)
4. Run the binary with `./hypebot[.exe] -t "bot token" -g "guild id"` depending on your os.
   - Use `-disable_potoken=false` flag to enable POToken (requires `POToken` env var).

## Running as docker container

Building the image

1. Go to root of the folder after cloning this repository.
2. Build the image with `docker build -f docker/hypebot/Dockerfile -t hypebot .`

Run the image in a container

1. Create an .env file with these variables: 
   - `TOKEN`    - Your discord bot token.
   - `GUILD_ID` - Your discord server id.
   - `PROXY_URL` – A proxy url to use when making requests. *(Optional)*
   - `UPTIME_KUMA_PUSH_URL` – HTTPS URL of an Uptime Kuma push monitor. See [uptime checks](MONITORING.md#uptime-checks). *(Optional)*
   - `CUSTOM_STATUS` – The custom status message for your bot. *(Optional)*
   - `POToken`  - Proof of Origin token. Only used when `-disable_potoken=false`. *(Optional)*

2. Export your cookies as a `cookies.txt` in the root directory. [(Required)](https://github.com/yt-dlp/yt-dlp/wiki/Extractors#exporting-youtube-cookies)
3. *(Optional)* If you want to use POToken, pass `-disable_potoken=false` flag and provide your `POToken` env var. [Learn more](https://github.com/yt-dlp/yt-dlp/wiki/Extractors#po-token-guide)
4. Use your discord bot token for "TOKEN" and your discord server's id for "GUILD_ID".
5. Create a docker container from the hypebot image with `docker run --env-file .env -d hypebot`.
6. Docker hypebot container should be running in the background.
   > Name your container with `docker run --env-file .env -d --name <container_name> hypebot`.

## SQLite and Compose upgrades

HypeBot owns schema upgrades. HypeServer opens the database read-only and waits
up to 30 seconds for initialization. Native binaries use `./hypebase.db` by
default; `HYPEBASE_PATH` overrides it. Compose shares `./data/` so SQLite's
WAL and shared-memory files are visible in both containers. For a **new**
installation, create the directory with `mkdir -m 700 data` before starting
Compose. Keep it on a local filesystem.

**Existing production installation:** the release workflow performs the move
and schema upgrades automatically. The host needs Bash, `flock`, Python 3 with
SQLite for the first import, and Docker Compose with `up --wait`. Leave the
current containers in place. The SSH job locks the deployment, fast-forwards
to the release commit and pulls both versioned images before replacing services.

1. On the first upgrade, [deploy.sh](.github/scripts/deploy.sh) verifies the
   old bot's file mount, stops that writer and copies SQLite to staging.
   The previous stats reader stays up. The release image runs `--migrate-only`
   with no network or Discord login. A successful copy is published at
   `data/hypebase.db` without overwriting an existing file. The old database
   stays in place. An import failure before publication restarts the previous
   writer if it was running. Unresolved container-private SQLite journals
   require recovery before retrying.
2. Later releases run migrations on the shared directory while the previous
   services are running. Pending migrations get a consistent SQLite backup
   (`*.before-v*.db`), then run in one transaction with `PRAGMA user_version`.
   Append migrations in `internal/database/db.go`; keep them compatible with
   the previous release. Split destructive changes across releases. Keep
   separate off-host backups of both the database and songs.
3. Compose replaces the bot, checks its startup marker after Discord login,
   then replaces HypeServer and checks both stats endpoints. Expect a short
   reconnect and HTTP restart; active playback and queues cannot transfer.
   If rollout fails after publication, inspect the logs and rerun the failed
   job. Never restart the legacy writer on the stale original or restore a
   snapshot over newer writes. A failed health check does not roll back data.

Set `MAX_CONCURRENT_DOWNLOADS` in `.env` to an integer from 1 to 10 (default
2). A slot covers validation, downloading, normalization and encoding.

## Private activity

`GET /stats` retains its public lifetime counts. `GET /admin/stats` is served
only on **HypeServer's own loopback** at `127.0.0.1:3001`. It has no application
authentication. Do not proxy it publicly. For Docker, run:

```bash
docker exec hypeserver wget -qO- http://127.0.0.1:3001/admin/stats
```

`servers.installed` follows Discord membership. Active windows count installed
guilds with successful playback in the preceding 24 hours, 7 days or 30 days.
`users.recorded` counts historical guild/user pairs; `users.unique` counts
distinct recorded accounts. Configured counts include only nonempty songs in
installed guilds. Playback history starts at upgrade, with UTC days. Failures
count failed joins or tracks; drops count conflicts with another channel.

Compose sends OpenTelemetry metrics to `http://otel-collector:4318` every
minute and keeps `http://hypebot:9464/metrics` available on the Docker network
for manual checks. No host port is published for metrics. If you run without
a collector, set `OTEL_METRICS_EXPORTER=prometheus` for local scraping or
`OTEL_METRICS_EXPORTER=none` to disable metrics. See [monitoring](MONITORING.md).

## Running in development

Run both apps locally using the published Docker images with bind-mounted data.

Building the images locally

1. From the root of the repository, build HypeBot with `docker build . -t sonastea/hypebot:latest -f ./docker/hypebot/Dockerfile`.
2. Build HypeServer with `docker build . -t sonastea/hypeserver:latest -f ./docker/hypeserver/Dockerfile`.

HypeBot:

```bash
docker run -d --name hypebot \
              --mount type=bind,src="$(pwd)"/songs,target=/app/songs \
              --mount type=bind,src="$(pwd)"/data,target=/app/data \
              -e HYPEBASE_PATH=/app/data/hypebase.db \
              --mount type=bind,src="$(pwd)"/cookies.txt,target=/app/cookies.txt \
              sonastea/hypebot:latest hypebot -t=$TOKEN
```

HypeServer:

```bash
docker run -d --name hypeserver \
              -p 127.0.0.1:3000:3000 \
              --mount type=bind,src="$(pwd)"/data,target=/app/data,readonly \
              -e HYPEBASE_PATH=/app/data/hypebase.db \
              sonastea/hypeserver:latest
```

## Running tests

Run `make -j3 test` to run the full Go suite and build and smoke-test both Docker
images locally. This requires Go, Docker with Buildx, FFmpeg on `PATH`, and
`TEST_TOKEN` set for the live Discord integration test.

Run `make -j2 test-images` to check only the images. It pulls current base
images, refreshes the Alpine package installs, and runs smoke checks without
network access or credentials. The images are tagged `hypebot:ci-test` and
`hypeserver:ci-test` and are never pushed by these targets. Add
`BUILDX_FLAGS=--platform=linux/amd64` to check the architecture that is deployed.

## Releases

Pull requests and merge groups run the Go suite and a disposable SQLite
deployment test. CI builds the migration binary and tests cutover while
preparing FFmpeg. It caches Ubuntu's FFmpeg and its runtime libraries for
the exact hosted runner image, then checks encoding even on a cache hit.

Each push to `master` also builds and
smoke-tests both `linux/amd64` images. Once both pass, a release is created
automatically from the [Conventional Commits](https://www.conventionalcommits.org/)
since the last tag:

| Commits since the last release | New version |
|---|---|
| `feat!:`, `fix!:` etc., or a `BREAKING CHANGE:` footer | major (`v4.0.0`) |
| `feat:` | minor (`v3.5.0`) |
| `fix:` or `perf:` | patch (`v3.4.2`) |
| only `chore:`, `ci:`, `docs:`, `test:`, `refactor:` etc. | no release |

Both Docker builds share a Go compiler cache. CI transfers that cache across
hosted runners, keyed by the Go base image digest, Alpine build package
versions, module files and Dockerfiles, so a new Go patch release or Alpine
update saves a new cache. When the key changes, the build starts from the most
recent older cache. Go validates build
inputs and the cache is partitioned by Alpine compiler and musl versions.
`docker/hypebot/slim-python.sh` trims Python to what yt-dlp needs. yt-dlp's
version is pinned in the HypeBot Dockerfile; update it often, because YouTube
changes regularly break old releases.

FFmpeg and QuickJS come from a separate `ghcr.io/sonastea/hypebot-tools` image,
so ordinary builds don't compile them. `docker/tools` pins their versions and
compiles only the audio formats the bot needs. To update them, or to move to a
new Alpine release, edit that directory and push; CI publishes the new image
before building HypeBot with it. To try a change first, run `make tools`, then
build HypeBot with `docker build` as above.

Base image pulls, Alpine package refreshes and image smoke tests still run.
The two image pushes run concurrently, as do the two registry promotions.

The release reuses the images that were tested, tags them with the version and
`latest`, creates the Git tag and GitHub release, then deploys. If a deploy
fails, rerun the failed jobs; the version is kept. Don't create or move version
tags by hand.

## Contact Me

Message me on Discord `nastea` if you have any questions. Feel free to report any bugs or create a pull request, and I'll try to respond as soon as I can.
Click the link [here](https://github.com/sonastea/hypebot/issues/new) to create an issue.
