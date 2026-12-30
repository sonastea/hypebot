#!/bin/sh
# Build the small native tools that yt-dlp and HypeBot run.
# Usage: build-tools.sh FFMPEG_TARBALL QUICKJS_TARBALL DESTDIR
set -eu
src=$(mktemp -d)
mkdir "$src/ffmpeg" "$src/quickjs"
tar -xf "$1" -C "$src/ffmpeg" --strip-components=1
tar -xf "$2" -C "$src/quickjs" --strip-components=1

# Upstream's -O2 solves YouTube challenges about 40% faster than Alpine's
# size-optimised package.
cd "$src/quickjs"
make -j"$(nproc)" qjs
install -D -s -m 0755 qjs "$3/usr/bin/qjs"

# FFmpeg with only what is used: fetch audio from YouTube (WebM, MP4 or HLS
# over HTTPS), normalise it and encode Opus for Discord.
cd "$src/ffmpeg"
./configure \
	--prefix=/usr --enable-shared --disable-static \
	--disable-everything --disable-autodetect --disable-doc --disable-debug \
	--disable-ffplay --disable-swscale \
	--enable-version3 --enable-openssl --enable-zlib --enable-libopus \
	--enable-protocol=file,pipe,data,crypto,tcp,udp,tls,http,https,httpproxy \
	--enable-indev=lavfi \
	--enable-demuxer=matroska,mov,ogg,hls,mpegts,aac,mp3,flac,wav \
	--enable-muxer=ogg,opus,webm,webm_dash_manifest,matroska,mp4,mov,ipod,mpegts,adts,wav,null \
	--enable-decoder=opus,libopus,vorbis,aac,aac_latm,mp3,mp3float,flac,ac3,eac3,pcm_s16le,pcm_f32le,h264 \
	--enable-encoder=libopus,pcm_s16le \
	--enable-parser=opus,vorbis,aac,aac_latm,mpegaudio,flac,ac3,h264,hevc,vp9,av1 \
	--enable-bsf=aac_adtstoasc,setts,extract_extradata,h264_mp4toannexb,vp9_superframe \
	--enable-filter=loudnorm,aresample,aformat,anull,atrim,asetpts,volume,sine
make -j"$(nproc)"
make install DESTDIR="$3"
rm -rf "$3/usr/include" "$3/usr/share" "$3/usr/lib/pkgconfig"

install -D -m 0644 -t "$3/usr/share/licenses/ffmpeg" LICENSE.md COPYING.LGPLv3 COPYING.GPLv3
install -D -m 0644 -t "$3/usr/share/licenses/quickjs" "$src/quickjs/LICENSE"
rm -rf "$src"
