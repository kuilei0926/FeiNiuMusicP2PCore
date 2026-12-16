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
- Desktop targets: Windows amd64/arm64, Linux amd64/arm64/arm, and macOS amd64/arm64.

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

Local Android builds default to arm64 only. Release CI builds one compact AAR for each Android ABI instead of placing all runtimes in one APK. To build another ABI locally:

~~~powershell
# 32-bit ARM devices (armeabi-v7a)
go run ./tools/build -target android -android-abis arm -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
# x86_64 emulator
go run ./tools/build -target android -android-abis amd64 -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
# universal development APK with all supported Android ABIs
go run ./tools/build -target android -android-abis arm,arm64,amd64 -sdk C:\Android\Sdk -ndk C:\Android\Sdk\ndk\<version> -app C:\path\to\FeiNiuMusic
~~~

The app defaults to `arm64-v8a`, which covers modern Android phones. For a 32-bit ARM phone set `p2pAndroidAbis=armeabi-v7a` in `android/gradle.properties`; for an x86_64 emulator set `p2pAndroidAbis=x86_64`. The normal app build automatically downloads the matching AAR from the latest release. A multi-value universal ABI list skips automatic download and requires manually exporting a universal AAR containing all listed ABIs. `flutter build apk --split-per-abi` remains supported; its arm64 split has P2P, while the optional architectures use the per-ABI app build above to get their matching compact core.

FeiNiuMusic consumes these outputs:

- Android: native/p2p/android/fnp2p.aar
- Windows: native/p2p/bin/windows_<arch>/fn-p2p.exe
- Linux: native/p2p/bin/linux_<arch>/fn-p2p
- macOS: native/p2p/bin/darwin_<arch>/fn-p2p
- iOS: native/p2p/apple/Fnp2p.xcframework

Build each target here when the shared Go source changes, then export the corresponding artifact to the app. iOS compilation cannot run on Windows and needs a macOS build host.

## Version and release rules

- Stable releases use semantic version tags: vMAJOR.MINOR.PATCH (for example, v1.2.3). Create and push the tag to publish a stable GitHub Release.
- Every push to main publishes a development prerelease named v0.1.0-dev.<run number>; pull requests run verification/build jobs but do not publish releases.
- Manual workflow runs may provide an explicit semantic version. A version containing a hyphen is published as a prerelease.
- All platforms are built in the same workflow and attached to the same release. iOS is no longer a separate follow-up release operation.
- Release asset names are flat and architecture-explicit. Android AARs: fnp2p-android-arm64-v8a.aar, fnp2p-android-armeabi-v7a.aar, fnp2p-android-x86_64.aar; iOS: fnp2p-ios.xcframework.zip; desktop helpers: fnp2p-{windows,linux,darwin}-{amd64,arm64,arm} (Windows uses .exe; only Linux publishes 32-bit ARM).
- Each release also contains platform manifests, SHA256SUMS, and one complete archive named FeiNiuMusicP2PCore-<version>-all.zip. The archive contains all individual artifacts and manifests in a flat layout. Individual assets remain separately downloadable from the Release page.
- Manifests record the release version, source commit, Go version, source hash, and artifact file hashes.

Create a stable release:

~~~sh
git tag v1.2.3
git push origin v1.2.3
~~~

The app's tool/fetch_p2p_core.dart can continue to query /releases/latest, verify SHA-256 against SHA256SUMS, and install only the artifact needed by the current platform and ABI. Development prereleases are not marked as the latest stable release.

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
