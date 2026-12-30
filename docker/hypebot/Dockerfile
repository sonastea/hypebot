# syntax=docker/dockerfile:1

# The Makefile and CI pass the tag that matches docker/tools.
ARG TOOLS_TAG=latest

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

# FFmpeg and QuickJS, compiled by docker/tools.
FROM ghcr.io/sonastea/hypebot-tools:$TOOLS_TAG AS tools

FROM alpine:3.23 AS runtime-deps

COPY docker/hypebot/slim-python.sh /tmp/
RUN apk add --no-cache opus python3 && /tmp/slim-python.sh && rm /tmp/slim-python.sh
# QuickJS solves YouTube's JavaScript challenges; Deno alone is 93 MB.
RUN echo '--js-runtimes quickjs' > /etc/yt-dlp.conf
COPY --from=tools /tools /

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
