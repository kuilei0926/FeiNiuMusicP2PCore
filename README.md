# FeiNiuMusicP2PCore

FeiNiuMusic 使用的跨平台 P2P 直连核心。项目使用 Go 实现 FNOS 设备间的网络探测、NAT 穿透、QUIC 数据通道和本地 HTTP 隧道，为 FeiNiuMusic 提供统一的远程访问入口。

本仓库只负责 P2P 核心及其跨平台构建，不是独立播放器，也不包含音乐索引、账号系统或 NAS 管理界面。

## 功能与工作流程

当客户端与 FNOS 设备不在同一局域网时，核心尝试建立 UDP P2P 连接，并在客户端本机启动一个仅监听回环地址的 HTTP 代理。应用访问该代理即可通过 QUIC 隧道请求远端 FNOS HTTP 服务，无需自行实现 P2P 协议。

连接流程：

1. 应用向核心传入 FNOS 设备 FNID。
2. 核心请求连接协调服务，获取本次连接所需的信息。
3. 通过 STUN 探测公网 UDP 映射，并收集网络候选地址。
4. 双方交换候选地址并执行 UDP 打洞。
5. 打洞成功后建立 QUIC 连接，并验证远端 HTTP 服务。
6. 本地 HTTP 代理通过 QUIC Stream 转发应用请求。
7. 连接中断后自动重连；达到重试上限后报告失败。

在 Android 普通应用进程中，系统可能禁止通过 netlink 枚举本机网卡。核心会自动改用 UDP 默认路由探测内核选出的本地 IPv4 源地址，并将其作为辅助候选参与打洞。这个过程不发送额外探测包，也不需要设备 root 权限；因此手机与 NAS 位于同一局域网或共享公网出口时，仍能建立直接连接。

```text
FeiNiuMusic
    |
    | HTTP
    v
127.0.0.1:<本地端口>
    |
    | QUIC Stream
    v
UDP P2P 直连
    |
    v
FNOS HTTP 服务（127.0.0.1:9018）
```

本地代理优先监听 `127.0.0.1:5666`。端口被占用时会改用系统分配的临时端口，应用必须使用核心返回的实际 URL，不能固定写死端口。代理只绑定回环地址，不应改为监听公网或局域网网卡。

用于 STUN 探测和 UDP 打洞的 socket 优先绑定 UDP `5666`，该端口被占用时自动回退到系统分配的临时端口，并在本次会话中复用。它与本地 HTTP 代理的 TCP `5666` 使用不同传输层协议，可以同时监听；应用仍应读取核心返回的实际本地代理 URL，不要假定代理端口始终为 `5666`。

## 支持平台与构建产物

| 平台 | 架构 | Release 产物 |
| --- | --- | --- |
| Android | arm64-v8a | `fnp2p-android-arm64-v8a.aar` |
| Android | armeabi-v7a | `fnp2p-android-armeabi-v7a.aar` |
| Android | x86_64 | `fnp2p-android-x86_64.aar` |
| Android | arm64-v8a、armeabi-v7a、x86_64 | `fnp2p-android-universal.aar`（单份 Java API + 三种 ABI 原生库） |
| iOS | iOS 设备与模拟器 | `fnp2p-ios.xcframework.zip` |
| Windows | amd64、arm64 | `fnp2p-windows-amd64.exe`、`fnp2p-windows-arm64.exe` |
| Linux | amd64、arm64、arm | `fnp2p-linux-amd64`、`fnp2p-linux-arm64`、`fnp2p-linux-arm` |
| macOS | amd64、arm64 | `fnp2p-darwin-amd64`、`fnp2p-darwin-arm64` |

Android 使用 gomobile 生成 AAR，绑定 API 级别为 27；除独立 ABI AAR 外，还提供包含三种 ABI 原生库的通用 AAR，供需要一次性集成全部 ABI 的应用使用。iOS XCFramework 同时包含设备和模拟器切片，最低构建目标为 iOS 15.0。

## 在 FeiNiuMusic 中集成

普通应用开发者通常不需要手动编译本仓库。可以从本仓库 GitHub Releases 下载对应平台的构建产物；FeiNiuMusic 已提供脚本自动下载、校验并缓存所需文件。

### 集成目录

FeiNiuMusic 使用 `native/p2p/` 平铺目录。平台和架构通过文件名区分，不使用旧版的 `android/`、`apple/` 或 `bin/<平台>/` 子目录。

