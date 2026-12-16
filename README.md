# FeiNiuMusicP2PCore

This repository contains the shared Go implementation of FeiNiuMusic's FN direct P2P transport. It does not link or call the official FNOS shared library. Android and iOS use gomobile bindings. Windows, Linux, and macOS use a small JSON line helper process. The Flutter app contains platform bridges and compiled artifacts; the Go implementation stays here.

## Source layout

- tunnel.go, main.go, hole.go, control.go, stun.go, and wire.go implement the shared protocol and loopback HTTP proxy.
- mobile/ exposes the Start, Status, and Stop API to gomobile.
- cmd/helper/ exposes the same API to desktop through JSON line commands.
- tools/build/ compiles the target artifact and can copy it into a FeiNiuMusic checkout.
- dist/ stores local build outputs and is ignored by Git.

## Requirements

- Go 1.27.1, as used by this checkout.
- Android builds need the Android SDK and NDK. The build tool installs its pinned gomobile and gobind tools in .tools/bin when missing.
- iOS builds need macOS and Xcode command line tools.
- Desktop targets: Windows, Linux, and macOS, on amd64 or arm64.

## Build artifacts

Run from this directory. Set -app to the FeiNiuMusic repository root to export the artifact into its native/p2p directory. Every build writes a source and artifact SHA-256 manifest under dist/manifests.

~~~powershell
go test ./...
go run ./tools/build -target android -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
go run ./tools/build -target desktop -os windows -arch amd64 -app C:\path\to\FeiNiuMusic
go run ./tools/build -target desktop -os linux -arch amd64 -app C:\path\to\FeiNiuMusic
go run ./tools/build -target desktop -os darwin -arch arm64 -app C:\path\to\FeiNiuMusic
go run ./tools/build -target desktop -os darwin -arch amd64 -app C:\path\to\FeiNiuMusic
~~~

Build the iOS XCFramework on macOS:

~~~sh
go run ./tools/build -target ios -app /path/to/FeiNiuMusic
~~~

Android defaults to arm64 only. This is the compact build used by the app and avoids placing three Go runtimes in one APK. To support another Android architecture, opt into it explicitly and provide the same ABI list to the app build:

~~~powershell
# 32-bit ARM devices (armeabi-v7a)
go run ./tools/build -target android -android-abis arm -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
# x86_64 emulator
go run ./tools/build -target android -android-abis amd64 -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
# universal development APK with all supported Android ABIs
go run ./tools/build -target android -android-abis arm,arm64,amd64 -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
~~~

The app defaults to `arm64-v8a`. For an optional unsplit ABI build set `p2pAndroidAbis=armeabi-v7a` or `p2pAndroidAbis=arm64-v8a,x86_64` in `android/gradle.properties` after exporting an AAR that contains those libraries. A universal AAR is larger because it contains one Go runtime per ABI. `flutter build apk --split-per-abi` remains supported: its APK for each ABI contains only that ABI's libraries, and P2P is available only in splits whose ABI is present in the exported AAR.

FeiNiuMusic consumes these outputs:

- Android: native/p2p/android/fnp2p.aar
- Windows: native/p2p/bin/windows_<arch>/fn-p2p.exe
- Linux: native/p2p/bin/linux_<arch>/fn-p2p
- macOS: native/p2p/bin/darwin_<arch>/fn-p2p
- iOS: native/p2p/apple/Fnp2p.xcframework

Build each target here when the shared Go source changes, then export the corresponding artifact to the app. iOS compilation cannot run on Windows and needs a macOS build host.

## Artifact distribution

The app repository ignores every compiled P2P artifact. The files installed by `-app` are local build inputs for the current checkout, not files to commit. Keep the app's Git history free of AARs, executables, and XCFrameworks.

Every push to `main` runs `.github/workflows/release.yml`. GitHub Actions builds Android, iOS, and all six desktop helpers, adds the SHA-256 manifests, and publishes every file to one Release page. The same page also has `FeiNiuMusicP2PCore-<version>-all.zip`, containing the complete artifact set and `SHA256SUMS`, for one-step developer downloads.

Release assets use flat, predictable names: `fnp2p-android-arm64-v8a.aar`, `fnp2p-ios.xcframework.zip`, and `fnp2p-{windows,linux,darwin}-{amd64,arm64}` with an `.exe` suffix on Windows. The app's `tool/fetch_p2p_core.dart` queries `/releases/latest`, verifies SHA-256 against the release checksums, and installs only the artifact needed by the current platform. Local copies are cached and ignored by Git. Android, Windows, Linux, macOS, and iOS build hooks invoke this fetch automatically.

The app therefore consumes the latest successful core release without storing binaries in Git. Each shipped app bundle contains only the helper or framework for its own platform. Updates to the Go core stay independent from updates to the Flutter app.

## Bounded connection behavior

- One initial P2P connection attempt is limited to 15 seconds.
- After a peer has connected, the tunnel makes at most five automatic reconnect attempts. The delay grows from one second to at most 15 seconds.
- At the limit, status changes to failed, the final error stays in diagnostics, and the session closes. The app's manual P2P probe starts a new tunnel.
- The app also pauses automatic failed tunnel starts after three failures per FNID. A manual P2P probe resets that counter.

## Verification

~~~sh
go test ./...
~~~

An owner may opt into a live device test by setting FN_P2P_TEST_FNID and running go test -run TestLiveTunnel -v. It sends requests through the device's local proxy and checks HTTP byte ranges. Keep device identifiers and private diagnostics out of committed files.
