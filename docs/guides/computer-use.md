# Computer use

Open **Desktop** in a conversation in the [web UI](web.md) or [OpenVaala App](desktop.md) to watch the screen, click, and type. Install `agent-desktop` if you want the Agent to use the same screen. The Agent can work with the panel closed.

## Connect the Desktop panel {#desktop-panel}

Choose **Desktop** from the tab bar’s **+** menu (or the workspace tab drawer on a phone). If there are several machines, choose one there without changing the conversation’s default executor. On Android, this entry is available only when connected to a remote runtime server.

1. **Local**: Choose `local`. A runtime server started by the App has a desktop host built in. If you started the server with the CLI, [install `openvaala-envd` separately](../getting-started/install.md#desktop-host) on the machine running `openvaala`. Leave the VNC address blank.
2. **SSH**: Add and select an [SSH executor](../configuration/executors.md#ssh-executors). Sign in to the target machine as the configured SSH user and install `openvaala-envd` in that user’s `~/.local/bin` or on their `PATH`. You don’t need `openvaala` or the App on the SSH machine. To share an existing desktop, use an account that can access that session.
3. **VNC**: Follow the steps below if you already use VNC or the machine cannot run `openvaala-envd`. **If you set a VNC address, OpenVaala only connects to VNC.** It won’t fall back to the desktop host if VNC fails.

Windows desktop capture is limited to the local executor in a signed-in graphical session. Capturing a Windows desktop through an SSH executor is not supported. Windows builds have been verified by cross-compilation only, not on a Windows machine.

`openvaala-envd` cannot run on Alpine. Use VNC or host the desktop on another machine.

### Linux without a logged-in desktop {#virtual-desktop}

Install [Xvfb, XFCE, XFCE Terminal and `dbus-x11`](#desktop-install), then open the panel. If there’s no desktop session to share, OpenVaala starts a virtual desktop under the account running the desktop host. Have the Agent [load the desktop settings](#agent-desktop) before launching apps so their windows appear in the same **Desktop** panel.

Closing the panel doesn’t sign you out. To end the virtual desktop, save your work and choose **Log Out** from the XFCE menu. The next connection opens a fresh desktop. Under the usual settings, signing out of SSH leaves the virtual desktop running. As described in the [systemd documentation](https://www.freedesktop.org/software/systemd/man/latest/logind.conf.html#KillUserProcesses=), if your administrator sets `KillUserProcesses=yes`, the virtual desktop started by those SSH sessions ends when you sign out of all of them. The next connection starts a new one.

### Start and configure VNC

- **Linux**: Prefer **TigerVNC**. For a separate graphical session, install TigerVNC, set a password with `vncpasswd`, then run `vncserver :1 -localhost yes -SecurityTypes VncAuth` as your desktop user (on some distributions the command is `tigervncserver`). Display `:1` normally listens on port `5901`. Run the apps you want to see or control in that session. To share an existing X11 desktop, you can also set a password with `x11vnc -storepasswd` and run `x11vnc -display "$DISPLAY" -localhost -usepw -forever` in that session (port `5900` by default).
- **macOS**: In **System Settings → General → Sharing**, turn on **Screen Sharing**. In its settings, enable **VNC viewers may control screen with password** and set a password. Use port `5900` unless you have configured another port. Restrict access to the VNC port if the built-in server does not let you bind to loopback.

In **Settings → Executors**, edit the VNC address and password for `local` or the SSH executor. Alternatively, edit these files under `~/.config/openvaala/` on the machine running `openvaala`:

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

`vnc_address` is the `host:port` as seen **from the executor's machine**, not from your browser. Prefer a VNC server listening only on loopback, such as `127.0.0.1:5901`. For SSH executors, OpenVaala reaches that address through SSH.

> [!WARNING]
> The password is stored in plain text. Replace the example with your own password. **Quote an all-digit `vnc_password` in YAML** (for example, `"12345678"`). An unquoted numeric password in `config.yaml` prevents the entire configuration from loading.

Older VNC servers such as x11vnc can’t receive Chinese clipboard text. The panel reports the failure; if the server rejects the text after the paste, you may see the old clipboard contents instead. Switch to TigerVNC, or clear the VNC address and use the desktop host directly.

## Install buttons and manual setup {#desktop-install}

**Install desktop host** and **Install desktop environment** open a terminal on the selected executor and fill in the command. Read it, then press Enter to run it. When installation finishes, try the Desktop panel again.

If there’s no button, sign in to the desktop machine in a local terminal or over SSH. [Install `openvaala-envd` manually](../getting-started/install.md#desktop-host). If the desktop environment is missing, run the command for your distribution (requires `sudo` access):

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

On other distributions, use your package manager to install the equivalent packages.

## Troubleshooting {#desktop-troubleshooting}

`{name}` stands for the executor name shown in the panel.

- **The desktop host is not installed on {name}.** Choose **Install desktop host**, or install it manually and check that the account running the host can find `openvaala-envd`.
- **No desktop environment is installed on {name}.** Linux couldn’t find a desktop it can use. Sign in to a graphical session or choose **Install desktop environment** to set up a virtual desktop.
- **Screen sharing is not allowed on {name}.** When you open a local macOS desktop, OpenVaala asks macOS for any missing **Screen Recording** and **Accessibility** permissions. macOS decides whether to show a prompt and won’t ask again if you previously denied screen recording. If no prompt appears, enable the missing permissions in **System Settings → Privacy & Security**. If you launched `openvaala` from a terminal, grant the permissions to that terminal app. Retry after granting access; if it still fails, restart OpenVaala. When connecting to another Mac over SSH, the prompts may not appear. Grant the permissions on that Mac, or connect over VNC using macOS Screen Sharing instead.
- **The VNC password for {name} was rejected.** Check the VNC password in the executor’s settings and retry.
- **The desktop host on {name} is a different version.** Update OpenVaala and `openvaala-envd` on the desktop machine to the same version and retry.
- **Cannot connect to the desktop on {name}.** Check that the machine is on and reachable, then check the SSH address and login or the VNC server and port.
- **Lost the connection to the desktop on {name}.** Once the machine and network are reachable again, choose **Reconnect**.
- **{name} cannot open a desktop.** Choose a local or SSH executor that supports desktop access. If the machine can’t run the desktop host, start a VNC server and set its address.

## Let the Agent use the desktop {#agent-desktop}

Install `agent-desktop` on the machine the Agent will operate. Install the skill where OpenVaala can [find it](../configuration/extensions.md#skills) for that conversation.

```bash
npm install -g agent-desktop
npx skills add https://github.com/vercel-labs/agent-desktop --skill agent-desktop
agent-desktop status
```

Run `agent-desktop status` as the user who will run the command, in the graphical session you want to control. Keep `agent-desktop` on that user's `PATH`.

When using the desktop host on Linux, load its desktop settings if the shell doesn’t already have them. Run the setup on the desktop machine, in the same Bash shell that will start the app or run `agent-desktop`:

```bash
desktop_env=$(~/.local/bin/openvaala-envd envd desktop env) && eval "$desktop_env" && agent-desktop list-displays
```

The Agent starts a new Bash shell for each command, so include the setup before every `agent-desktop` command. If you installed `openvaala-envd` elsewhere, replace the path. For the App’s own local desktop, use `openvaala-app desktop env` instead (use the App executable’s path if needed). For VNC, launch apps in the desktop session shared by the VNC server.

## Choose which Agents see the skill {#per-agent}

The executor's `desktop` setting tells the panel where to find the screen. It does not decide which Agents can operate it. In an [Agent definition](../configuration/agents.md), use `skills` to list the skills to show that Agent. If you leave `agent-desktop` out of the list, the Agent will not see it.

```yaml
# agents/coder.yaml: only the listed skills are available; no agent-desktop
skills:
  - agent-browser
  - pdf
# agents/operator.yaml: omit skills to make all installed skills available
```

- Hiding the skill is not an access restriction. An Agent with `bash` can still run `agent-desktop` if it knows the command.
- All installed skills are available by default. To hide one, explicitly list the other skills you want the Agent to use.
- External Agents such as `claude-code` discover skills on their own and may not honor this list.
