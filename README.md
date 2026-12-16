# FeiNiuMusicP2PCore

FeiNiuMusic 使用的跨平台直连 P2P 核心组件。项目使用 Go 实现 FNOS 设备之间的网络探测、NAT 穿透、QUIC 直连和 HTTP 隧道，为 FeiNiuMusic 提供统一的远程访问通道。

本仓库负责维护和构建 P2P 核心，不是独立的音乐播放器，也不包含 NAS 管理界面。Flutter 应用通过本仓库生成的 Android AAR、iOS XCFramework 或桌面辅助进程接入核心能力。

## 项目用途

当手机或电脑与 FNOS 设备不在同一个局域网时，传统局域网地址通常无法直接访问。FeiNiuMusicP2PCore 负责尝试建立设备间的 P2P 网络连接，并在本机启动一个仅监听回环地址的 HTTP 代理，将应用发出的请求转发到远端 FNOS 服务。

主要用途：

- **远程直连**：在不同网络环境下尝试建立设备间的 UDP P2P 连接。
- **NAT 穿透**：通过协调服务、STUN 地址探测和 UDP 打洞流程发现可用的对端路径。
- **QUIC 数据通道**：打洞成功后建立 QUIC 连接，并通过 QUIC Stream 承载 HTTP 请求与响应。
- **本地 HTTP 入口**：向上层应用提供本机 HTTP 代理地址，应用无需直接处理 P2P 协议细节。
- **连接状态与诊断**：提供连接阶段、远端地址、错误信息和有限长度的诊断事件，便于应用展示连接状态和排查问题。
- **跨平台复用**：Android、iOS 和桌面端共用同一套 Go 协议实现，减少平台间行为差异。

> 本项目实现的是 P2P 直连通道，不是通用 VPN，也不负责音乐索引、播放、账号登录或 NAS 文件管理。

## 工作原理

整体连接过程如下：

1. 应用向核心提供 FNOS 设备的 FNID。
2. 核心请求 FNOS 连接协调接口，获取本次连接所需的协调信息。
3. 核心通过 STUN 探测公网 UDP 映射，并收集本机网络候选地址。
4. 双方进行 UDP 打洞协商，尝试建立点对点连接。
5. 打洞成功后建立 QUIC 连接，并验证远端 HTTP 服务可正常响应。
6. 核心在本机启动 HTTP 代理，将请求通过 QUIC 转发至远端 FNOS 服务。
7. 连接中断后核心按策略自动重连；达到重试上限后停止并报告失败。

简化链路：

```text
FeiNiuMusic
    |
    | HTTP 请求
    v
本机回环 HTTP 代理
    |
    | QUIC Stream
    v
P2P / UDP 打洞连接
    |
    v
远端 FNOS HTTP 服务
```

核心默认优先监听 `127.0.0.1:5666`；端口被占用时会自动选择一个可用的临时端口，并将实际地址返回给应用。代理将请求转发到远端的 `127.0.0.1:9018` 服务。

## 支持平台

| 平台 | 支持架构 / 产物 | 说明 |
| --- | --- | --- |
| Windows | amd64、arm64 | 桌面辅助程序 |
| Linux | amd64、arm64、arm | 桌面辅助程序 |
| macOS | amd64、arm64 | 桌面辅助程序 |
| Android | arm64-v8a、armeabi-v7a、x86_64 | Android AAR |
| iOS | XCFramework | 同时包含 iOS 设备与模拟器切片 |

平台构建产物由 GitHub Actions 统一生成。Android 核心绑定使用 Android API 27；iOS 构建目标最低版本为 iOS 15.0。

## 如何使用

### 1. 在 FeiNiuMusic 中集成

普通应用开发者通常不需要手动编译本仓库。请使用本仓库 GitHub Releases 中与应用平台和 CPU 架构对应的构建产物，或由 FeiNiuMusic 项目中的集成脚本自动获取。

| 平台 | 应用集成位置 |
| --- | --- |
| Android | `native/p2p/android/fnp2p.aar` |
| iOS | `native/p2p/apple/Fnp2p.xcframework` |
| Windows | `native/p2p/bin/windows_<arch>/fn-p2p.exe` |
| Linux | `native/p2p/bin/linux_<arch>/fn-p2p` |
| macOS | `native/p2p/bin/darwin_<arch>/fn-p2p` |

Android 默认使用 `arm64-v8a`。如需适配其他架构，可在应用的 `android/gradle.properties` 中设置：

```properties
# 32 位 ARM Android 设备
p2pAndroidAbis=armeabi-v7a

# x86_64 Android 模拟器
p2pAndroidAbis=x86_64
```

应用正常构建时会按配置获取对应的 AAR。若使用多 ABI 通用构建配置，需要提供包含所需 ABI 的通用 AAR；具体集成逻辑以 FeiNiuMusic 仓库当前实现为准。

### 2. 桌面辅助程序接口

Windows、Linux 和 macOS 使用 `fn-p2p` 辅助程序。启动时通过命令行参数传入 FNID：

```bash
./fn-p2p -fnid YOUR_FNID
```

Windows 示例：

