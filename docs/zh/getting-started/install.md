# 安装

这一页介绍安装 OpenVaala 的几种方式，以及每种方式包含哪些部分。

OpenVaala CLI 和 Runtime 服务支持 Linux、macOS 和 Windows（amd64 和 arm64）。OpenVaala App 还支持 Android 和 iOS，可以连接其他机器上的 Runtime 服务。

| | 终端界面、Runtime 服务、编辑器、Codex | Web 界面 | OpenVaala App |
| --- | --- | --- | --- |
| [GitHub Releases](#从-github-releases-安装) | 有 | 有 | macOS、Linux、Windows 和 Android 安装包 |
| [`go install`](#用-go-install-安装) | 有 | 有 | 桌面可执行文件，不是安装包 |
| [从源码构建](#从源码构建) | 有 | 有 | 桌面和移动端 |

## 要装哪个程序

- `openvaala`：命令行、Runtime 服务和 Web 界面。不看也不控制桌面时，只装它就够了。
- `openvaala-envd`：在桌面所在机器上共享画面、接收键鼠输入。用 CLI 启动 Runtime 服务时，要在本机另装它才能共享本机桌面。通过 SSH 共享桌面时，装在 SSH 目标机器上，不用装完整的 OpenVaala。走 VNC 时不用装它。
- `openvaala-app`：OpenVaala App 的可执行文件。桌面版自带命令行和桌面服务。只看远端画面的设备不用装 `openvaala-envd`。

## 从 GitHub Releases 安装

每个 [Release](https://github.com/VaalaCat/openvaala/releases) 里有：

- **各平台的 `openvaala` 二进制**，已经内置 Web 界面。在 Linux 或 macOS 上，加上可执行权限，放进 `PATH`：

  ```bash
  chmod +x openvaala-linux-amd64
  sudo mv openvaala-linux-amd64 /usr/local/bin/openvaala
  openvaala --version
  ```

  在 Windows 上，下载 `openvaala-windows-amd64.exe`（x64）或 `openvaala-windows-arm64.exe`（ARM64），改名为 `openvaala.exe`，在下载目录打开 PowerShell，运行 `./openvaala.exe --version`。将该目录加到 `PATH`，就能在其他目录运行 `openvaala`。

- **OpenVaala App 安装包**，有 macOS 版（同时支持 Apple 芯片和 Intel 的通用 `.dmg`，需要 macOS 13 或更高）、Linux 版（`.deb` 或 `.tar.gz`）和 Windows 版（`openvaala-setup-<version>-<arch>.exe`）。安装包也带着完整的命令行工具；怎么在终端里用它、各平台需要装什么，见 [OpenVaala App](../guides/desktop.md)。

  在 macOS 上，请先退出旧版再替换应用。升级后需要重新授予屏幕录制和辅助功能权限。如果此前已开启登录启动，请在「系统设置 → 通用 → 登录项」中移除旧条目，并在 OpenVaala 中重新开启登录启动。

  在 Linux 上，从同一个 Release 下载 `install.sh` 和符合本机架构的 `openvaala-<version>-linux-<arch>.tar.gz`，放在同一目录里。进入该目录，不用 `sudo`，直接运行：

  ```sh
  sh install.sh
  ```

  脚本使用本地压缩包，不会下载它；它把应用装到 `~/.local/openvaala.app`，并添加应用菜单入口。要卸载应用并保留设置和数据，运行 `sh install.sh --uninstall`。

- **Android APK**：下载 `openvaala-<version>-android.apk`，在设备上打开并安装。需要 Android 8.0 或更高版本。iOS 版从源码构建。

第三方声明包 `openvaala-desktop-notices.tar.gz` 在同一个 Release 的 **Assets** 里下载。单独分发安装包或容器镜像时，请一起附上。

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

需要 Go 1.27.4 或更高版本。

## 安装桌面服务 {#desktop-host}

请使用 v0.11.6 或更新的 `openvaala-envd`。桌面服务上报更早的发布版本时，桌面面板会提示升级。

先到[发布页](https://github.com/VaalaCat/openvaala/releases)看看和 `openvaala` 同版本的发布是否已经提供 `openvaala-envd`。旧版本没有这个文件。Linux 和 macOS 的文件名分别是 `openvaala-envd-linux-amd64`、`openvaala-envd-linux-arm64`、`openvaala-envd-darwin-amd64`、`openvaala-envd-darwin-arm64`。

Windows 上下载 `openvaala-envd-windows-amd64.exe` 或 `openvaala-envd-windows-arm64.exe`，改名为 `openvaala-envd.exe`，放到 `openvaala.exe` 旁。NSIS 安装的 App 已内置桌面服务。本机 Executor 和反向连接的 envd Executor 都可以采集 Windows 桌面，运行进程必须在已登录的图形会话中。SSH Executor 不支持采集 Windows 桌面。目前仅验证了交叉编译，未在 Windows 真机运行。

如果最新发布含有所需版本的桌面服务，可在桌面所在机器上用实际运行桌面服务的用户执行（需要 `curl`、`uname`、`tr` 和 `sed`）：

```bash
mkdir -p ~/.local/bin && curl -fL -o ~/.local/bin/openvaala-envd "https://github.com/VaalaCat/openvaala/releases/latest/download/openvaala-envd-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')" && chmod +x ~/.local/bin/openvaala-envd
```

这条命令安装到 `~/.local/bin/openvaala-envd` 并加上执行权限。面板里的「安装桌面服务」按钮会为 `v数字.数字.数字` 格式的正式版本选同一个发布标签，其他构建则用最新发布。

也可以下载对应文件，改名为 `openvaala-envd` 并加上执行权限。CLI 本机桌面可以放到 `openvaala` 同一目录，也可以放进 `PATH`。SSH 目标机器上放进登录账号的 `~/.local/bin` 或 `PATH`。

当 Go 模块的最新发布已包含 `cmd/openvaala-envd` 时，也可以用 Go 安装。让安装目录在 `PATH` 里；需要和旧版本配套时，把 `@latest` 换成对应的已发布版本号。

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala-envd@latest
```

如果 OpenVaala 是从源码构建的，在同一个检出目录运行 `go install ./cmd/openvaala-envd`，就能装上配套的桌面服务。

[电脑操作](../guides/computer-use.md#desktop-panel)介绍怎么打开面板、装 Linux 桌面环境和排错。

### 连接另一台机器

打开「设置 → Executor → 新增 → 连接另一台机器」，选择「安装方式」。没装过就先复制安装命令，再在**那台机器**上用普通用户运行连接命令。链接相当于密码，拿到它的人可以连成这台机器。第一次运行会把链接存进权限为 `0600` 的 `~/.config/openvaala/envd.yaml`，以后不带链接也能启动。同时连接多个服务器时，用 `--envd-config` 指定不同文件。

```sh
~/.local/bin/openvaala-envd envd connect '<连接链接>'
```

- **Windows：** 使用设置页给出的 PowerShell 命令。它把程序装到 `%LOCALAPPDATA%\OpenVaala\openvaala-envd.exe`，不用改 `PATH`。
- **Docker：** 使用设置页里的 `docker run` 命令。只能使用容器内的文件和命令，不支持桌面。
- **已有 openvaala：** 可以直接运行 `openvaala envd connect '<连接链接>'`。不支持远程桌面，需要时请安装 openvaala-envd。

要用 VNC 而不是内置采集，在 serve 上的 envd Executor YAML 中填写 `desktop.vnc_address`，需要密码时再填 `desktop.vnc_password`。地址必须是**从接入的那台机器**能访问的地址；VNC server 就跑在那台机器上时可填 `127.0.0.1:5900`。Executor 要保留桌面权限。

Linux 下勾选「开机自动连接」会给命令加 `--install`，安装并启动 systemd 用户服务。未登录时也要启动，需要 `loginctl enable-linger`；如果系统拒绝修改，程序会打印可手动运行的命令。停止并卸载服务（保留链接）：

```sh
~/.local/bin/openvaala-envd envd connect --uninstall
```

桌面 App 中选中远端服务器，打开「Executor → 这台电脑 → 允许远程使用这台电脑」，无需单独启动进程。关闭窗口后连接仍在后台运行，可以从系统托盘停止远程使用。打开「开机后自动开启」后，已启用的远程连接会在登录系统后在后台运行，不用打开 OpenVaala。

## 从源码构建

从源码可以构建带 Web 界面的 CLI，也可以构建 OpenVaala App。

需要：

- Go 1.27.4 或更高版本，以及 Git
- Node.js 24 或更高版本，以及 pnpm，用来构建 Web 界面

构建 CLI 和桌面版不需要 C 工具链。

```bash
git clone https://github.com/VaalaCat/openvaala.git
cd openvaala
script/build.sh
```

`script/build.sh` 先构建 Web 界面并打包进二进制，然后为本机平台生成 `dist/openvaala-<os>-<arch>` 和 `dist/openvaala-envd-<os>-<arch>`。常用选项：

- `--matrix`：为 Linux、macOS 和 Windows 的 amd64、arm64 都构建一份。
- `--os linux --arch amd64,arm64`：指定目标平台。
- `--skip-frontend`：不构建 Web 界面，沿用已经构建好的（没有就不带 Web 界面）。
- `--version v0.2.0`：指定版本号；默认用最近的 Git tag。
- `--output DIR`：输出到 `dist/` 以外的目录。

为 macOS、Linux 或 Windows 打包 OpenVaala App：

```bash
script/build-desktop.sh                          # macOS 通用版；Linux、Windows 的 amd64 和 arm64
script/build-desktop.sh --platform windows/amd64,windows/arm64
```

用 `--version v0.11.7` 指定桌面安装包和程序上报的版本。默认取最近可达的 `release/v*` Git tag；没有这样的 tag 时用 `v0.0.0+dev.<短提交号>`。

产物在 `dist/desktop/`。生成 macOS 的 `.dmg`、代码签名和公证需要一台 macOS 机器和对应的凭据；在其他机器上，脚本照样生成 `.app`，跳过这几步（也可以用 `--skip-dmg` 和 `--skip-notarize` 明确跳过）。

Windows 安装包需要 NSIS（`makensis`）。非 Windows 机器上找不到它时，脚本只生成 `OpenVaala.exe`，跳过安装包；也可以用 `--skip-installer` 明确跳过。WebView 模式的要求见 [Windows 平台说明](../guides/desktop.md#windows)。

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
