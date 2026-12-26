#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 1 || -z "$1" ]]; then
  printf '用法: bash script/desktop-notices.sh DIR\n' >&2
  exit 1
fi

# 1. 准备打包目录，从仓库解析发布矩阵实际使用的桌面依赖。
mkdir -p -- "$1"
output_dir=$(cd -- "$1" && pwd)
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
staging=$(mktemp -d)
trap 'rm -rf -- "$staging"' EXIT
bundle=openvaala-desktop-notices
mkdir -- "$staging/$bundle"

desktop_module=github.com/VaalaCat/go-desktop
module_format='{{with .Module}}{{.Path}}{{"\t"}}{{.Dir}}{{end}}'
{
  for target_os in linux darwin windows; do
    for target_arch in amd64 arm64; do
      export CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch"
      desktop_imports=$(go list -mod=readonly -f '{{range .Imports}}{{println .}}{{end}}' ./... |
        awk -v module="$desktop_module" '$0 == module || index($0, module "/") == 1' | LC_ALL=C sort -u)
      if [[ -n "$desktop_imports" ]]; then
        xargs go list -mod=readonly -deps -f "$module_format" <<< "$desktop_imports"
      fi
    done
  done
  CGO_ENABLED=0 GOOS=js GOARCH=wasm go list -mod=readonly -deps \
    -f "$module_format" "$desktop_module/cmd/go-desktop-browser"
} > "$staging/modules"
LC_ALL=C sort -u -o "$staging/modules" "$staging/modules"

# copy_notice 按模块相对路径收集必需文件。
copy_notice() {
  # 1. 校验文件存在并保留原目录层级。
  local module=$1 path=$2
  if [[ ! -s "$module_dir/$path" ]]; then
    printf '缺少桌面许可证或声明: %s/%s（模块目录: %s）\n' "$module" "$path" "$module_dir" >&2
    return 1
  fi
  local destination="$staging/$bundle/$module/$path"
  mkdir -p -- "$(dirname -- "$destination")"
  cp -f -- "$module_dir/$path" "$destination"
}

# 2. 收集模块级许可和声明，以及内嵌源码的独立许可。
while IFS=$'\t' read -r module module_dir; do
  [[ -n "$module" ]] || continue
  if [[ -z "$module_dir" ]]; then
    printf '找不到桌面依赖的模块目录: %s\n' "$module" >&2
    exit 1
  fi
  has_license=false
  for notice in "$module_dir"/{LICENSE*,COPYING*,NOTICE*,PATENTS*}; do
    [[ -f "$notice" ]] || continue
    name=${notice##*/}
    case "$name" in LICENSE*|COPYING*) has_license=true ;; esac
    copy_notice "$module" "$name"
  done
  if ! "$has_license"; then
    printf '缺少桌面许可证: %s（模块目录: %s）\n' "$module" "$module_dir" >&2
    exit 1
  fi
  case "$module" in
    "$desktop_module")
      copy_notice "$module" NOTICE
      copy_notice "$module" THIRD_PARTY_NOTICES.md
      copy_notice "$module" backend/wayland/portal/internal/pipewire/LICENSE
      ;;
    "$desktop_module/codec/h264/hwcodec")
      copy_notice "$module" internal/mfapi/LICENSE
      copy_notice "$module" internal/mfapi/NOTICE
      copy_notice "$module" internal/vaengine/LICENSE
      ;;
    github.com/klauspost/compress)
      copy_notice "$module" s2/LICENSE
      ;;
  esac
done < "$staging/modules"

# 3. 只在所有声明收集完成后生成发行包。
tar -czf "$output_dir/$bundle.tar.gz" -C "$staging" "$bundle"
printf '%s\n' "$output_dir/$bundle.tar.gz"