```powershell
.\\fn-p2p.exe -fnid YOUR_FNID
```

辅助程序通过标准输入/输出使用一行一个 JSON 消息的命令协议：

- 启动时传入 `-fnid`，程序开始连接。
- 连接成功后输出包含 `url` 的 JSON，例如 `{"url":"http://127.0.0.1:5666"}`。
- 向标准输入发送 `status` 并换行，可查询当前连接状态。
- 向标准输入发送 `stop` 并换行，可停止连接并退出。
- 状态消息包含 `connected`、`stage`、`url`、可选的 `remote`、`error` 和 `events` 字段。

示例交互：

```text
输入：status
输出：{"type":"status","status":{"connected":true,"stage":"connected","url":"http://127.0.0.1:5666"}}

输入：stop
程序停止并退出
```

实际端口可能因默认端口占用而变化，应用必须使用启动结果中的 `url`，不要自行假设端口固定为 5666。桌面程序需要由上层应用管理其生命周期，并在不再使用时发送 `stop` 或结束进程。

### 3. Android / iOS 原生绑定接口

移动端通过 gomobile 导出的 `mobile` 包调用核心。当前对外接口如下：

| 方法 | 参数 | 返回值 / 行为 |
| --- | --- | --- |
| `Start(fnID)` | FNID | 返回 JSON；成功时包含本地代理 `url`，失败时包含 `error` 和连接 `status` |
| `Status()` | 无 | 返回当前连接状态 JSON |
| `Stop()` | 无 | 停止连接并释放相关资源 |

Go 侧接口定义位于 `mobile/mobile.go`。Android 和 iOS 使用相同的 JSON 返回结构；平台侧应解析返回值并根据状态更新 UI。

### 4. 状态字段与连接阶段

状态 JSON 的主要字段：

| 字段 | 含义 |
| --- | --- |
| `connected` | 当前 P2P 数据连接是否可用 |
| `stage` | 当前连接阶段 |
| `url` | 本地 HTTP 代理地址 |
| `remote` | 已连接的对端地址（可选） |
| `error` | 最近的错误信息（可选） |
| `events` | 最近的诊断事件列表（可选，最多保留 60 条） |

常见阶段包括：

- `stopped`：已停止。
- `connecting`：正在建立首次连接。
- `visit/info`：正在获取连接协调信息。
- `stun`：正在探测公网 UDP 映射。
- `quic`：正在建立协调通道。
- `login`：设备认证阶段。
- `nat_hole_resp`：等待打洞协商结果。
- `reconnecting`：连接中断，正在自动重连。
- `connected`：P2P 数据连接已建立。
- `failed`：连接失败或自动重连达到上限。

诊断事件会过滤协议凭据和会话密钥，不应将设备标识、私有诊断内容或其他敏感信息写入公开日志。

## 从源码构建

### 环境要求

- Go：项目 `go.mod` 声明 Go 1.26.0；CI 当前使用 Go 1.27.1。
- Android：安装 Android SDK 和 NDK。
- iOS：必须在 macOS 上安装 Xcode 和命令行工具。
- 桌面端：可交叉编译 Windows、Linux 和 macOS 的目标程序；iOS 不能在 Windows 或 Linux 主机上构建。

首次构建 Android / iOS 时，构建工具会在仓库的 `.tools/bin` 目录准备固定版本的 `gomobile` / `gobind` 工具。

所有命令均在本仓库根目录执行。

### 1. 运行测试

```bash
go test ./...
```

### 2. 构建桌面端

```bash
# Windows amd64
go run ./tools/build -target desktop -os windows -arch amd64

# Windows arm64
go run ./tools/build -target desktop -os windows -arch arm64

# Linux amd64
go run ./tools/build -target desktop -os linux -arch amd64

# Linux arm64
go run ./tools/build -target desktop -os linux -arch arm64

# Linux ARM 32 位
go run ./tools/build -target desktop -os linux -arch arm

# macOS Apple Silicon
go run ./tools/build -target desktop -os darwin -arch arm64

# macOS Intel
go run ./tools/build -target desktop -os darwin -arch amd64
```

默认输出到 `dist/<系统>_<架构>/fn-p2p`；Windows 文件扩展名为 `.exe`。

### 3. 构建 Android AAR

先准备本机 Android SDK 和 NDK，然后执行：

```powershell
# 默认构建 arm64-v8a
go run ./tools/build -target android -sdk C:\\Android\\Sdk -ndk C:\\Android\\Sdk\\ndk\\<NDK版本>

# armeabi-v7a
go run ./tools/build -target android -android-abis arm -sdk C:\\Android\\Sdk -ndk C:\\Android\\Sdk\\ndk\\<NDK版本>

# x86_64
go run ./tools/build -target android -android-abis amd64 -sdk C:\\Android\\Sdk -ndk C:\\Android\\Sdk\\ndk\\<NDK版本>

# 一次构建多个 ABI
go run ./tools/build -target android -android-abis arm,arm64,amd64 -sdk C:\\Android\\Sdk -ndk C:\\Android\\Sdk\\ndk\\<NDK版本>
```

构建工具参数中的 ABI 简写对应关系：

