# OpenVaala App {#桌面端}

OpenVaala App 支持 macOS、Linux、Windows、Android 和 iOS。本页介绍桌面版的两种界面和手机上的连接方式，安装包和本地构建方式见[安装](../getting-started/install.md)。

在 macOS、Linux 和 Windows 上，App 包含完整的命令行工具和两种界面：

- **原生界面**（默认）：OpenVaala 自己绘制的界面，多了一些功能，比如内置终端。
- **WebView**：在原生窗口里显示 [Web 界面](web.md)，用 `--webview` 启动。

![桌面端的原生界面](../../images/desktop-native.png)

## 打开

在桌面系统上，从应用菜单里启动 **OpenVaala**，或者在终端里运行：

```bash
openvaala                  # 原生界面（与 openvaala app 相同）
openvaala app --webview     # WebView 窗口（与 openvaala --webview 相同）
```

这里的 `openvaala` 指桌面端自己的可执行文件（见[从桌面端使用 CLI](#从桌面端使用-cli)）。每种界面最多开一个窗口，再次启动同一种界面会把已有窗口切到前面。原生窗口和 WebView 窗口可以同时开着。

用 [`go install`](../getting-started/install.md#用-go-install-安装) 装上的程序名叫 `openvaala-app`，不会替换命令行里的 `openvaala`。`$(go env GOPATH)/bin` 在 `PATH` 里时：

```bash
openvaala-app                  # 原生界面
openvaala-app app --webview     # WebView 窗口
```

还没有配置模型 Provider 时，在 **设置 → 模型服务** 里添加。原生界面的空白页上也有一个 **添加模型服务** 按钮。

## 和 Runtime 服务的关系

桌面版的两种界面默认使用本机的 Runtime 服务，没在运行就启动它，所以它们和终端界面、浏览器里的 Web 界面、编辑器、Codex 共享所有对话：

<!-- scene: shared-progress | 每个客户端实时显示同一个对话 -->
```text
            Runtime 服务
       ┌─ one conversation ─┐
       │  messages, tools,  │
       │  queue, subagents  │
       └──┬───────┬──────┬──┘
          ▼       ▼      ▼
      terminal  browser  desktop
      （各自实时显示
        同一个 Turn）
```

桌面端启动的 Runtime 服务在你关掉窗口后会继续运行，直到你执行 `openvaala serve stop`。

用桌面版 App 启动的 Runtime 服务自带桌面服务。如果 App 接上的是由独立 CLI `openvaala` 启动的服务，要在那台机器上[另装 `openvaala-envd`](../getting-started/install.md#desktop-host)，或给 Executor 配置 VNC。仅在查看端安装 App 不会给远端装上桌面服务。

单独安装的 `openvaala-envd` 若上报低于 v0.11.6 的发布版本，桌面面板会提示升级。不必和 `openvaala` 版本一致。

关掉窗口不会停下你已经发出的任何任务：正在运行的 Turn 会继续，可能继续消耗模型 Provider 的额度。原生界面终端面板里打开的终端也会继续运行，下次启动后回到终端面板。

在目标机器的「设置 → World → 远程访问」打开开关，保存并重启。用另一台设备扫码，或在桌面系统上运行 `openvaala app --url '<远程访问链接>'`。即使加了 `--webview`，World 链接也会用原生界面打开。App 会把连接和 Token 保存在服务器列表中。

## 原生界面和 WebView

桌面版的两种界面都有对话、子 Agent、上下文、Turn、RPC 和调试面板，排队消息，以及模型服务设置。原生界面另外还有：

- 终端面板，
- 命令面板（Ctrl+K，macOS 上是 Cmd+K），
- 把对话导出为 Markdown，
- 一轮结束时的系统通知，
- 粘贴图片、选择图片文件，以及输入框快捷键（Ctrl/Cmd+Enter 排队一条消息；输入框为空时按 Esc 停下正在运行的那一轮；↑ 调出以前发过的消息）。

![桌面端用 WebView 界面显示一个对话](../../images/desktop-webview.png)

两种界面之间不共享未发送的草稿和界面偏好。原生界面在有未发送草稿或未保存设置时，退出前会先问你。WebView 里的草稿在窗口关闭或刷新时会丢失。

两种界面都可以在设置里切换中英文、切换浅色和深色主题。原生界面默认是中文，在通用设置的 **语言** 里修改。

## 桌面和浏览器面板

从工作区标签栏的「+」菜单（手机用工作区标签抽屉）打开终端或浏览器。如果当前对话有多台机器支持该操作，先选机器；只有一台时直接打开。

在 MyGo 原生界面中，只要有一台 Executor 能开桌面，标签栏的「+」菜单或标签页抽屉就会显示「桌面」；有多台时可在二级菜单里选，无需更改对话的工作位置。Android 版仅在连接远程 Runtime 服务时显示此入口，使用 App 内置的本机服务时不显示。你可以看画面、点击、拖动、滚动、输入文字和发送组合键。能否同步剪贴板和改分辨率取决于桌面来源。见[本机、SSH 和 VNC 的设置](computer-use.md#desktop-panel)及[打不开怎么办](computer-use.md#desktop-troubleshooting)。

浏览器只有一个网页时，地址栏旁的「+」新建网页；多网页时，标签排在工具栏上方。窄面板改用数字按钮；手机点它从底部抽屉选网页。面板变窄时，「窗口大小」「画质和帧率」和「只读」移入「⋯」，远端会话也在这里切换或结束。

原生和 Web 界面新开的远程桌面标签默认「只读」，在工具栏关闭「只读」即可接管。切换标签或断线重连会保留该标签的选择；关闭标签再打开，会恢复只读。原生桌面面板变窄时，工具栏仍保留「只读」按钮，触控界面也一样。浏览器面板需手动开启「只读」，开启后可随时点工具栏的眼睛关闭。只读不会停下 Agent 的操作。WebView 的用法见 [Web 界面](web.md)。

原生和 Web 界面的远程桌面在未选过色深时默认用 **16 位**。可以在「视图」菜单中修改。切换标签或重连会保留该标签的选择，新标签沿用上次选择。VNC 等不支持调整色深的宿主仍用 32 位，不显示色深菜单。

## 平台说明

### macOS

- 需要 macOS 13 或更高版本。应用是同时支持 Apple 芯片和 Intel 的通用版。
- WebView 界面用系统自带的 WebKit，不需要额外安装。
- 发布的安装包暂未经过 Apple Developer ID 签名和公证。

### Linux

- 支持 amd64 和 arm64。
- 原生界面需要 GTK 4.14 或更高版本：Debian 和 Ubuntu 上是 `libgtk-4-1`，Fedora 和 Arch Linux 上是 `gtk4`。
- WebView 界面还需要 WebKitGTK 6.0：Debian 和 Ubuntu 上是 `libwebkitgtk-6.0-4`，Fedora 上是 `webkitgtk6.0`，Arch Linux 上是 `webkitgtk-6.0`，openSUSE 上是 `libwebkitgtk-6_0-4`。如果没装 WebKitGTK，去掉 `--webview` 就能打开原生界面。

### Windows

- 支持 Windows 10 1809 或更高版本和 Windows 11，架构为 x64 或 ARM64。从 [Releases](https://github.com/VaalaCat/openvaala/releases) 下载并运行 `openvaala-setup-<version>-<arch>.exe`。
- 只有 `--webview` 模式需要 Microsoft Edge WebView2 Runtime。Windows 11 自带；Windows 10 若未安装，可[从微软下载](https://developer.microsoft.com/microsoft-edge/webview2/)。原生界面不需要它。

### Android 和 iOS

移动版 App 打开原生界面，连接其他机器上的 Runtime 服务。本地构建方式见[移动版 App](../getting-started/install.md#移动版-app)。

## 从桌面端使用 CLI

桌面端安装包包含所有 `openvaala` 命令（`tui`、`serve`、`web`、`acp`、`codex` 等），但它不会把自己加进 `PATH`，也不会替换你另外安装的 `openvaala`。`go install` 装上的 `openvaala-app` 在 `$(go env GOPATH)/bin` 已经在 `PATH` 里时，可以直接运行。要用安装包里的 CLI，直接运行应用里的可执行文件：

```bash
# macOS
/Applications/OpenVaala.app/Contents/MacOS/OpenVaala tui
```

在 Windows 上，从安装目录运行 `OpenVaala.exe`，例如在 PowerShell 里运行 `./OpenVaala.exe app --webview`。运行 `tui`、`serve` 等命令也可以直接下载独立的 `openvaala-windows-<arch>.exe`。

如果你还另外装了一个不同版本的 `openvaala`，当正在运行的 Runtime 服务是由另一个可执行文件启动的时候，客户端会给出提示。运行 `openvaala serve stop`，再让你想用的那个重新启动它。