| 平台 | FeiNiuMusic 中的文件位置 |
| --- | --- |
| Android arm64-v8a | `native/p2p/fnp2p-android-arm64-v8a.aar` |
| Android armeabi-v7a | `native/p2p/fnp2p-android-armeabi-v7a.aar` |
| Android x86_64 | `native/p2p/fnp2p-android-x86_64.aar` |
| iOS | `native/p2p/Fnp2p.xcframework/` |
| Windows amd64 | `native/p2p/fnp2p-windows-amd64.exe` |
| Windows arm64 | `native/p2p/fnp2p-windows-arm64.exe` |
| Linux amd64 | `native/p2p/fnp2p-linux-amd64` |
| Linux arm64 | `native/p2p/fnp2p-linux-arm64` |
| macOS amd64 | `native/p2p/fnp2p-darwin-amd64` |
| macOS arm64 | `native/p2p/fnp2p-darwin-arm64` |

当前 FeiNiuMusic 自动获取脚本支持 Windows、Linux、macOS 的 amd64/arm64，以及 Android 三种 ABI 和 iOS。核心 Release 另外提供 Linux arm 产物，但该架构尚不在应用自动获取脚本的支持范围内。

### 自动获取

在 FeiNiuMusic 项目根目录运行：

```bash
# Android：默认 arm64-v8a
dart run tool/fetch_p2p_core.dart --target android --arch arm64

# Android：32 位 ARM
dart run tool/fetch_p2p_core.dart --target android --arch arm

# Android：x86_64
dart run tool/fetch_p2p_core.dart --target android --arch amd64

# Windows / Linux / macOS：按目标架构获取
dart run tool/fetch_p2p_core.dart --target windows --arch amd64
dart run tool/fetch_p2p_core.dart --target linux --arch arm64
dart run tool/fetch_p2p_core.dart --target macos --arch arm64

# iOS
dart run tool/fetch_p2p_core.dart --target ios
```

脚本会从 GitHub Releases 获取最新正式版，按平台和架构选择对应文件，并使用 Release 中的 `SHA256SUMS` 校验下载内容。已存在且校验一致的文件会复用，不会重复下载；GitHub 暂时不可用时，如果本地已有构建产物，则回退使用现有文件。下载缓存和状态记录位于 `native/p2p/.cache/`，该目录及下载的二进制文件不应提交到 Git。

脚本通过 GitHub 的 latest release 接口获取版本，因此默认跟随最新正式版，不会自动切换到 Pre-release 测试版。需要验证测试版时，应从 Releases 页面手动下载对应附件并自行校验。

### Android ABI 配置

FeiNiuMusic 默认只打包 `arm64-v8a`，避免在 APK 中同时携带多套 Go 运行时。需要适配其他设备或模拟器时，可在 Gradle 项目属性中设置 `p2pAndroidAbis`，并确保对应 AAR 已经放入 `native/p2p/`：

```properties
# 32 位 ARM Android
p2pAndroidAbis=armeabi-v7a

# x86_64 Android 模拟器
p2pAndroidAbis=x86_64
```

自动获取脚本一次获取一个 ABI。若要在同一个 APK 中包含多个 ABI，需要准备包含这些 ABI 的通用 AAR，并按 FeiNiuMusic Android Gradle 配置放置为 `native/p2p/fnp2p-android-universal.aar`；仅设置多个 ABI 不会自动合并多个独立 AAR。

## 桌面辅助程序协议

Windows、Linux 和 macOS 通过 `fn-p2p` 辅助程序接入。启动时通过 `-fnid` 传入 FNID：

```bash
./fnp2p-linux-amd64 -fnid YOUR_FNID
```

Windows 示例：

```powershell
.\fnp2p-windows-amd64.exe -fnid YOUR_FNID
```

辅助程序使用标准输入/输出进行一行一个命令或 JSON 响应的通信：

- 启动成功后输出包含本地代理地址的 JSON：`{"url":"http://127.0.0.1:5666"}`。
- 启动失败时输出包含 `error` 和 `status` 的 JSON。
- 向标准输入写入 `status` 并换行，查询连接状态；输出格式为 `{"type":"status","status":{...}}`。
- 向标准输入写入 `stop` 并换行，停止隧道并退出进程。

应用应持续读取标准输出，并使用启动响应中的 `url`。不要假设端口始终为 5666。桌面应用负责管理辅助进程的生命周期，在退出或不再使用 P2P 时发送 `stop` 或结束进程。

## Android / iOS 原生接口

