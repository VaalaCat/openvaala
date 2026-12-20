# Install

This page shows the ways to install OpenVaala and what each one includes.

The OpenVaala CLI and runtime server run on Linux and macOS (amd64 and arm64). OpenVaala App also runs on Android and iOS as a client for a runtime server. Windows is not supported.

| | Terminal UI, server, editors, Codex | Web UI | OpenVaala App |
| --- | --- | --- | --- |
| [GitHub Releases](#from-github-releases) | yes | yes | macOS, Linux and Android packages |
| [`go install`](#with-go-install) | yes | yes | desktop binary, not a package |
| [From source](#from-source) | yes | yes | desktop and mobile |

## From GitHub Releases

Each [release](https://github.com/VaalaCat/openvaala/releases) has:

- **The `openvaala` binary** for each platform, with the web UI built in. Download the one for your system, make it executable and put it on your `PATH`:

  ```bash
  chmod +x openvaala-linux-amd64
  sudo mv openvaala-linux-amd64 /usr/local/bin/openvaala
  openvaala --version
  ```

- **OpenVaala App packages** for macOS (a universal `.dmg` for Apple silicon and Intel, macOS 13 or later) and Linux (`.deb` or `.tar.gz`). These packages also contain the full command-line tool. See [OpenVaala App](../guides/desktop.md) for the Linux dependencies and how to run the bundled CLI.

  On Linux, download `install.sh` and `openvaala-<version>-linux-<arch>.tar.gz` for your architecture from the same release and put them in the same directory. Run the script there without `sudo`:

  ```sh
  sh install.sh
  ```

  The script uses the local archive; it does not download it. It installs to `~/.local/openvaala.app` and adds an applications menu entry. To remove the app while keeping settings and data, run `sh install.sh --uninstall`.

- **Android APK:** download `openvaala-<version>-android.apk` and open it on your device to install it. The app requires Android 8.0 or later. Build the iOS app from source.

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

Go 1.27.3 or later is required.

## From source

Building from source gives you the CLI with the web UI, and optionally OpenVaala App.

You need:

- Go 1.27.3 or later, and Git
- Node.js 24 or later and pnpm, for the web UI

The CLI and desktop builds need no C toolchain.

```bash
git clone https://github.com/VaalaCat/openvaala.git
cd openvaala
script/build.sh
```

`script/build.sh` builds the web UI, embeds it, and writes `dist/openvaala-<os>-<arch>` for your platform. Useful options:

- `--matrix` — build for Linux and macOS on amd64 and arm64.
- `--os linux --arch amd64,arm64` — choose targets.
- `--skip-frontend` — skip the web UI build and reuse an existing one (or build without the web UI).
- `--version v0.2.0` — set the version string; by default it is the nearest Git tag.
- `--output DIR` — write somewhere other than `dist/`.

To package OpenVaala App for macOS or Linux:

```bash
script/build-desktop.sh                          # macOS universal, Linux amd64 and arm64
script/build-desktop.sh --platform linux/amd64   # one target
```

The results are in `dist/desktop/`. A macOS `.dmg`, code signing and notarization need a macOS machine and the matching credentials; on other hosts the script still builds the `.app` and skips those steps (`--skip-dmg` and `--skip-notarize` skip them explicitly).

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
