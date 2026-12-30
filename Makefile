discmds ?= ""

all: \
	build-bot build-server

build-bot:
	go build ./cmd/hypebot

run-bot: build-bot
	./hypebot --t=$(TOKEN) --bid=$(BOT_ID) --g=$(GUILD_ID) --discmds=$(discmds)

build-server:
	go build ./cmd/hypeserver

run-server: build-server
	./hypeserver

.PHONY: test test-go test-images test-hypebot-image test-hypeserver-image
# Extra buildx flags, e.g. BUILDX_FLAGS=--platform=linux/amd64.
BUILDX_FLAGS ?=

test: test-go test-images

test-go:
	@command -v ffmpeg >/dev/null || { echo "ffmpeg is required for the Go tests" >&2; exit 1; }
	go test -mod=readonly ./... -count=1 -timeout=20s

test-images: test-hypebot-image test-hypeserver-image

# The tag is a hash of the build files, so any change to them is a new image.
TOOLS_IMAGE = ghcr.io/sonastea/hypebot-tools
TOOLS_TAG = $(shell cat docker/tools/Dockerfile docker/tools/build-tools.sh | sha256sum | cut -c1-12)

.PHONY: tools tools-publish
# Build the FFmpeg and QuickJS image locally, e.g. to try a change to it.
tools:
	docker buildx build $(BUILDX_FLAGS) --load --pull -t $(TOOLS_IMAGE):$(TOOLS_TAG) -t $(TOOLS_IMAGE):latest docker/tools

# Compiling takes minutes, so build only a tag that isn't published yet.
tools-publish:
	@if docker buildx imagetools inspect $(TOOLS_IMAGE):$(TOOLS_TAG) >/dev/null 2>&1; then \
		echo "$(TOOLS_IMAGE):$(TOOLS_TAG) is already published"; \
	else \
		$(MAKE) tools BUILDX_FLAGS=--platform=linux/amd64 && \
		docker push $(TOOLS_IMAGE):$(TOOLS_TAG) && docker push $(TOOLS_IMAGE):latest; \
	fi

# Pull current base images and refresh apk layers even on a warm builder.
test-hypebot-image:
	docker buildx build $(BUILDX_FLAGS) --load --pull --no-cache-filter build-deps,runtime-deps --build-arg TOOLS_TAG=$(TOOLS_TAG) -f docker/hypebot/Dockerfile -t hypebot:ci-test .
	docker run --rm --network none --entrypoint /bin/sh hypebot:ci-test -ec '\
		ldd ./hypebot; \
		ffmpeg -v error -f lavfi -i sine=duration=0.1 -af loudnorm -c:a libopus -f opus - > /dev/null; \
		ffprobe -version > /dev/null; ffmpeg -v error -protocols | grep -qw https; \
		test "$$(qjs -e "print(6*7)")" = 42; \
		yt-dlp -v 2>&1 | grep -E "yt-dlp version|exe versions|JS runtimes: quickjs"; \
		yt-dlp -v 2>&1 | grep -q "JS runtimes: quickjs"'

test-hypeserver-image:
	docker buildx build $(BUILDX_FLAGS) --load --pull --no-cache-filter build-deps -f docker/hypeserver/Dockerfile -t hypeserver:ci-test .
	docker run --rm --network none --entrypoint /bin/sh hypeserver:ci-test -ec 'ldd ./hypeserver'

clean:
	rm -f hypeserver hypebot

.PHONY: tidy
tidy:
	gofumpt -l -d .
	go mod tidy -v