移动端通过 gomobile 导出的 `mobile` 包调用核心。两个平台使用相同的接口和 JSON 结构：

| 方法 | 参数 | 返回值 / 行为 |
| --- | --- | --- |
| `Start(fnID)` | FNID | 启动连接；成功返回包含 `url` 的 JSON，失败返回 `error` 和 `status` |
| `Status()` | 无 | 返回当前连接状态 JSON |
| `Stop()` | 无 | 停止连接并释放代理及连接资源 |

Go 接口定义位于 `mobile/mobile.go`。移动端应在后台线程调用可能阻塞的启动操作，并解析 JSON 后更新应用连接状态。

## 状态结构

状态 JSON 包含以下字段：

| 字段 | 含义 |
| --- | --- |
| `connected` | 当前 P2P 数据连接是否可用 |
| `stage` | 当前连接阶段 |
| `url` | 本地 HTTP 代理地址 |
| `remote` | 已连接的对端地址；未连接时可能省略 |
| `error` | 最近的错误信息；无错误时省略 |
| `events` | 诊断事件列表，最多保留最近 60 条 |

常见 `stage`：

- `stopped`：已停止。
- `connecting`：正在建立首次连接。
- `visit/info`：正在获取连接协调信息。
- `stun`：正在探测公网 UDP 映射。
- `quic`：正在建立协调 QUIC 通道。
- `login`：设备认证阶段。
- `nat_hole_resp`：等待打洞协商结果。
- `connected`：P2P 数据连接已建立。
- `reconnecting`：连接中断，正在自动重连。
- `failed`：连接失败或自动重连达到上限。

`events` 用于诊断连接过程，可能包含 STUN、打洞、QUIC、HTTP 验证和重连事件。诊断内容会过滤协议凭据和会话密钥，但仍可能包含设备或网络信息，不应未经处理公开分享。

## 连接超时与重连

- 首次连接尝试超时为 15 秒；启动接口会等待连接结果后返回。
- 首次连接成功后，如果连接中断，最多自动重连 5 次。
- 重连间隔从 1 秒开始逐步增加，最长为 15 秒。
- 达到重连上限后，状态变为 `failed`，应用可在用户重新发起连接时再次调用 `Start`。
- 调用 `Stop` 会关闭本地代理、连接和相关资源。

## 从源码构建

普通应用集成无需执行本节。只有需要修改核心协议或自行生成构建产物时，才需要从源码构建。

### 环境要求

- Go：`go.mod` 声明 Go 1.26.0；当前 GitHub Actions 使用 Go 1.27.1。
- Android：Android SDK 和 NDK。
- iOS：必须在 macOS 上安装 Xcode 和命令行工具。
- 桌面端：可使用 Go 交叉编译 Windows、Linux 和 macOS 辅助程序。

首次构建 Android / iOS 时，构建工具会在仓库的 `.tools/bin` 目录准备固定版本的 `gomobile` / `gobind`。以下命令均在本仓库根目录执行。

### 运行测试

```bash
go test ./...
```

### 构建桌面辅助程序

```bash
# Windows amd64 / arm64
go run ./tools/build -target desktop -os windows -arch amd64
go run ./tools/build -target desktop -os windows -arch arm64

# Linux amd64 / arm64 / arm
go run ./tools/build -target desktop -os linux -arch amd64
go run ./tools/build -target desktop -os linux -arch arm64
go run ./tools/build -target desktop -os linux -arch arm

# macOS Intel / Apple Silicon
go run ./tools/build -target desktop -os darwin -arch amd64
go run ./tools/build -target desktop -os darwin -arch arm64
```

默认输出到 `dist/<系统>_<架构>/`，文件名为 `fn-p2p`；Windows 文件扩展名为 `.exe`。可通过 `-out` 指定输出路径。

### 构建 Android AAR

先准备 Android SDK 和 NDK：

```bash
# 默认 arm64-v8a
go run ./tools/build -target android -sdk /path/to/Android/Sdk -ndk /path/to/Android/Sdk/ndk/<version>

# armeabi-v7a
go run ./tools/build -target android -android-abis arm -sdk /path/to/Android/Sdk -ndk /path/to/Android/Sdk/ndk/<version>

# x86_64
go run ./tools/build -target android -android-abis amd64 -sdk /path/to/Android/Sdk -ndk /path/to/Android/Sdk/ndk/<version>

# 一次构建多个 ABI
go run ./tools/build -target android -android-abis arm,arm64,amd64 -sdk /path/to/Android/Sdk -ndk /path/to/Android/Sdk/ndk/<version>
```

