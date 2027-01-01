# Install

This page shows the ways to install OpenVaala and what each one includes.

The OpenVaala CLI and runtime server run on Linux, macOS and Windows (amd64 and arm64). OpenVaala App also runs on Android and iOS as a client for a runtime server.

| | Terminal UI, server, editors, Codex | Web UI | OpenVaala App |
| --- | --- | --- | --- |
| [GitHub Releases](#from-github-releases) | yes | yes | macOS, Linux, Windows and Android packages |
| [`go install`](#with-go-install) | yes | yes | desktop binary, not a package |
| [From source](#from-source) | yes | yes | desktop and mobile |

## Which program to install

- `openvaala` provides the CLI, runtime server, and web UI. It’s all you need if you aren’t sharing a desktop.
- `openvaala-envd` shares the screen and handles keyboard and mouse input on the desktop machine. Install it alongside the CLI to share the runtime server’s own desktop, or on the SSH target to share its desktop without installing all of OpenVaala. You don’t need it for VNC.
- `openvaala-app` opens OpenVaala App. The desktop edition includes the CLI and desktop host. A device that only views a remote desktop doesn’t need `openvaala-envd`.

## From GitHub Releases

Each [release](https://github.com/VaalaCat/openvaala/releases) has:

- **The `openvaala` binary** for each platform, with the web UI built in. On Linux and macOS, make it executable and put it on your `PATH`:

  ```bash
  chmod +x openvaala-linux-amd64
  sudo mv openvaala-linux-amd64 /usr/local/bin/openvaala
  openvaala --version
  ```

  On Windows, download `openvaala-windows-amd64.exe` (x64) or `openvaala-windows-arm64.exe` (ARM64), rename it to `openvaala.exe`, and run `./openvaala.exe --version` in PowerShell from the download directory. Add that directory to `PATH` to run `openvaala` from anywhere.

- **OpenVaala App packages** for macOS (a universal `.dmg` for Apple silicon and Intel, macOS 13 or later) Linux (`.deb` or `.tar.gz`), and Windows (`openvaala-setup-<version>-<arch>.exe`). These packages also contain the full command-line tool. See [OpenVaala App](../guides/desktop.md) for platform dependencies and how to run the bundled CLI.

  On macOS, quit the old version before replacing it. After upgrading, grant Screen Recording and Accessibility permissions again. If OpenVaala previously started at login, remove the old entry in System Settings → General → Login Items and enable login startup again in OpenVaala.

  On Linux, download `install.sh` and `openvaala-<version>-linux-<arch>.tar.gz` for your architecture from the same release and put them in the same directory. Run the script there without `sudo`:

  ```sh
  sh install.sh
  ```

  The script uses the local archive; it does not download it. It installs to `~/.local/openvaala.app` and adds an applications menu entry. To remove the app while keeping settings and data, run `sh install.sh --uninstall`.

- **Android APK:** download `openvaala-<version>-android.apk` and open it on your device to install it. The app requires Android 8.0 or later. Build the iOS app from source.

Download the third-party notices archive, `openvaala-desktop-notices.tar.gz`, under **Assets** on the same release page. Include it when redistributing the installer or container image on its own.

## With go install

If you have Go, this installs the command-line tool into `$(go env GOPATH)/bin`:

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala@latest
```

The same command with `cmd/openvaala-app` installs a separate binary named `openvaala-app`, also into `$(go env GOPATH)/bin`. Running it opens the app window; it also contains the same CLI. This is a desktop binary, not an app bundle or installer. See [Linux dependencies](../guides/desktop.md#linux).

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala-app@latest
openvaala-app                  # native interface
openvaala-app app --webview     # WebView window
```

Published version tags include the built web UI, so `@latest` and an explicit release version of either binary work with the web UI, without Node.js or pnpm. The development branch keeps generated pages out of Git, so `@main` cannot serve the local web UI to a browser or WebView. This does not affect the native interface or a WebView connected to a remote server that provides the web UI. To serve the web UI from a development checkout, build from source as described below. In a checkout of this repository, install the version you have with `go install ./cmd/openvaala` or `go install ./cmd/openvaala-app`.

Go 1.27.4 or later is required.

## Install the desktop host {#desktop-host}

Use `openvaala-envd` v0.11.6 or later. The desktop panel warns if the host reports an older release.

Check the [releases page](https://github.com/VaalaCat/openvaala/releases) for `openvaala-envd` in the same release as `openvaala`. Older releases don’t include it. The Linux and macOS files are `openvaala-envd-linux-amd64`, `openvaala-envd-linux-arm64`, `openvaala-envd-darwin-amd64`, and `openvaala-envd-darwin-arm64`.

On Windows, download `openvaala-envd-windows-amd64.exe` or `openvaala-envd-windows-arm64.exe`, rename it to `openvaala-envd.exe`, and place it beside `openvaala.exe`. The NSIS App already includes the desktop host. Windows desktop capture works with a local or reverse-connected envd executor running in a signed-in graphical session. Capturing a Windows desktop through an SSH executor is not supported. Windows builds have been verified by cross-compilation only, not on a Windows machine.

If the latest release contains the version you need, run this on the desktop machine as the account that will run the desktop host. It needs `curl`, `uname`, `tr`, and `sed`:

```bash
mkdir -p ~/.local/bin && curl -fL -o ~/.local/bin/openvaala-envd "https://github.com/VaalaCat/openvaala/releases/latest/download/openvaala-envd-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')" && chmod +x ~/.local/bin/openvaala-envd
```


This installs the executable as `~/.local/bin/openvaala-envd`. The panel’s **Install desktop host** button uses the matching release tag for a version of the form `vMAJOR.MINOR.PATCH` with three numbers. Other builds use the latest release.

You can also download the file, rename it to `openvaala-envd`, and make it executable. On the CLI server, put it next to `openvaala` or on `PATH`. On an SSH target, put it in the login account’s `~/.local/bin` or on its `PATH`.

Once the latest published Go module includes `cmd/openvaala-envd`, you can also install it with Go. Put the install directory on `PATH`; if you need to match an older release, replace `@latest` with that published version.

```bash
go install github.com/VaalaCat/openvaala/cmd/openvaala-envd@latest
```

If you’re building OpenVaala from source, use `go install ./cmd/openvaala-envd` in the same checkout to install a matching desktop host.

See [Computer use](../guides/computer-use.md#desktop-panel) for opening the panel, setting up a Linux desktop, and troubleshooting.

### Connect another machine

In **Settings → Executors → Add → Connect another machine**, choose an option under **Installation method**. Copy the install command if needed, then run the connection command **on that machine**, as your normal user. Treat the connection link like a password: anyone with it can register as that machine. The first run stores the link in `~/.config/openvaala/envd.yaml` with mode `0600`; subsequent runs can omit the link. Use `--envd-config` for each additional server.

```sh
~/.local/bin/openvaala-envd envd connect '<connection link>'
```

- **Windows:** Paste the PowerShell commands from the settings page. They install and start `%LOCALAPPDATA%\OpenVaala\openvaala-envd.exe` without editing `PATH`.
- **Docker:** Use the `docker run` command from the settings page. Only files and commands inside the container are available. Desktop is not supported.
- **Already have openvaala:** `openvaala envd connect '<connection link>'` works without a separate download. Desktop is not supported. Install openvaala-envd to use it.

To use a VNC server instead of built-in capture, set `desktop.vnc_address` and, if needed, `desktop.vnc_password` in the envd executor’s YAML file on serve. Use an address reachable **from the connected machine**, such as `127.0.0.1:5900` for a VNC server running there. Keep the executor’s desktop permission enabled.

On Linux, **Connect automatically at startup** adds `--install`, which installs and starts a systemd user service. Starting before login also needs `loginctl enable-linger`; if systemd refuses that change, envd prints the command to run manually. To stop and remove the service without deleting the saved link:

```sh
~/.local/bin/openvaala-envd envd connect --uninstall
```

In the desktop app, select a remote server and turn on **Executor → This computer → Allow remote use of this computer**. No separate process is needed. Closing the window keeps the connection running in the system tray, where you can stop remote use. The **Turn on automatically at startup** setting resumes your enabled remote connections in the background after you sign in. No need to open OpenVaala.

## From source

Building from source gives you the CLI with the web UI, and optionally OpenVaala App.

You need:

- Go 1.27.4 or later, and Git
- Node.js 24 or later and pnpm, for the web UI

The CLI and desktop builds need no C toolchain.

```bash
git clone https://github.com/VaalaCat/openvaala.git
cd openvaala
script/build.sh
```

`script/build.sh` builds the web UI, embeds it, and writes `dist/openvaala-<os>-<arch>` and `dist/openvaala-envd-<os>-<arch>` for your platform. Useful options:

- `--matrix` — build for Linux, macOS and Windows on amd64 and arm64.
- `--os linux --arch amd64,arm64` — choose targets.
- `--skip-frontend` — skip the web UI build and reuse an existing one (or build without the web UI).
- `--version v0.2.0` — set the version string; by default it is the nearest Git tag.
- `--output DIR` — write somewhere other than `dist/`.

To package OpenVaala App for macOS, Linux or Windows:

```bash
script/build-desktop.sh                          # macOS universal; Linux and Windows, amd64 and arm64
script/build-desktop.sh --platform windows/amd64,windows/arm64
```

Use `--version v0.11.7` to set the desktop package and runtime versions. By default, the script uses the nearest reachable `release/v*` tag, or `v0.0.0+dev.<short-commit>` if no such tag exists.

The results are in `dist/desktop/`. A macOS `.dmg`, code signing and notarization need a macOS machine and the matching credentials; on other hosts the script still builds the `.app` and skips those steps (`--skip-dmg` and `--skip-notarize` skip them explicitly).

Windows installers require NSIS (`makensis`). On a non-Windows host without it, the script builds `OpenVaala.exe` and skips the installer; `--skip-installer` skips it explicitly. For Windows WebView mode, see [Windows requirements](../guides/desktop.md#windows).

Run either script with `--help` for all options.

### Mobile App

To build OpenVaala App locally for Android, install a JDK, the Android SDK and NDK, and the SDK platform tools. From the repository root, build and install the APK on a device with USB debugging enabled or on a running emulator:

```bash
go run github.com/VaalaCat/mygo/cmd/mygo build -platform android -o dist/mobile
adb install -r dist/mobile/android/openvaala-*.apk
```

For iOS, use the MyGo `ios` or `ios/simulator` build target on a Mac with Xcode. On mobile, connect the app to a runtime server on another machine.

## Next

Continue with the [Quickstart](quickstart.md) to add a model and start your first conversation.
