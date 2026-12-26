#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../../../.."
export GOTOOLCHAIN=go1.27.4
# 默认放临时目录，全部通过后删除；失败或指定 OUT 时保留日志和截图。
temp_dir=
if [[ -z "${OUT:-}" ]]; then
    temp_dir=$(mktemp -d "$HOME/.cache/ov-desktop.XXXXXX")
    OUT=$temp_dir
fi
mkdir -p "$OUT"
printf 'logs: %s\n' "$OUT"
CGO_ENABLED=0 go test -c -o "$OUT/desktop.test" ./internal/envd/desktop

smoke() (
    set -euo pipefail
    local image=$1 distro=${1%:*} cid
    cid=$(docker run --rm --init -d --mount "type=bind,src=$OUT/desktop.test,dst=/fixture/desktop.test,readonly" "$image" sleep infinity)
    trap 'docker stop "$cid" >/dev/null' EXIT
    docker exec "$cid" sh -c 'cat /etc/os-release' >"$OUT/$distro.install.log"
    case "$distro" in
        debian|ubuntu)
            install='apt-get update && DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11 && apt install -y x11-xserver-utils x11-utils procps xdotool libglib2.0-bin' ;;
        fedora)
            install='dnf install -y xorg-x11-server-Xvfb @xfce-desktop-environment xfce4-terminal dbus-x11 && dnf install -y /usr/bin/xset /usr/bin/xdpyinfo procps-ng xdotool shadow-utils' ;;
        almalinux)
            install='dnf install -y epel-release && dnf install -y xorg-x11-server-Xvfb @Xfce xfce4-terminal dbus-x11 && dnf install -y /usr/bin/xset /usr/bin/xdpyinfo procps-ng xdotool shadow-utils' ;;
    esac
    printf '%s\n' "$install" >>"$OUT/$distro.install.log"
    docker exec "$cid" bash -c "$install" >>"$OUT/$distro.install.log" 2>&1
    docker exec "$cid" useradd -m ovdesktop
    docker exec "$cid" runuser -u ovdesktop -- env OV_DESKTOP_SMOKE=1 OV_DESKTOP_PNG=/home/ovdesktop/desktop.png /fixture/desktop.test -test.v -test.count=1 -test.timeout=120s -test.run 'Test(DesktopEnvironment|VirtualDesktop|DesktopInstallCommand)' | tee "$OUT/$distro.test.log"
    if grep -q -- '--- SKIP:' "$OUT/$distro.test.log"; then
        exit 1
    fi
    docker cp "$cid:/home/ovdesktop/desktop.png" "$OUT/$distro.desktop.png"
)

pids=()
if (( $# == 0 )); then
    set -- debian:12 ubuntu:24.04 fedora:latest almalinux:9
fi
for image in "$@"; do
    smoke "$image" &
    pids+=("$!")
done
status=0
for pid in "${pids[@]}"; do
    wait "$pid" || status=1
done
if (( status == 0 )) && [[ -n "$temp_dir" ]]; then
    rm -rf -- "$temp_dir"
fi
exit "$status"
