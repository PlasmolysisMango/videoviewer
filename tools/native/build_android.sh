#!/usr/bin/env bash
# Build the Android arm64 native helpers used by subtitle auto-calibration:
#   libffmpeg.so, libffprobe.so (minimal FFmpeg 7.1) and libalass.so (alass 2.0).
#
# They must be named lib*.so so the Android installer extracts them into
# nativeLibraryDir, where the embedded Go server executes them. No FFmpeg code
# is linked into the Go server; alass calls the two binaries through
# ALASS_FFMPEG_PATH / ALASS_FFPROBE_PATH.
#
# Requirements:
#   - Android NDK r26+ (ANDROID_NDK_ROOT or ANDROID_NDK_HOME)
#   - Rust (rustup) + cargo-ndk (`cargo install cargo-ndk`)
#   - curl, tar, xz
#
# Usage:
#   tools/native/build_android.sh [-o OUTPUT_DIR]
#
# Environment pins (optional; FFmpeg and alass hashes are pinned by default):
#   FFMPEG_VERSION=7.1.1
#   FFMPEG_SHA256=<sha256 of ffmpeg-7.1.1.tar.xz>
#   ALASS_VERSION=2.0.0
#   ANDROID_API=21
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT_DIR="$ROOT/flutter_app/android/app/src/main/jniLibs/arm64-v8a"
WORK_DIR="${WORK_DIR:-$ROOT/tools/native/.build-android}"
FFMPEG_VERSION="${FFMPEG_VERSION:-7.1.1}"
ALASS_VERSION="${ALASS_VERSION:-2.0.0}"
ANDROID_API="${ANDROID_API:-21}"
FFMPEG_SHA256="${FFMPEG_SHA256:-733984395e0dbbe5c046abda2dc49a5544e7e0e1e2366bba849222ae9e3a03b1}"

while [[ $# -gt 0 ]]; do
  case "$1" in
    -o|--output) OUT_DIR="$2"; shift 2 ;;
    -h|--help) sed -n '2,25p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

NDK="${ANDROID_NDK_ROOT:-${ANDROID_NDK_HOME:-}}"
if [[ -z "$NDK" || ! -d "$NDK" ]]; then
  for sdk in "${ANDROID_HOME:-}" "${ANDROID_SDK_ROOT:-}"; do
    [[ -n "$sdk" && -d "$sdk/ndk" ]] || continue
    NDK="$(find "$sdk/ndk" -mindepth 1 -maxdepth 1 -type d | sort -V | tail -1)"
    [[ -n "$NDK" ]] && break
  done
fi
if [[ -z "$NDK" || ! -d "$NDK" ]]; then
  echo "error: set ANDROID_NDK_ROOT to an Android NDK r26+ directory" >&2
  exit 1
fi
HOST_TAG="linux-x86_64"
TOOLCHAIN="$NDK/toolchains/llvm/prebuilt/$HOST_TAG"
CC="$TOOLCHAIN/bin/aarch64-linux-android${ANDROID_API}-clang"
CXX="$TOOLCHAIN/bin/aarch64-linux-android${ANDROID_API}-clang++"
AR="$TOOLCHAIN/bin/llvm-ar"
RANLIB="$TOOLCHAIN/bin/llvm-ranlib"
STRIP="$TOOLCHAIN/bin/llvm-strip"
for tool in "$CC" "$CXX" "$AR" "$RANLIB" "$STRIP"; do
  [[ -x "$tool" ]] || { echo "error: missing NDK tool $tool" >&2; exit 1; }
done

if ! command -v cargo-ndk >/dev/null 2>&1; then
  echo "error: cargo-ndk is required: cargo install cargo-ndk" >&2
  exit 1
fi

mkdir -p "$WORK_DIR/src" "$OUT_DIR"
# Build steps pushd into source trees; relative -o/WORK_DIR paths would then
# resolve against the wrong directory (the CI passes a relative -o).
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
WORK_DIR="$(cd "$WORK_DIR" && pwd)"

ffmpeg_tar="$WORK_DIR/src/ffmpeg-${FFMPEG_VERSION}.tar.xz"
if [[ ! -f "$ffmpeg_tar" ]]; then
  echo "==> downloading FFmpeg ${FFMPEG_VERSION}"
  curl -fL --retry 3 -o "$ffmpeg_tar" \
    "https://ffmpeg.org/releases/ffmpeg-${FFMPEG_VERSION}.tar.xz"
