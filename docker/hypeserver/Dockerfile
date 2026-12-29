# syntax=docker/dockerfile:1

FROM golang:1.27-alpine3.23 AS build-deps

RUN apk add --no-cache gcc musl-dev

FROM build-deps AS builder

ENV PATH="${PATH}:/app/"

WORKDIR /app

COPY go.mod go.sum ./
COPY cmd ./cmd
COPY internal ./internal

# Let parallel image builds reuse compilation of shared CGO dependencies.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,id=hypebot-go,target=/root/.cache/go-build,sharing=locked \
    GOCACHE=/root/.cache/go-build/$(apk list --installed musl-dev gcc | sha256sum | cut -c1-16) \
    go build -mod=readonly -trimpath -ldflags="-s -w" ./cmd/hypeserver/

FROM alpine:3.23

ENV PATH="${PATH}:/app/"

COPY --from=builder /app/hypeserver /app/hypeserver

WORKDIR /app

CMD ["./hypeserver"]