| 构建参数 | Android ABI |
| --- | --- |
| `arm64` | `arm64-v8a` |
| `arm` | `armeabi-v7a` |
| `amd64` | `x86_64` |

默认输出到 `dist/android-<ABI组合>/fnp2p.aar`。

### 4. 构建 iOS XCFramework

在 macOS 主机上执行：

```bash
go run ./tools/build -target ios
```

默认输出到 `dist/ios/Fnp2p.xcframework`。

### 5. 直接安装到 FeiNiuMusic 项目

如果需要在构建后直接将产物复制到 FeiNiuMusic 项目，可使用 `-app` 指定 Flutter 项目根目录：

```bash
# 桌面端示例
go run ./tools/build -target desktop -os linux -arch amd64 -app /path/to/FeiNiuMusic

# Android 示例（SDK / NDK 路径按本机环境填写）
go run ./tools/build -target android -sdk /path/to/Android/Sdk -ndk /path/to/Android/Sdk/ndk/<version> -app /path/to/FeiNiuMusic

# iOS 示例（仅 macOS）
go run ./tools/build -target ios -app /path/to/FeiNiuMusic
```

构建工具会将产物复制到前述对应的 `native/p2p` 目录。构建过程还会在 `dist/manifests` 生成清单，记录版本、Git commit、Go 版本、源码 SHA-256 和产物 SHA-256。

## 版本与发布

项目使用语义化版本号（Semantic Versioning）：

- **正式版**：使用 `v主版本.次版本.修订版本`，例如 `v1.2.3`。
- **开发预览版**：推送到 `main` 后由 CI 自动生成带运行编号的预发布版本。
- **手动发布**：可通过 GitHub Actions 的手动运行入口指定版本号；带连字符的版本号会作为预发布版。
- **Pull Request**：执行测试和构建验证，不发布 Release。

创建并推送正式版本标签：

```bash
git tag v1.2.3
git push origin v1.2.3
```

### Release 下载内容

每次完整发布会将各平台产物作为独立附件平铺在 GitHub Release 页面，同时提供一个包含全部文件的总压缩包。

| 类型 | 文件示例 |
| --- | --- |
| Android arm64 | `fnp2p-android-arm64-v8a.aar` |
| Android ARM 32 位 | `fnp2p-android-armeabi-v7a.aar` |
| Android x86_64 | `fnp2p-android-x86_64.aar` |
| iOS | `fnp2p-ios.xcframework.zip` |
| Windows | `fnp2p-windows-amd64.exe`、`fnp2p-windows-arm64.exe` |
| Linux | `fnp2p-linux-amd64`、`fnp2p-linux-arm64`、`fnp2p-linux-arm` |
| macOS | `fnp2p-darwin-amd64`、`fnp2p-darwin-arm64` |
| 校验文件 | `SHA256SUMS`、各平台构建清单 JSON |
| 全平台总包 | `FeiNiuMusicP2PCore-<版本号>-all.zip` |

下载入口：<https://github.com/kuilei0926/FeiNiuMusicP2PCore/releases>

建议集成时优先下载当前平台和 ABI 对应的独立文件；需要离线归档或一次性获取所有平台文件时，再下载 `-all.zip`。下载后可使用 `SHA256SUMS` 校验文件完整性。

## 连接超时与重连策略

- 首次连接尝试的超时时间为 15 秒。
- 首次连接成功后，如果连接中断，核心最多自动重连 5 次。
- 重连等待时间从 1 秒开始逐步增加，最长不超过 15 秒。
- 达到重连上限后，状态变为 `failed`，保留最终错误和诊断事件；应用可在用户主动重新探测时重新启动连接。
- 调用 `Stop` 会关闭本地代理、连接和相关资源。

## 目录结构

```text
.
├── cmd/helper/       # Windows / Linux / macOS 桌面辅助程序入口
├── mobile/           # Android / iOS gomobile 绑定接口
├── tools/build/      # 多平台构建工具
├── tunnel.go         # 隧道生命周期、本地 HTTP 代理与重连管理
├── main.go           # 连接协调、认证和 QUIC 数据连接
├── hole.go           # UDP 打洞流程
├── stun.go           # STUN 公网地址探测
├── control.go        # 控制通道加密
├── wire.go           # 协议帧编解码
├── dist/             # 本地构建产物（不提交到 Git）
└── .github/workflows/
    └── release.yml   # 多平台 CI 与 Release 发布流程
```

## 安全与使用注意

- 启动核心需要 FNID；核心不会要求或接收 NAS 登录密码。
- 本地 HTTP 代理仅绑定 `127.0.0.1`，不要将其改为监听公网网卡。
- 请通过受信任的 GitHub Release 获取二进制文件，并在集成或分发前校验 SHA-256。
- 诊断信息用于连接排查，不应公开分享包含真实设备标识或内部网络信息的日志。
- 本项目依赖 FNOS 侧连接协调服务及对应远端服务，无法在没有可用 FNOS 设备和网络环境的情况下单独完成端到端连接。

## 许可证

本仓库当前未在 README 中声明开源许可证。使用、修改或再分发前，请以仓库实际许可证文件及项目维护者说明为准。
