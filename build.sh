#!/usr/bin/env bash
# 产出三个目标平台的静态二进制 + 校验和
#   Windows x64   —— 本机双击就能跑
#   Linux x64     —— 服务器
#   Linux ARMv7   —— IPQ4019 / OpenWrt（GOARM=7，静态链接，不依赖 musl/glibc）
set -euo pipefail
cd "$(dirname "$0")"

VERSION="${VERSION:-1.1.0}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)"
BUILD_AT="$(date +%Y-%m-%dT%H:%M:%S%z)"

# 注意：-ldflags 的值必须整体作为一个参数，所以用数组而不是字符串
BUILD_FLAGS=(
	-trimpath
	-buildvcs=false
	-ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildAt=${BUILD_AT}"
)

mkdir -p dist
export CGO_ENABLED=0

build() {
	local goos="$1" goarch="$2" goarm="$3" out="$4"
	echo "==> ${goos}/${goarch}${goarm:+ arm=v$goarm}"
	if [ -n "$goarm" ]; then
		GOOS="$goos" GOARCH="$goarch" GOARM="$goarm" go build "${BUILD_FLAGS[@]}" -o "dist/$out" .
	else
		GOOS="$goos" GOARCH="$goarch" go build "${BUILD_FLAGS[@]}" -o "dist/$out" .
	fi
}

build windows amd64 "" "gokancal-windows-amd64.exe"
build linux   amd64 "" "gokancal-linux-amd64"
build linux   arm   7  "gokancal-linux-armv7"

( cd dist && sha256sum gokancal-windows-amd64.exe gokancal-linux-amd64 gokancal-linux-armv7 > SHA256SUMS )

echo
echo "版本：${VERSION}  提交：${COMMIT}"
printf "%-26s %8s  %s\n" "文件" "大小" "类型"
for f in dist/gokancal-*; do
	[ -f "$f" ] || continue
	sz=$(du -h "$f" | cut -f1)
	desc=""
	command -v file >/dev/null 2>&1 && desc=$(file -b "$f" | cut -c1-58)
	printf "%-26s %8s  %s\n" "$(basename "$f")" "$sz" "$desc"
done
echo
cat dist/SHA256SUMS