构建参数与 Android ABI 的对应关系：

| 构建参数 | Android ABI |
| --- | --- |
| `arm64` | `arm64-v8a` |
| `arm` | `armeabi-v7a` |
| `amd64` | `x86_64` |

默认输出到 `dist/android-<ABI组合>/fnp2p.aar`。指定多个 ABI 时，生成的 AAR 同时包含所选 ABI。

### 构建 iOS XCFramework

在 macOS 主机上执行：

```bash
go run ./tools/build -target ios
```

默认输出到 `dist/ios/Fnp2p.xcframework`。

## 获取与集成

普通应用开发者无需手动编译核心，也无需触发 GitHub Actions。直接从 [GitHub Releases](https://github.com/kuilei0926/FeiNiuMusicP2PCore/releases) 下载构建产物，或在 FeiNiuMusic 项目根目录运行自动获取脚本。

### 选择哪个版本

- **正式使用**：选择 Releases 页面标记为 **Latest** 的正式版本。
- **测试最新开发代码**：选择标记为 **Pre-release** 的测试版本。测试版用于验证，不保证稳定性。
- 普通用户不需要手动创建 Git Tag，也不需要运行本仓库的发布工作流。正式版发布由项目维护者负责。

### 自动发布流程

仓库的 GitHub Actions 工作流位于 `.github/workflows/release.yml`。它会在 Ubuntu 上运行 Go 测试并构建三个 Android AAR、七种桌面程序，同时在 macOS 上构建 iOS XCFramework，最后把所有产物、构建清单、`SHA256SUMS` 和总压缩包放到同一个版本化 Release 页面。

- **推送到 `main`**：自动构建并发布 `v0.1.0-dev.<运行编号>` 形式的预发布版本（Pre-release），用于验证最新代码；该版本不会成为自动获取脚本使用的 Latest 正式版。
- **手动运行工作流**：必须填写 `vMAJOR.MINOR.PATCH` 形式的正式版本号，例如 `v1.2.3`。工作流会拒绝覆盖已经存在的同名 Release，成功构建后将其发布为 Latest 正式版。
- **Pull Request**：运行测试及多平台构建检查，但不会创建 Release。

### 手动下载后放到哪里

下载 Release 附件后，按下表放入 FeiNiuMusic 项目的对应位置。请保持文件名一致；iOS 附件需要先解压 ZIP，得到完整的 XCFramework 目录。

| 平台 / 架构 | Release 附件 | FeiNiuMusic 项目存放路径 |
| --- | --- | --- |
| Android 全部 ABI | `fnp2p-android-universal.aar` | `native/p2p/fnp2p-android-universal.aar` |
| Android arm64-v8a | `fnp2p-android-arm64-v8a.aar` | `native/p2p/fnp2p-android-arm64-v8a.aar` |
| Android armeabi-v7a | `fnp2p-android-armeabi-v7a.aar` | `native/p2p/fnp2p-android-armeabi-v7a.aar` |
| Android x86_64 | `fnp2p-android-x86_64.aar` | `native/p2p/fnp2p-android-x86_64.aar` |
| iOS | `fnp2p-ios.xcframework.zip` | 解压到 `native/p2p/Fnp2p.xcframework/` |
| Windows amd64 | `fnp2p-windows-amd64.exe` | `native/p2p/fnp2p-windows-amd64.exe` |
| Windows arm64 | `fnp2p-windows-arm64.exe` | `native/p2p/fnp2p-windows-arm64.exe` |
| Linux amd64 | `fnp2p-linux-amd64` | `native/p2p/fnp2p-linux-amd64` |
| Linux arm64 | `fnp2p-linux-arm64` | `native/p2p/fnp2p-linux-arm64` |
| macOS amd64 | `fnp2p-darwin-amd64` | `native/p2p/fnp2p-darwin-amd64` |
| macOS arm64 | `fnp2p-darwin-arm64` | `native/p2p/fnp2p-darwin-arm64` |

以上均为相对于 FeiNiuMusic 项目根目录的路径。目录不存在时请自行创建。不要再放入旧版的 `android/`、`apple/` 或 `bin/<平台>/` 子目录。

Release 页面还会提供：

- `SHA256SUMS`：各构建产物的 SHA-256 校验值。
- 平台构建清单 JSON：记录构建版本、目标平台和文件哈希等信息。
- `FeiNiuMusicP2PCore-<版本号>-all.zip`：包含本次 Release 全部平台构建产物的总压缩包。

如需校验手动下载的文件，可在下载目录执行：

```bash
sha256sum -c SHA256SUMS
```

### 通过 FeiNiuMusic 自动获取

FeiNiuMusic 已集成自动下载脚本。在 FeiNiuMusic 项目根目录执行对应命令即可；脚本会自动选择正式版 Release 中对应平台和架构的附件，校验 SHA-256，并放到上表所列路径。

```bash
# Android：默认 arm64-v8a
dart run tool/fetch_p2p_core.dart --target android --arch arm64

# Android：armeabi-v7a
dart run tool/fetch_p2p_core.dart --target android --arch arm

# Android：x86_64
dart run tool/fetch_p2p_core.dart --target android --arch amd64

# Windows / Linux / macOS
dart run tool/fetch_p2p_core.dart --target windows --arch amd64
dart run tool/fetch_p2p_core.dart --target linux --arch arm64
dart run tool/fetch_p2p_core.dart --target macos --arch arm64

# iOS
dart run tool/fetch_p2p_core.dart --target ios
```

脚本下载的是 GitHub **Latest 正式版**，不会自动选择 Pre-release。脚本会将下载缓存和状态记录放在 `native/p2p/.cache/`；该目录不需要提交到 Git。若 GitHub 暂时不可访问，且目标文件已经存在，脚本会回退使用本地文件。

Android 默认只使用 `arm64-v8a`。如需切换 ABI，请同时确认对应 AAR 已获取并按 FeiNiuMusic Android Gradle 配置设置 `p2pAndroidAbis`。多个独立 ABI 的 AAR 不会因为设置了多个 ABI 而自动合并。

## 仓库目录

```text
.
├── cmd/helper/          # Windows / Linux / macOS 桌面辅助程序入口
├── mobile/              # Android / iOS gomobile 绑定接口
├── tools/build/         # 多平台构建工具
├── tunnel.go            # 隧道生命周期、本地 HTTP 代理与重连
├── main.go              # 连接协调、认证和 QUIC 数据连接
├── hole.go              # UDP 打洞流程
├── stun.go              # STUN 公网地址探测
├── control.go           # 控制通道
├── wire.go              # 协议帧编解码
└── .github/workflows/
    └── release.yml      # 多平台 CI 与 Release 发布流程
```

## 安全与限制

- 核心使用 FNID 标识目标设备，不需要 NAS 登录密码。
- 本地 HTTP 代理只监听 `127.0.0.1`，不要将其暴露到公网或局域网。
- 只从可信任的 GitHub Release 获取构建产物，并在集成或分发前校验 SHA-256。
- 诊断事件不包含协议凭据和会话密钥，但可能包含设备标识或网络地址，分享前应先检查。
- 连接依赖 FNOS 侧协调服务和远端 HTTP 服务；没有可用的 FNOS 设备及网络环境时，无法完成端到端连接。

## 常见问题

### 为什么探测日志中出现 `assisted_addrs_fallback`？

这表示 Android 系统拒绝了普通应用的网卡枚举请求，核心已通过默认路由自动获得本机 IPv4 地址并继续打洞。该事件只是说明使用了兼容路径，不代表连接失败。若随后出现 `UDP 打洞成功`、`P2P QUIC 直连已建立` 和 `NAS HTTP 验证完成`，说明 P2P 直连已经可用。

### 为什么显示 `发送探测包失败`，最后却连接成功？

协调服务可能同时返回 IPv4 和 IPv6 候选。当前打洞 socket 为 IPv4，核心会忽略不适用于该 socket 的 IPv6 候选；旧版本仍会把地址族不匹配显示为发送失败。新版本已过滤这类无害错误，实际连接结果应以 `UDP 打洞成功` 和 `NAS HTTP 验证完成` 为准。

### 出现 `SID receive timed out` 时应检查什么？

先确认同一轮日志已经完成 `STUN 公网映射` 和 `打洞协商`，再检查是否收到 `sid_timeout`。如果本机只能得到公网映射而没有任何辅助地址，在手机与 NAS 处于同一局域网或共享公网出口时，对端可能无法向本机回打。请使用包含默认路由源地址探测的新版核心，并确认 `events` 中有 `assisted_addrs_fallback` 或正常网卡候选。若仍超时，请检查手机是否开启了隔离访客 Wi-Fi、VPN、私密 DNS、系统防火墙或阻止本地 UDP 的安全软件。
