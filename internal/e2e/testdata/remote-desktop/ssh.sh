#!/usr/bin/env bash
# 在独立 Debian 容器中运行真实 SSH 桌面验收。
set -euo pipefail
cd "$(dirname "$0")/../../../.."
export GOTOOLCHAIN=${GOTOOLCHAIN:-go1.27.4}
fixture=$(mktemp -d "$HOME/.cache/ov-ssh-desktop.XXXXXX")
cid=
cleanup() {
  if [[ -n "$cid" ]]; then docker stop "$cid" >/dev/null 2>&1 || true; fi
  rm -rf -- "$fixture"
}
trap cleanup EXIT
chmod 755 "$fixture"
cp "$(command -v openvaala)" "$(command -v openvaala-envd)" "$fixture/"
ssh-keygen -qt ed25519 -N '' -f "$fixture/id"
# 只挂公钥、脚本和 envd，私钥留在宿主。
mkdir "$fixture/remote"
cp "$fixture/id.pub" "$fixture/openvaala-envd" "$fixture/remote/"
cat >"$fixture/remote/curl" <<'STUB'
#!/bin/bash
set -euo pipefail
arch=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
[[ $# == 4 && $1 == -fL && $2 == -o && $3 == "$HOME/.local/bin/openvaala-envd" ]]
[[ $4 =~ ^https://github\.com/VaalaCat/openvaala/releases/(latest/download|download/v[0-9]+\.[0-9]+\.[0-9]+)/openvaala-envd-linux-${arch}$ ]]
printf 'curl fixture: %s\n' "$4" >&2
cp /fixture/openvaala-envd "$3"
STUB
chmod 755 "$fixture/remote/curl"
cid=$(docker run --rm -d -p 127.0.0.1::22 --mount "type=bind,src=$fixture/remote,dst=/fixture,readonly" debian:12 bash -ec '
  export DEBIAN_FRONTEND=noninteractive
  apt-get update
  apt-get install -y --no-install-recommends openssh-server sudo procps
  useradd -m -s /bin/bash test
  install -d -m 700 -o test -g test /home/test/.ssh /home/test/.local /home/test/.local/bin
  install -m 600 -o test -g test /fixture/id.pub /home/test/.ssh/authorized_keys
  printf "#!/bin/sh\nexit 1\n" >/home/test/.local/bin/openvaala
  chmod 755 /home/test/.local/bin/openvaala
  install /fixture/curl /usr/local/bin/curl
  printf "test ALL=(root) NOPASSWD: /usr/bin/apt, /usr/bin/env DEBIAN_FRONTEND=noninteractive apt install -y xvfb xfce4 xfce4-terminal dbus-x11\n" >/etc/sudoers.d/desktop-fixture
  mkdir -p /run/sshd
  exec /usr/sbin/sshd -D -e -o PasswordAuthentication=no -o PermitRootLogin=no
')
port=$(docker port "$cid" 22/tcp | sed 's/^127\.0\.0\.1://')
export OV_DESKTOP_E2E_PORT="$port" OV_DESKTOP_E2E_KEY="$fixture/id" OV_DESKTOP_E2E_CONTAINER="$cid"
export OV_DESKTOP_E2E_BIN="$fixture"
for ((attempt=0; attempt<180; attempt++)); do
  if ssh -F /dev/null -o BatchMode=yes -o ConnectTimeout=1 -o StrictHostKeyChecking=accept-new \
    -o "UserKnownHostsFile=$fixture/known_hosts" -i "$fixture/id" -p "$port" test@127.0.0.1 true 2>/dev/null; then break; fi
  if ! docker inspect "$cid" >/dev/null 2>&1; then exit 1; fi
  sleep 1
done
if (( attempt == 180 )); then docker logs "$cid" >&2; exit 1; fi
# 复用已准备好的测试容器；退出时仍由本脚本清理。
if (( $# )); then
  "$@"
  exit
fi
XGUI=()
"${XGUI[@]}" xvfb-run -a -s '-screen 0 1920x1080x24 -noreset' \
  go test -race -count=1 -v -timeout 10m ./internal/e2e -run 'TestRemoteDesktopServe|TestWorldDesktopPreview'