fi
if [[ -n "$FFMPEG_SHA256" ]]; then
  echo "${FFMPEG_SHA256}  ${ffmpeg_tar}" | sha256sum -c -
else
  echo "warning: FFMPEG_SHA256 unset; computed $(sha256sum "$ffmpeg_tar" | cut -d' ' -f1)" >&2
fi

rm -rf "$WORK_DIR/ffmpeg"
mkdir -p "$WORK_DIR/ffmpeg"
tar -xJf "$ffmpeg_tar" -C "$WORK_DIR/ffmpeg" --strip-components=1

echo "==> configuring FFmpeg (minimal audio-only)"
pushd "$WORK_DIR/ffmpeg" >/dev/null
./configure \
  --prefix="$WORK_DIR/ffmpeg-out" \
  --target-os=android \
  --arch=aarch64 \
  --cpu=armv8-a \
  --enable-cross-compile \
  --cross-prefix="$TOOLCHAIN/bin/llvm-" \
  --cc="$CC" \
  --cxx="$CXX" \
  --ar="$AR" \
  --ranlib="$RANLIB" \
  --sysroot="$TOOLCHAIN/sysroot" \
  --enable-pic \
  --enable-static \
  --disable-shared \
  --disable-doc \
  --disable-debug \
  --disable-gpl \
  --disable-nonfree \
  --disable-symver \
  --enable-small \
  --disable-everything \
  --enable-ffmpeg \
  --enable-ffprobe \
  --enable-network \
  --enable-protocol=file,http,tcp,crypto,pipe \
  --enable-demuxer=hls,mpegts,mov,matroska,flac,mp3,aac,wav \
  --enable-muxer=flac,wav,pcm_s16le,null \
  --enable-decoder=aac,mp3,ac3,eac3,opus,vorbis,flac,pcm_s16le,pcm_s24le,pcm_s32le,pcm_f32le,pcm_u8,pcm_alaw,pcm_mulaw \
  --enable-encoder=flac,pcm_s16le \
  --enable-parser=aac,mpegaudio,opus,vorbis,flac \
  --enable-filter=aresample,anull,aformat,format \
  --enable-bsf=aac_adtstoasc,extract_extradata \
  --extra-ldflags="-fPIE -pie" \
  --extra-cflags="-fPIE -O2"
make -j"$(nproc)"
make install
popd >/dev/null

cp "$WORK_DIR/ffmpeg-out/bin/ffmpeg" "$OUT_DIR/libffmpeg.so"
cp "$WORK_DIR/ffmpeg-out/bin/ffprobe" "$OUT_DIR/libffprobe.so"

echo "==> building alass ${ALASS_VERSION}"
if command -v rustup >/dev/null 2>&1; then
  rustup target add aarch64-linux-android >/dev/null
fi
alass_src="$WORK_DIR/alass"
if [[ ! -d "$alass_src/.git" ]]; then
  git clone --depth 1 --branch "v${ALASS_VERSION}" \
    https://github.com/kaegi/alass.git "$alass_src"
fi
pushd "$alass_src" >/dev/null
cargo ndk -t arm64-v8a --platform "$ANDROID_API" build --release
cp "target/aarch64-linux-android/release/alass-cli" "$OUT_DIR/libalass.so"
popd >/dev/null

echo "==> stripping and checking"
for bin in libalass.so libffmpeg.so libffprobe.so; do
  "$STRIP" --strip-unneeded "$OUT_DIR/$bin"
done
if command -v readelf >/dev/null 2>&1; then
  for bin in libalass.so libffmpeg.so libffprobe.so; do
    deps="$(readelf -d "$OUT_DIR/$bin" | awk '/NEEDED/{print $5}' | tr -d '[]')"
    echo "$bin NEEDED: ${deps:-<none>}"
    if echo "$deps" | grep -qvE '^(libc|libdl|libm|liblog|libz|libc\+\+_shared)\.so$'; then
      echo "warning: $bin has unexpected shared dependencies; bundle them in jniLibs" >&2
    fi
  done
fi

echo "==> done: $OUT_DIR"
ls -lh "$OUT_DIR"