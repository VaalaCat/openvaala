# OpenVaala App {#desktop}

OpenVaala App runs on macOS, Linux, Windows, Android and iOS. This guide covers the desktop interfaces and how to connect from mobile. See [Install](../getting-started/install.md) for packages and local builds.

On macOS, Linux and Windows, the app includes the complete command-line tool and two interfaces:

- **Native** (default) — an interface drawn by OpenVaala itself, with a few extras such as a built-in terminal.
- **WebView** — the [web UI](web.md) in a native window, available with `--webview`.

![The native desktop interface](../images/desktop-native.png)

## Open it

On a desktop, launch **OpenVaala** from your applications menu, or from a terminal:

```bash
openvaala                  # native interface (same as openvaala app)
openvaala app --webview     # WebView window (same as openvaala --webview)
```

Here `openvaala` is the desktop app's own executable (see [Use the CLI from the desktop app](#use-the-cli-from-the-desktop-app)). Each interface runs at most one window; launching the same one again brings the existing window to the front. You can have a native window and a WebView window open at the same time.

A binary installed with [`go install`](../getting-started/install.md#with-go-install) is named `openvaala-app`, so it does not replace a command-line `openvaala`. With `$(go env GOPATH)/bin` on your `PATH`:

```bash
openvaala-app                  # native interface
openvaala-app app --webview     # WebView window
```

If no model provider is configured yet, add one in **Settings → Model providers**. The native interface offers an **Add a model provider** button on its empty screen.

## How it relates to the runtime server

By default, both desktop interfaces use the local runtime server, starting it if needed, so they share all conversations with the terminal UI, the web UI in your browser, your editor and Codex:

<!-- scene: shared-progress | Every client streams the same conversation -->
```text
            runtime server
       ┌─ one conversation ─┐
       │  messages, tools,  │
       │  queue, subagents  │
       └──┬───────┬──────┬──┘
          ▼       ▼      ▼
      terminal  browser  desktop
      (each shows the same turn
       as it streams)
```

A runtime server started by the desktop app keeps running after you close the window, until you run `openvaala serve stop`.

A runtime server started by the desktop App has a desktop host built in. If the App connects to a server started by the standalone `openvaala` CLI, [install `openvaala-envd` separately](../getting-started/install.md#desktop-host) on the server or configure VNC for the executor. Installing the App on the viewing device doesn’t install the host on the remote machine.

The desktop panel warns if the separately installed `openvaala-envd` reports a release older than v0.11.6. It does not need to match the server’s version.

Closing a window does not stop anything you have sent: running turns continue and may keep using your model provider's quota. Terminals opened in the native interface's terminal panel keep running too, and come back in the terminal panel the next time you start the app.

On the target machine, enable **Settings → World → Remote access**, then save and restart. Scan the QR code on another device or run `openvaala app --url '<remote access link>'` on a desktop. World links always open in the native interface, even with `--webview`. The app saves the connection and token in the server list.

## Native and WebView

On desktop, both interfaces offer conversations, subagents, the context, turns, RPC and debug panels, queued input, and provider settings. The native interface adds:

- a terminal panel,
- a command palette (Ctrl+K, or Cmd+K on macOS),
- exporting a conversation as Markdown,
- a system notification when a turn finishes,
- image paste, an image file picker, and composer shortcuts (Ctrl/Cmd+Enter queues a message; Esc on an empty composer stops a running turn; Up recalls earlier messages).

![The OpenVaala desktop app showing a conversation in the WebView interface](../images/desktop-webview.png)

Unsent drafts and interface preferences are not shared between the two. The native interface asks before quitting with unsent drafts or unsaved settings. In the WebView, drafts are lost when the window closes or reloads.

Both interfaces can switch between English and Chinese and between light and dark themes in their settings. The native interface starts in Chinese; change **Language** under general settings.

## Desktop and browser panels

Open a terminal or browser from the workspace tab bar’s **+** menu (the workspace tab drawer on a phone). If several machines allowed in the conversation support the action, pick one first; if there is only one, it opens directly.

In the MyGo native interface, **Desktop** appears in the tab bar **+** menu or tab drawer whenever any executor has a desktop available; if several do, choose one from the submenu without changing the conversation’s work location. On Android, this entry is available only when connected to a remote runtime server, not the app's built-in local server. You can watch the screen, click, drag, scroll, type and send key combinations. Clipboard sync and resolution changes depend on the desktop source. See [local, SSH, and VNC setup](computer-use.md#desktop-panel) and [troubleshooting](computer-use.md#desktop-troubleshooting).

With one web page, use **+** beside the address bar; multiple pages show a tab row above the toolbar. A narrow panel uses a number button instead; on a phone it opens a bottom drawer. As space runs out, **Window size**, **Quality and frame rate**, and **Read-only** move into **⋯**, where you can also switch or end remote sessions.

New remote desktop tabs open in **Read-only** mode in both the native and web interfaces. Turn it off in the toolbar to take control. The tab keeps your choice when you switch away or reconnect; closing it and opening a new one starts in read-only mode again. The native toolbar keeps the **Read-only** button in narrow panels and on touch screens. Turn on **Read-only** manually in the browser panel. Use the toolbar’s eye button to turn it off. Read-only mode does not stop the Agent from working. In WebView, see [Web UI](web.md).

In both interfaces, remote desktops start at **16-bit** color if you haven't chosen a color depth. Use **View** to change it. A tab keeps its choice when you switch away or reconnect, and new tabs start with your last choice. Hosts that don't offer color depth controls, including VNC, continue to use 32-bit color and don't show the color depth menu.

## Platform notes

### macOS

- macOS 13 or later. The app is a universal build for Apple silicon and Intel.
- The WebView interface uses the system WebKit, so nothing else is needed.
- Release packages are not signed with an Apple Developer ID or notarized.

### Linux

- amd64 and arm64.
- The native interface needs GTK 4.14 or later: `libgtk-4-1` on Debian and Ubuntu, or `gtk4` on Fedora and Arch Linux.
- The WebView interface also needs WebKitGTK 6.0: `libwebkitgtk-6.0-4` on Debian and Ubuntu, `webkitgtk6.0` on Fedora, `webkitgtk-6.0` on Arch Linux, or `libwebkitgtk-6_0-4` on openSUSE. If it is missing, omit `--webview` to open the native interface.

### Windows

- Windows 10 version 1809 or later, or Windows 11, on x64 or ARM64. Run `openvaala-setup-<version>-<arch>.exe` from [Releases](https://github.com/VaalaCat/openvaala/releases).
- Only `--webview` mode needs the Microsoft Edge WebView2 Runtime. Windows 11 includes it; if it is missing on Windows 10, [install it from Microsoft](https://developer.microsoft.com/microsoft-edge/webview2/). The native interface does not need it.

### Android and iOS

The mobile app opens the native interface and connects to a runtime server running on another machine. See [Mobile App](../getting-started/install.md#mobile-app) for local builds.

## Use the CLI from the desktop app

The desktop package contains every `openvaala` command — `tui`, `serve`, `web`, `acp`, `codex` and the rest — but it does not put itself on your `PATH` or replace an `openvaala` you installed separately. The `openvaala-app` binary from `go install` is already on your `PATH` when `$(go env GOPATH)/bin` is. To use the package's CLI, run the executable inside the app:

```bash
# macOS
/Applications/OpenVaala.app/Contents/MacOS/OpenVaala tui
```

On Windows, run `OpenVaala.exe` from its installation directory, for example `./OpenVaala.exe app --webview` in PowerShell. For terminal commands such as `tui` and `serve`, you can also download the standalone `openvaala-windows-<arch>.exe`.

If you also have a separately installed `openvaala` of a different version, clients warn when the running runtime server was started by the other executable. Run `openvaala serve stop` and let the one you want start it again.
