# Lever 移动端

## 安装 iOS 测试版

在 iPhone 上打开 [Lever 的 TestFlight 邀请](https://testflight.apple.com/join/Jg2qQPQw)。如果还没有 TestFlight，先按页面提示从 App Store 安装，再回到邀请页。接受邀请后，点「安装」即可使用 Lever，无需 Xcode。

## 连接电脑

手机端支持三种连接方式：

- **局域网直连（LAN Direct）**：无需部署任何服务。在同一 Wi-Fi 下，打开电脑端「设置 → 远程与设备」点击「配对新设备」，用手机 Lever 扫描局域网二维码或粘贴配对链接，即可通过 TLS 1.3 证书钉扎直连本机，并浏览与操作已开放 Agent 的对话与历史话题。
- **Lever Cloud（零知识托管中继）**：登录同一个 Lever Cloud 账号并在可信设备上通过 Ed25519 背书链批准新设备后，手机即可跨公网端到端加密（`mtls-v1`）连接名下所有在线执行机；无需公网 IP 或自建服务器，同局域网下仍自动优先走 LAN 直连。
- **自建独立盲中继（Standalone Blind Relay）**：需要完全自主掌控中继流量或内网穿透时，可部署 `lever-relay`（无数据库、支持自动 ACME 证书或自签名证书 SPKI 指纹固定），在电脑与手机填入同一个 Relay 地址与高熵接入密钥完成零知识配对，详见 [Relay 部署说明](../deploy/relay/README.md)。

无论通过 Lever Cloud 还是独立盲中继配对，在电脑「设置 → 远程与设备」启用「局域网直连」并信任该手机后，手机都会将签名密钥和已配对 Host 的身份证明保存在系统安全存储中；即使外网或中继断网，同一 Wi-Fi 下重开 App 也能直连。撤销设备背书或收回信任后，旧凭据会立即被拒绝；在任何离线或直连模式下，均可在电脑上随时收回单台设备的信任。

电脑可以按手机和已开放的 Agent 分别授权发消息、回答与审批、停止和接收派发。授权后，在手机上点选具体的回答或审批选项即可继续执行。仅设备对话须另外指定允许查看它的手机，内容和指令都只走 LAN。

开启「设置 → 锁屏通知」后，待回答或审批、运行失败和完成结果会经由零知识推送转发触发 APNs 或 FCM 通知（中继只接触设备 token 与加密的定位信息，聊天正文、审批命令和解密密钥始终保留在手机与执行机之间）。点开会进入对应 Chat 或 Topic 并更新请求状态。离开局域网或设备短暂离线时，未达消息与待办指令可暂存于端到端加密离线投递箱（Dropbox），上线后按原回执幂等补齐。[Relay 推送配置](../deploy/relay/README.md#3-手机系统推送)

## iOS 构建（原生 SwiftUI + Go Core XCFramework）

iOS 客户端位于 [`mobile/ios/`](ios/)，界面采用原生 SwiftUI（飞书 IM 风格消息流 + 主对话/独立话题混合时间线 + 原生话题 Sheet 抽屉 + 双向已读游标同步），底层通过 [`mobile/core/`](core/) 编译为 `LeverCore.xcframework` 复用 Lever 的 Ed25519 签名、TLS 1.3 证书钉扎、Bonjour 局域网发现、LAN / Cloud / Relay 自动切换与 APNs 载荷解密，凭证保存在系统原生 Keychain。

在配有 Xcode 和 iOS SDK 的 Mac 上构建。如需真机签名，为应用标识符 `app.lever.mobile` 启用 Push Notifications，或直接用 Xcode 打开 `mobile/ios/Lever.xcodeproj`；存在多组签名身份时可通过 `IOS_TEAM=<TEAM_ID> make mobile-ios` 指定团队。

```sh
xcrun --sdk iphoneos --show-sdk-version
make mobile-ios
# 或编译后直接通过 USB / 同局域网 Wi-Fi 无线覆盖安装到已配对 iPhone：
make mobile-ios-install
```

从仓库根目录运行。设备包输出到 `mobile/dist/ios-arm64/Lever.ipa`。首次安装需将描述文件包含的 iPhone 解锁并连接到 Mac，在手机上信任这台电脑并启用开发者模式；完成配对后，在同一局域网下可直接运行 `make mobile-ios-install` 无线构建并覆盖安装（多台设备时可通过 `IOS_DEVICE=<UDID|名称>` 指定目标，`IOS_LAUNCH=1` 可在安装后自动拉起 App）。如需手动安装，解压 IPA 后用 `xcrun devicectl list devices` 查看设备标识，再运行 `xcrun devicectl device install app --device DEVICE_ID "Payload/Lever.app"`。

在 Apple Silicon Mac 上测试模拟器版时，先启动一个 iPhone 模拟器，然后从仓库根目录运行：

```sh
make mobile-ios-simulator
xcrun simctl install booted "mobile/dist/ios-simulator/Lever.app"
xcrun simctl launch booted app.lever.mobile
```

### 发布到 TestFlight

在 App Store Connect 创建 `app.lever.mobile` 记录，并为当前团队配置好 `Apple Distribution` 证书与推送/App Group（`group.app.lever.mobile`）能力后，可直接归档并上传 TestFlight：

```sh
# 归档并直接上传到 App Store Connect / TestFlight（默认使用 UTC 时间戳作为递增 Build 号）
make mobile-ios-testflight

# 指定版本号与 Build 号，或设置 IOS_UPLOAD=0 仅本地导出 TestFlight IPA 到 mobile/dist/ios-testflight/Lever.ipa 校验
IOS_VERSION=0.4.0 IOS_BUILD_NUMBER=2 IOS_UPLOAD=0 make mobile-ios-testflight
```

若使用 App Store Connect API Key（免 Xcode 登录态 / 适合自动化脚本），可同时传入 `APPLE_API_KEY_PATH`、`APPLE_API_KEY_ID`、`APPLE_API_ISSUER_ID`。TestFlight 签名后的应用使用 APNs `production` 环境，本地开发装包使用 `development` 环境；配套推送服务的 `push.json` 建议将 `apns.environment` 设为 `"auto"` 以同时兼顾两者（或按需固定为 `"production"` / `"development"`）。

## Android 构建（原生 Jetpack Compose + Go Core JNI）

Android 客户端位于 [`mobile/android/`](android/)，采用与 iOS 架构对称的 **纯原生 Kotlin + Jetpack Compose + 共享 Go Core（[`mobile/core/`](core/) 编译为 `libLeverCore.so` + `libLeverCoreJNI.so`）**：

- **视觉与交互对齐**：复用 iOS 黑白灰阶视觉体系、Edge-to-Edge 透明系统栏、预测性返回手势、4-Tab（对话 / 工作 / 自动化 / 设置）、左滑快捷操作、流式 Markdown + 安全外链图片拦截、非抢滚底部锚定与软键盘联动、原生 Diff / 工作区 / PTY 终端。
- **数据与离线闭环**：SQLite WAL + FTS4 全文检索（含中文分字检索）、Android Keystore AES-256-GCM 凭证加密、Coil 3 鉴权媒体管道、离线 Outbox 与端到端加密离线投递箱（Dropbox）、共享离线 TipTap 富文本笔记内核（`web/src/mobile-note`）、本地离线截止提醒、FCM 加密通知快捷审批与锁屏实时进度卡片。

安装 JDK 17、Android SDK（API 36）与 NDK，并设置 `JAVA_HOME` 和 `ANDROID_HOME` 后，从仓库根目录运行：

```sh
make mobile-android        # 编译 Go Core + Release APK -> mobile/dist/android/lever-mobile-<VERSION>.apk
make mobile-android-debug  # 编译 Debug APK
make mobile-android-test   # 运行 Android JVM 单元测试
```

APK 默认输出到 `mobile/dist/android/lever-mobile-<VERSION>.apk`，可通过 `adb install -r` 安装。正式发行可通过环境变量 `ANDROID_KEYSTORE_PATH` / `ANDROID_KEYSTORE_PASSWORD` / `ANDROID_KEY_ALIAS` / `ANDROID_KEY_PASSWORD` 或 `scripts/build-release.sh android` 完成签名校验。
