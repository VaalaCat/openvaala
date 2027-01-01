# 电脑操作

在 [Web 界面](web.md)或 [OpenVaala App](desktop.md) 的对话里打开「桌面」，就能看画面、点击和输入。想让 Agent 操作同一块屏幕，再装 `agent-desktop`；Agent 不需要你一直开着面板。

## 连接桌面面板 {#desktop-panel}

从标签栏的「+」菜单（手机用工作区标签抽屉）打开「桌面」，有多台可用机器时在菜单里选，不必更改对话默认 Executor。Android 版只在连接远程 Runtime 服务时提供这个入口。

1. **本机**：选 `local`。用 App 启动的 Runtime 服务自带桌面服务；用 CLI 启动的，要在运行 `openvaala` 的机器上[另装 `openvaala-envd`](../getting-started/install.md#desktop-host)。不用填 VNC 地址。
2. **SSH**：添加并选择 [SSH Executor](../configuration/executors.md#ssh-executor)。用配置里的 SSH 用户登录目标机器，把 `openvaala-envd` 装进该用户的 `~/.local/bin` 或 `PATH`。不必在远端装 `openvaala` 或 App。要看已登录的桌面，请用能访问该桌面会话的账号。
3. **VNC**：如果已经在用 VNC，或机器不能运行 `openvaala-envd`，按下面的步骤配置。**填了 VNC 地址就只连 VNC**，连不上也不会改用桌面服务。

Windows 桌面采集仅限已登录图形会话里的本机 Executor，不支持通过 SSH Executor 采集 Windows 桌面。目前仅验证了交叉编译，未在 Windows 真机运行。

在 Alpine 上不能运行 `openvaala-envd`。请用 VNC，或把桌面放在另一台机器上。

### Linux 没有登录桌面 {#virtual-desktop}

装好 [Xvfb、XFCE、XFCE Terminal 和 `dbus-x11`](#desktop-install) 后，再打开面板。没有可用的登录桌面时，OpenVaala 会用运行桌面服务的账号开一个虚拟桌面。让 Agent 先[加载桌面变量](#agent-desktop)再启动应用，就能在同一个「桌面」面板看到窗口。

关面板不等于注销。要结束虚拟桌面，先保存工作，再从 XFCE 菜单选「注销」。下次连接会开一份新的。按 [systemd 的说明](https://www.freedesktop.org/software/systemd/man/latest/logind.conf.html#KillUserProcesses=)，通常退出 SSH 不会结束虚拟桌面；如果管理员将 `KillUserProcesses` 设为 `yes`，退出所有 SSH 会话后，由这些会话启动的虚拟桌面也会结束，下次连接会重新打开。

### 启动并设置 VNC

- **Linux**：推荐 **TigerVNC**。如果要单独开一个图形会话，安装 TigerVNC，用 `vncpasswd` 设置密码，再以桌面用户运行 `vncserver :1 -localhost yes -SecurityTypes VncAuth`（部分发行版的命令叫 `tigervncserver`）。显示编号 `:1` 通常监听端口 `5901`。在这个会话里运行要查看或操作的应用。要共享已有的 X11 桌面，也可以用 `x11vnc -storepasswd` 设置密码，再在该会话中运行 `x11vnc -display "$DISPLAY" -localhost -usepw -forever`（默认端口 `5900`）。
- **macOS**：在「系统设置 → 通用 → 共享」打开「屏幕共享」，在其设置里勾选「VNC 显示程序可以使用密码控制屏幕」并设置密码。没有另设端口时用 `5900`。系统自带的服务如果不能只监听回环地址，请限制对 VNC 端口的访问。

在「设置 → Executor」中编辑 `local` 或 SSH Executor 的 VNC 地址和密码。也可以在运行 `openvaala` 的机器上编辑 `~/.config/openvaala/` 下的文件：

```yaml
# config.yaml
server:
  desktop:
    vnc_address: 127.0.0.1:5901
    vnc_password: "12345678"
```

```yaml
# executors/desktop-box.yaml
id: desktop-box
kind: ssh
description: Linux workstation with a graphical desktop
workspace_directory: /home/me
ssh:
  address: me@desktop-box.example.com:22
desktop:
  vnc_address: 127.0.0.1:5901
  vnc_password: "12345678"
```

`vnc_address` 填**从 Executor 所在机器看过去**的 `主机:端口`，不是从浏览器看过去的地址。建议让 VNC server 只监听回环地址，例如 `127.0.0.1:5901`。对于 SSH Executor，OpenVaala 会通过 SSH 访问这个地址。

> [!WARNING]
> 密码以明文保存，请换成自己的密码。**纯数字 `vnc_password` 在 YAML 中要加引号**（例如 `"12345678"`）。`config.yaml` 里的纯数字密码如果没加引号，整份配置加载失败。

旧 VNC server（如 x11vnc）收不了中文剪贴板。面板会提示失败；如果服务端稍后才拒绝，远端可能已经贴出旧内容。换 TigerVNC，或清掉 VNC 地址、直接用桌面服务。

## 安装按钮与手动安装 {#desktop-install}

点「安装桌面服务」或「安装桌面环境」，会打开对应 Executor 的终端并填好命令。先看一遍命令，再按回车执行。装完回到桌面面板重试。

没有按钮时，用 SSH 或本机终端登录桌面所在机器。[手动安装 `openvaala-envd`](../getting-started/install.md#desktop-host)。如果缺桌面环境，按发行版运行下面的命令（需要 `sudo` 权限）：

Debian / Ubuntu:

```bash
sudo apt update && sudo env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11
```

Fedora:

```bash
sudo dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11
```

AlmaLinux 9:

```bash
sudo dnf install -y epel-release && sudo dnf install -y xorg-x11-server-Xvfb @Xfce xfce4-terminal dbus-x11
```

其他发行版请用系统的包管理器安装对应软件。

## 打不开怎么办 {#desktop-troubleshooting}

下面的 `{name}` 是面板里显示的 Executor 名字。

- **{name} 上没有安装桌面服务。** 点「安装桌面服务」，或手动安装，确认运行桌面服务的账号能找到 `openvaala-envd`。
- **{name} 上没有安装桌面环境。** Linux 找不到可用桌面。登录图形桌面，或点「安装桌面环境」装好虚拟桌面所需的软件。
- **{name} 没有允许共享屏幕。** 打开 macOS 本机桌面时，OpenVaala 会向系统请求尚未开启的「屏幕录制」和「辅助功能」权限。是否弹窗由 macOS 决定；如果拒绝过录屏，系统不会再弹窗。没有弹窗时，请到「系统设置 → 隐私与安全性」手动开启缺少的权限。从终端启动 `openvaala` 时，请授权给那个终端 App。授权后点重试；如果仍打不开，重启 OpenVaala。通过 SSH 连接另一台 Mac 时，授权窗口不一定会出现；请在那台 Mac 上授权，或启用 macOS「屏幕共享」，改用 VNC 连接。
- **{name} 的 VNC 密码不正确。** 服务端拒绝了密码；到 Executor 设置里核对 VNC 密码，再重试。
- **{name} 上的桌面服务版本不一致。** 把 OpenVaala 和桌面所在机器上的 `openvaala-envd` 更新到同一版本，再重试。
- **连不上 {name} 的桌面。** 确认机器已开机、网络可达，再核对 SSH 地址和登录账号，或 VNC 服务和端口。
- **和 {name} 的桌面的连接断开了。** 先确认远端和网络已恢复，再点「重新连接」。
- **{name} 不支持打开桌面。** 选支持桌面的本机或 SSH Executor；如果那台机器不能运行桌面服务，就启动 VNC 并填上地址。

## 让 Agent 操作桌面 {#agent-desktop}

在 Agent 要操作的机器上安装 `agent-desktop`，把 skill 装在 OpenVaala 能为该对话[找到它](../configuration/extensions.md#skill)的位置。

```bash
npm install -g agent-desktop
npx skills add https://github.com/vercel-labs/agent-desktop --skill agent-desktop
agent-desktop status
```

用实际执行命令的用户，在要操作的图形会话里运行 `agent-desktop status` 检查，并确保 `agent-desktop` 在该用户的 `PATH` 里。

用桌面服务连接 Linux 时，如果命令行没有桌面环境变量，先在要操作的机器上加载它们。这一步和启动应用或运行 `agent-desktop` 要在同一个 Bash 里：

```bash
desktop_env=$(~/.local/bin/openvaala-envd envd desktop env) && eval "$desktop_env" && agent-desktop list-displays
```

Agent 每次执行命令都会新开一个 Bash，所以每条 `agent-desktop` 命令前都要带上这段设置。如果 `openvaala-envd` 装在别处，请换成实际路径。如果用的是 App 自己的本机桌面，改用 `openvaala-app desktop env`，需要时填 App 可执行文件的路径。用 VNC 时，在 VNC 服务共享的桌面会话里启动应用。

## 按 Agent 开关 {#per-agent}

Executor 的 `desktop` 只告诉面板去哪里找屏幕，不决定哪个 Agent 能操作。[Agent 定义](../configuration/agents.md)里的 `skills` 列出要给这个 Agent 看的 skill。不列 `agent-desktop`，它就看不到这项能力。

```yaml
# agents/coder.yaml：列出的才可用，没有 agent-desktop
skills:
  - agent-browser
  - pdf
# agents/operator.yaml：省略 skills，装了的全都可用
```

- 这只是隐藏 skill，不是限制权限。有 `bash` 的 Agent 知道命令的话，仍然能运行 `agent-desktop`。
- 默认所有已安装的 skill 都可用。要关掉一个，就得把其他要用的 skill 都列出来。
- `claude-code` 这类外部 Agent 自己查找 skill，不一定遵循这份列表。
