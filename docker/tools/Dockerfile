# syntax=docker/dockerfile:1
# FFmpeg and QuickJS for the HypeBot image, published as hypebot-tools so that
# ordinary builds don't compile them. CI publishes a new image after any change
# in this directory.

# The binaries link to Alpine's libraries, so use the HypeBot image's release.
FROM alpine:3.23 AS build

RUN apk add --no-cache gcc musl-dev make nasm perl pkgconf linux-headers openssl-dev opus-dev zlib-dev
# Signed by the FFmpeg release key (FCF986EA15E6E293A5644F10B4322F04D67658D8).
ADD --checksum=sha256:4ac09a40b68b0d5328c195b264ed92021d821bfc26dfba80c3be25c47aec2e3a \
    https://ffmpeg.org/releases/ffmpeg-8.0.4.tar.xz /src/ffmpeg.tar.xz
ADD --checksum=sha256:b376e839b322978313d929fd20663b11ba58b75df5a46c126dd19ea2fa70ad2a \
    https://bellard.org/quickjs/quickjs-2026-06-04.tar.xz /src/quickjs.tar.xz
COPY Dockerfile build-tools.sh /src/
RUN /src/build-tools.sh /src/ffmpeg.tar.xz /src/quickjs.tar.xz /tools

FROM scratch
LABEL org.opencontainers.image.source=https://github.com/sonastea/hypebot \
      org.opencontainers.image.description="FFmpeg and QuickJS binaries for HypeBot" \
      org.opencontainers.image.licenses="LGPL-3.0-or-later AND MIT"
COPY --from=build /tools /tools
# FFmpeg's license requires offering the exact source with the binaries.
COPY --from=build /src /src
