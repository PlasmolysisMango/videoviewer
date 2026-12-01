# Third-party notices

This project ships two optional, standalone command-line helpers used by the
subtitle auto-calibration feature. They are **not linked** into the Go server
or the Flutter app; they are executed as separate processes.

## alass

- Version: 2.0.0 (pinned in `tools/native/build_android.sh` and
  `tools/native/build_windows.ps1`)
- License: GNU General Public License v3.0
- Full text: `third_party/notices/ALASS-GPL-3.0.txt`
- Source: https://github.com/kaegi/alass
- Corresponding source for the distributed binary is available from the same
  upstream release tag. If you redistribute this application, keep alass as a
  separate executable and provide the GPL text and source offer alongside it.
- Build notes: cross-compiled with Rust for `aarch64-linux-android` (Android)
  or fetched from the official release (Windows).
- Integrity: the Windows zip comes from the pinned tag `v2.0.0` and is checked
  against SHA256
  `e81a72f97f592910e909a2352d6b8c0de0801c51ac1383bad4ebf3f2ecdd2fd8`
  (`alass-windows64.zip`); override with `ALASS_SHA256` in CI if the upstream
  asset is ever re-published. The bundled `alass-cli.exe` links only system
  DLLs, so the standalone FFmpeg build below is used for decoding.

## FFmpeg / ffprobe

- Version: FFmpeg 7.1.1 on Android (built by `tools/native/build_android.sh`);
  FFmpeg 8.1 LGPL build from BtbN/FFmpeg-Builds on Windows
  (`tools/native/build_windows.ps1`)
- License: GNU Lesser General Public License v2.1 or later (`--disable-gpl`,
  `--disable-nonfree`; no GPL or non-free components are enabled)
- Full text: `third_party/notices/FFMPEG-LGPL-2.1.txt`
- Source: https://ffmpeg.org/download.html
- Integrity: the Windows archive is pinned to SHA256
  `a38f0e8a61686838186ac51e7b81afe3e23a5950b5e9346b38114689da8e02bc`
  (`https://github.com/BtbN/FFmpeg-Builds` autobuild). The Android source
  tarball is pinned in `build_android.sh` to
  `733984395e0dbbe5c046abda2dc49a5544e7e0e1e2366bba849222ae9e3a03b1`
  (`https://ffmpeg.org/releases/ffmpeg-7.1.1.tar.xz`) and can be overridden
  with `FFMPEG_SHA256`.
- The Android build uses a minimal configure (HTTP/HLS demuxing, common audio
  decoders, FLAC encoding, WAV/PCM) so that only the subtitle pipeline needs it.
  See `tools/native/build_android.sh` for the exact `./configure` arguments.
- FFmpeg and ffprobe are invoked by alass through `ALASS_FFMPEG_PATH` and
  `ALASS_FFPROBE_PATH`; no FFmpeg code is linked into `javdbserver`.

## Distribution layout

- Windows: `javdbserver.exe`, `alass.exe`, `ffmpeg.exe`, `ffprobe.exe` and this
  directory are placed side by side in the release folder.
- Android: the three helpers are packaged as `jniLibs/arm64-v8a/libalass.so`,
  `libffmpeg.so`, `libffprobe.so` so Android extracts them into
  `nativeLibraryDir`, where the embedded Go server executes them.