# syntax=docker/dockerfile:1

FROM golang:1.27-alpine3.23 AS build-deps

RUN apk add --no-cache gcc musl-dev

FROM build-deps AS builder

ARG POToken
ARG PROXY_URL
ENV PATH="${PATH}:/app/"
ENV POToken=$POToken
ENV PROXY_URL=$PROXY_URL

WORKDIR /app

COPY go.mod go.sum ./
COPY cmd ./cmd
COPY internal ./internal

# Go fetches only the production dependency graph, excluding development tools.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,id=hypebot-go,target=/root/.cache/go-build,sharing=locked \
    GOCACHE=/root/.cache/go-build/$(apk list --installed musl-dev gcc | sha256sum | cut -c1-16) \
    go build -mod=readonly -trimpath -ldflags="-s -w" ./cmd/hypebot/

FROM build-deps AS tools

RUN apk add --no-cache make nasm perl pkgconf linux-headers openssl-dev opus-dev zlib-dev
# Signed by the FFmpeg release key (FCF986EA15E6E293A5644F10B4322F04D67658D8).
ADD --checksum=sha256:4ac09a40b68b0d5328c195b264ed92021d821bfc26dfba80c3be25c47aec2e3a \
    https://ffmpeg.org/releases/ffmpeg-8.0.4.tar.xz /ffmpeg.tar.xz
ADD --checksum=sha256:b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a \
    https://bellard.org/quickjs/quickjs-2026-06-04.tar.xz /quickjs.tar.xz
COPY docker/hypebot/build-tools.sh /
# Keep the finished build beside the Go cache, which CI carries between runs.
RUN --mount=type=cache,id=hypebot-go,target=/cache,sharing=locked \
    key=$({ cat /build-tools.sh; sha256sum /ffmpeg.tar.xz /quickjs.tar.xz; apk list --installed | sort; } | sha256sum | cut -c1-16); \
    built=/cache/tools-$key.tar; \
    if [ ! -e "$built" ]; then \
        /build-tools.sh /ffmpeg.tar.xz /quickjs.tar.xz /out && tar -cf "$built.tmp" -C /out . && mv "$built.tmp" "$built"; \
    fi && mkdir /tools && tar -xf "$built" -C /tools

FROM alpine:3.23 AS runtime-deps

COPY docker/hypebot/slim-python.sh /tmp/
RUN apk add --no-cache opus python3 && /tmp/slim-python.sh && rm /tmp/slim-python.sh
# QuickJS solves YouTube's JavaScript challenges; Deno alone is 93 MB.
RUN echo '--js-runtimes quickjs' > /etc/yt-dlp.conf
COPY --from=tools /tools/ /

FROM runtime-deps

ARG POToken
ARG PROXY_URL
ENV PATH="${PATH}:/app/"
ENV POToken=$POToken
ENV PROXY_URL=$PROXY_URL

COPY --from=builder /app/hypebot /app/hypebot
ADD --chmod=0755 --checksum=sha256:64dc23fcd1838b1c085d20b4e60c63add7d8847f93348f58f28dc91ddf9a07cf \
    https://github.com/yt-dlp/yt-dlp/releases/download/2026.12.12/yt-dlp /app/yt-dlp

RUN mkdir -p /app/songs/

WORKDIR /app

CMD ["sh", "-c", "exec ./hypebot --t=\"$TOKEN\""]
