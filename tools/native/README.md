# Native subtitle-alignment helpers

Subtitle auto-calibration runs `alass` against an audio track extracted by
`ffmpeg`. Both are separate executables provided by this directory; no FFmpeg
or alass code is linked into `javdbserver`.

| Tool | Version | License |
|---|---|---|
| alass | 2.0.0 | GPL-3.0 |
| ffmpeg / ffprobe (Android) | 7.1.1, minimal configure | LGPL-2.1+, no GPL/non-free |
| ffmpeg / ffprobe (Windows) | 8.1 LGPL build (BtbN) | LGPL-2.1+, no GPL/non-free |

License texts and source offers live in [`third_party/notices`](../../third_party/notices/NOTICE.md).

## Android (arm64-v8a)

```sh
export ANDROID_NDK_ROOT=/path/to/android-ndk-r27
cargo install cargo-ndk
tools/native/build_android.sh
```

The script builds FFmpeg with a minimal, audio-only configure (HLS/HTTP input,
AAC/MP3/AC3/EAC3/Opus/Vorbis/FLAC/PCM decode, FLAC encode, `pcm_s16le` muxer
for alass' `-f s16le` decode, `aresample`) and cross-compiles alass with
`cargo ndk`. Upstream names the alass binary `alass-cli`; the script renames it
to `libalass.so` (and to `alass.exe` on Windows). Output defaults to
`flutter_app/android/app/src/main/jniLibs/arm64-v8a/`:

```text
libalass.so
libffmpeg.so
libffprobe.so
```

They must start with `lib` and end with `.so` so the Android installer extracts
them into `applicationInfo.nativeLibraryDir`, the directory from which the
embedded Go server may execute them. `useLegacyPackaging = true` keeps them as
real files instead of mapping them from the APK.

The Go engine discovers helpers as `libalass.so` / `libffmpeg.so` /
`libffprobe.so` on Android and exports `ALASS_FFMPEG_PATH` /
`ALASS_FFPROBE_PATH` to alass.

Useful overrides: `FFMPEG_VERSION`, `FFMPEG_SHA256`, `ALASS_VERSION`,
`ANDROID_API`, `WORK_DIR`, and `-o OUTPUT_DIR`.

Only arm64-v8a bundles the helpers today. The APK and the embedded Go server
also ship `armeabi-v7a` so older 32-bit devices can install and play; there the
sync UI reports the tools as unavailable.

### Verification

```sh
$ANDROID_NDK_ROOT/toolchains/llvm/prebuilt/linux-x86_64/bin/llvm-readelf -d \
  flutter_app/android/app/src/main/jniLibs/arm64-v8a/libalass.so
```

`NEEDED` should only list platform libraries (`libc`, `libdl`, `libm`,
`liblog`). Bundle any other dependency `.so` in the same `jniLibs` directory.

On a device, the Go server executes the helpers directly. Gate checks:

```sh
adb shell run-as com.example.videoviewer \
  /data/app/.../lib/arm64/libalass.so --version
```

(or use the server logs; `ProbeTools` reports versions in
`GET /api/subtitles/sync/config`).

The relay path is covered by `go test ./pkg/goserver -run
TestRelayFeedsFFmpegHLS -v`: it serves an HLS fixture from a fake
`cdn.97bf1.com`, runs the real relay mux, and extracts audio with the
discovered ffmpeg (both extensionless and `.ts` segment names).

End-to-end gate (Phase 0):

- Android: with the APK installed, submit one sync while a 10-second HLS
  stream is relayed by the app; the server log must contain a
  `shifted block of N subtitles ... by ...` line from `libalass.so`.
- Windows: put `alass.exe`, `ffmpeg.exe` and `ffprobe.exe` beside
  `javdbserver.exe`, start the server, and confirm
  `GET /api/subtitles/sync/config` reports all three tools ready. Then run the
  real-tool e2e test against the 150-second sample (+7.3 s shifted and
  1.0427x stretched subtitles):
  `SUBSYNC_E2E_DIR=<samples> go test ./pkg/subsync -run EndToEndRealTools -v`
  (the directory must hold `sample150.wav`, `trusted150.srt`, `shift150.srt`
  and `rate150.srt`; tools are found via `ALASS_BIN`/`FFMPEG_BIN`/`FFPROBE_BIN`
  or `PATH`).

## Windows

```powershell
pwsh tools/native/build_windows.ps1
```

Downloads the official alass 2.0.0 Windows release and the FFmpeg 8.1 LGPL
build, then writes `alass.exe`, `ffmpeg.exe`, `ffprobe.exe`, `notices/` and
`NATIVE-TOOLS.txt` to `build/native/windows/`. Copy that directory's contents
next to `javdbserver.exe`; the server also accepts `-alass`, `-ffmpeg`,
`-ffprobe`, `-tools-dir`, `ALASS_BIN`, `FFMPEG_BIN`, `FFPROBE_BIN`, and falls
back to `PATH`.

Both scripts pin the upstream archives by SHA256 by default (alass
`alass-windows64.zip`, BtbN FFmpeg LGPL zip, ffmpeg.org 7.1.1 tarball). Override
with `ALASS_SHA256` / `FFMPEG_SHA256` (or the matching parameters) only when
intentionally changing the pinned artifact.

## Runtime notes

- FFmpeg reads media only from the local relay (`http://127.0.0.1:<port>/api/hls/...`),
  never from a client-supplied URL.
- alass is limited to `-l` and an optional `-g` offset pass; frame-rate fitting
  is done by the Go side from the aligned output.
- Audio is decoded to 16 kHz mono FLAC and cached per `code|playbackSource|window`.
- Commands run with fixed argv, no shell, a minimal environment and hard
  timeouts; the process tree is killed on timeout or shutdown.