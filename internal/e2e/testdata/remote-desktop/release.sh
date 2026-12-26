#!/usr/bin/env bash
# 用发布脚本生成的二进制验收 Docker 和真实 SSH 桌面。
set -euo pipefail
cd "$(dirname "$0")/../../../.."
export GOTOOLCHAIN=${GOTOOLCHAIN:-go1.27.4}
mkdir -p "$HOME/.cache"
OUT=$(mktemp -d "$HOME/.cache/ov-desktop-release.XXXXXX")
version=dev-desktop
cid=
step=
cleanup() {
  status=$?
  if [[ -n $cid ]]; then
    docker logs "$cid" >"$OUT/alpine-serve.log" 2>&1 || true
    docker stop "$cid" >/dev/null 2>&1 || true
  fi
  if (( status != 0 )); then printf '失败：%s；日志：%s\n' "$step" "$OUT" >&2; fi
}
trap cleanup EXIT
printf '日志和发布物：%s\n' "$OUT"

step='构建 Web 界面'
if [[ ! -s www/out/web/index.html ]]; then
  pnpm --dir www install --frozen-lockfile 2>&1 | tee "$OUT/web-install.log"
  pnpm --dir www build 2>&1 | tee "$OUT/web-build.log"
fi

step='构建并检查发布矩阵'
script/build.sh --matrix --skip-frontend --version "$version" --output "$OUT/release" 2>&1 | tee "$OUT/matrix.log"
(
  shopt -s nullglob
  binaries=("$OUT/release/"*)
  [[ ${#binaries[@]} == 12 ]]
  for os in linux darwin windows; do
    for arch in amd64 arm64; do
      for command in openvaala openvaala-envd; do
        bin="$OUT/release/$command-$os-$arch"
        if [[ $os == windows ]]; then bin+=.exe; fi
        [[ -x $bin ]]
        desc=$(file -b "$bin")
        printf '%s: %s\n' "${bin##*/}" "$desc"
        case $os/$arch in
          linux/amd64) [[ $desc == 'ELF 64-bit'*'x86-64'* ]] ;;
          linux/arm64) [[ $desc == 'ELF 64-bit'*'ARM aarch64'* ]] ;;
          darwin/amd64) [[ $desc == 'Mach-O 64-bit'*'x86_64'* && $desc == *executable* ]] ;;
          windows/amd64) [[ $desc == 'PE32+'*'x86-64'* && $desc == *executable* ]] ;;
          windows/arm64) [[ $desc == 'PE32+'* && $desc == *executable* && ( $desc == *Aarch64* || $desc == *ARM64* ) ]] ;;
          darwin/arm64) [[ $desc == 'Mach-O 64-bit'*'arm64'* && $desc == *executable* ]] ;;
        esac
        if [[ $os == linux && $command == openvaala ]]; then
          [[ $desc == *'statically linked'* ]]
          readelf -l "$bin" >"$OUT/$command-$os-$arch.elf"
          if grep -q INTERP "$OUT/$command-$os-$arch.elf"; then exit 1; fi
        fi
      done
    done
  done
) | tee "$OUT/architectures.log"

step='构建本地 Alpine 镜像并检查 serve'
arch=$(go env GOHOSTARCH)
docker_host=$(docker context inspect --format '{{.Endpoints.docker.Host}}')
image=$(DOCKER_HOST="$docker_host" VERSION="$version" KO_DOCKER_REPO=ko.local ko build --local --platform="linux/$arch" --tags="${OUT##*.}" --tag-only ./cmd/openvaala 2>"$OUT/ko.log")
[[ $(docker run --rm "$image" --version | tee "$OUT/alpine-version.log") == "openvaala version $version" ]]
cid=$(docker run --rm -d -p 127.0.0.1::8790 "$image" serve --listen 0.0.0.0:8790)
address=$(docker port "$cid" 8790/tcp)
for ((attempt=0; attempt<100; attempt++)); do
  status=$(curl --silent --max-time 1 -o "$OUT/alpine-web.html" -w '%{http_code}' "http://$address/web/v1/" || true)
  if [[ $status == 200 ]]; then break; fi
  sleep .1
done
[[ $status == 200 ]]
printf 'Alpine /web/v1/：HTTP %s\n' "$status"
docker logs "$cid" >"$OUT/alpine-serve.log" 2>&1
docker stop "$cid" >/dev/null
cid=

step='Debian SSH 安装、注销以及 TigerVNC / x11vnc'
mkdir "$OUT/bin"
for command in openvaala openvaala-envd; do
  ln -s "../release/$command-linux-$arch" "$OUT/bin/$command"
done
OV_DESKTOP_E2E_RELEASE=1 PATH="$OUT/bin:$PATH" bash internal/e2e/testdata/remote-desktop/ssh.sh \
  go test -race -count=1 -v -timeout 10m ./internal/e2e -run 'TestRemoteDesktopServe|TestWorldDesktopPreview' 2>&1 | tee "$OUT/ssh.log"
printf '发布桌面验收通过；日志：%s\n' "$OUT"
