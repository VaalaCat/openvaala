# 安装

这一页介绍安装 OpenVaala 的几种方式，以及每种方式包含哪些部分。

OpenVaala CLI 和 Runtime 服务支持 Linux 和 macOS（amd64 和 arm64）。OpenVaala App 还支持 Android 和 iOS，可以连接其他机器上的 Runtime 服务。不支持 Windows。

| | 终端界面、Runtime 服务、编辑器、Codex | Web 界面 | OpenVaala App |
| --- | --- | --- | --- |
| [GitHub Releases](#从-github-releases-安装) | 有 | 有 | macOS、Linux 和 Android 安装包 |
| [`go install`](#用-go-install-安装) | 有 | 有 | 桌面可执行文件，不是安装包 |
| [从源码构建](#从源码构建) | 有 | 有 | 桌面和移动端 |

## 从 GitHub Releases 安装

每个 [Release](https://github.com/VaalaCat/openvaala/releases) 里有：

- **各平台的 `openvaala` 二进制**，已经内置 Web 界面。下载适合你系统的那个，加上可执行权限，放进 `PATH`：

  ```bash
  chmod +x openvaala-linux-amd64
  sudo mv openvaala-linux-amd64 /usr/local/bin/openvaala
  openvaala --version
  ```

- **OpenVaala App 安装包**，有 macOS 版（同时支持 Apple 芯片和 Intel 的通用 `.dmg`，需要 macOS 13 或更高）和 Linux 版（`.deb` 或 `.tar.gz`）。安装包也带着完整的命令行工具；怎么在终端里用它、Linux 需要装什么，见 [OpenVaala App](../guides/desktop.md)。

  在 Linux 上，从同一个 Release 下载 `install.sh` 和符合本机架构的 `openvaala-<version>-linux-<arch>.tar.gz`，放在同一目录里。进入该目录，不用 `sudo`，直接运行：

  ```sh
  sh install.sh
  ```

  脚本使用本地压缩包，不会下载它；它把应用装到 `~/.local/openvaala.app`，并添加应用菜单入口。要卸载应用并保留设置和数据，运行 `sh install.sh --uninstall`。

- **Android APK**：下载 `openvaala-<version>-android.apk`，在设备上打开并安装。需要 Android 8.0 或更高版本。iOS 版从源码构建。

## 用 go install 安装

装了 Go 的话，下面的命令把命令行工具装到 `$(go env GOPATH)/bin`：

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala@latest
```

同一条命令换成 `cmd/openvaala-app`，会另外装一个名叫 `openvaala-app` 的程序，也放在 `$(go env GOPATH)/bin`。直接运行它会打开应用窗口，里面同样有完整的命令行工具。这是桌面可执行文件，不是应用包或安装包。见 [Linux 依赖](../guides/desktop.md#linux)。

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala-app@latest
openvaala-app                  # 原生界面
openvaala-app app --webview     # WebView 窗口
```

发布版本的 tag 包含已经构建好的 Web 页面，所以用 `@latest` 或指定发布版本安装上面两个程序后，都可以直接使用 Web 界面，不需要 Node.js 或 pnpm。开发分支不把生成的页面放进 Git，因此 `@main` 无法给浏览器或 WebView 提供本机的 Web 界面。这不影响原生界面，也不影响用 WebView 连接提供 Web 界面的远端服务。要从开发版提供 Web 界面，请按下面的说明从源码构建。在本仓库的检出目录里，用 `go install ./cmd/openvaala` 或 `go install ./cmd/openvaala-app` 安装你当前检出的版本。

需要 Go 1.27.3 或更高版本。

## 从源码构建

从源码可以构建带 Web 界面的 CLI，也可以构建 OpenVaala App。

需要：

- Go 1.27.3 或更高版本，以及 Git
- Node.js 24 或更高版本，以及 pnpm，用来构建 Web 界面

构建 CLI 和桌面版不需要 C 工具链。

```bash
git clone https://github.com/VaalaCat/openvaala.git
cd openvaala
script/build.sh
```

`script/build.sh` 先构建 Web 界面并打包进二进制，然后为本机平台生成 `dist/openvaala-<os>-<arch>`。常用选项：

- `--matrix`：为 Linux 和 macOS 的 amd64、arm64 都构建一份。
- `--os linux --arch amd64,arm64`：指定目标平台。
- `--skip-frontend`：不构建 Web 界面，沿用已经构建好的（没有就不带 Web 界面）。
- `--version v0.2.0`：指定版本号；默认用最近的 Git tag。
- `--output DIR`：输出到 `dist/` 以外的目录。

为 macOS 或 Linux 打包 OpenVaala App：

```bash
script/build-desktop.sh                          # macOS 通用版，Linux amd64 和 arm64
script/build-desktop.sh --platform linux/amd64   # 只构建一个目标
```

产物在 `dist/desktop/`。生成 macOS 的 `.dmg`、代码签名和公证需要一台 macOS 机器和对应的凭据；在其他机器上，脚本照样生成 `.app`，跳过这几步（也可以用 `--skip-dmg` 和 `--skip-notarize` 明确跳过）。

两个脚本都可以加 `--help` 查看全部选项。

### 移动版 App

在本地构建 OpenVaala App 的 Android 版，需要 JDK、Android SDK、NDK 和 SDK 平台工具。在仓库根目录构建 APK，再装到已开启 USB 调试的设备或正在运行的模拟器：

```bash
go run github.com/VaalaCat/mygo/cmd/mygo build -platform android -o dist/mobile
adb install -r dist/mobile/android/openvaala-*.apk
```

iOS 用装有 Xcode 的 Mac，通过 MyGo 的 `ios` 或 `ios/simulator` 目标构建。移动版 App 连接其他机器上的 Runtime 服务。

## 下一步

接着看[快速开始](quickstart.md)，添加模型，开始第一个对话。
