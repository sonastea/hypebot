# syntax=docker/dockerfile:1
# BuildKit's ordinary layer exports omit RUN cache mounts. Transfer only
# Go's content-addressed compiler entries between ephemeral amd64 runners.
FROM alpine:3.23 AS restore
ARG CACHE_RUN
RUN --mount=type=bind,source=go.tar,target=/go.tar \
    --mount=type=cache,id=hypebot-go,target=/cache,sharing=locked \
    test -n "$CACHE_RUN" && tar -xf /go.tar -C /cache

FROM alpine:3.23 AS archive
ARG CACHE_RUN
RUN --mount=type=cache,id=hypebot-go,target=/cache,sharing=locked \
    test -n "$CACHE_RUN" && tar -cf /go.tar -C /cache .

FROM scratch AS save
COPY --from=archive /go.tar /
