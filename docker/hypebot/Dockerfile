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

FROM alpine:3.23 AS runtime-deps

RUN apk add --no-cache ffmpeg python3 deno

FROM runtime-deps

ARG POToken
ARG PROXY_URL
ENV PATH="${PATH}:/app/"
ENV POToken=$POToken
ENV PROXY_URL=$PROXY_URL

COPY --from=builder /app/hypebot /app/hypebot
ADD --chmod=0755 https://github.com/yt-dlp/yt-dlp/releases/download/2026.07.04/yt-dlp /app/yt-dlp

RUN mkdir -p /app/songs/

WORKDIR /app

CMD ["sh", "-c", "exec ./hypebot --t=\"$TOKEN\""]
