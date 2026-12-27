#!/usr/bin/env bash
set -euo pipefail

# 1. 在仓库根目录设置浏览器 WASM 构建目标。
repo_root=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
cd -- "$repo_root"
export GOOS=js GOARCH=wasm CGO_ENABLED=0
desktop_module=github.com/VaalaCat/go-desktop

# 2. 在临时目录编译并收集同版本的浏览器 SDK。
output_dir="$repo_root/www/src/generated/desktop"
mkdir -p -- "$output_dir"
temp_dir=$(mktemp -d "$output_dir/.build.XXXXXX")
trap 'rm -rf -- "$temp_dir"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
go build -trimpath -o "$temp_dir/desktop.wasm" "$desktop_module/cmd/go-desktop-browser"
desktop_dir=$(go list -m -f '{{.Dir}}' "$desktop_module")
go_root=$(go env GOROOT)
gzip -n -c "$temp_dir/desktop.wasm" > "$temp_dir/go-desktop-browser.wasm.gz"
sdk_files=(go-desktop.d.ts desktop-viewer.js desktop-viewer.d.ts desktop-worker.js input.js input.d.ts)
cp -- "$go_root/lib/wasm/wasm_exec.js" "${sdk_files[@]/#/$desktop_dir/web/}" "$temp_dir/"

# 3. 将生成的 SDK 文件移入输出目录。
mv -f -- "$temp_dir/go-desktop-browser.wasm.gz" "$temp_dir/wasm_exec.js" "${sdk_files[@]/#/$temp_dir/}" "$output_dir/"
