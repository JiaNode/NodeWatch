#!/bin/sh
# 打包各架构的发布文件到 dist/。用法：deploy/release.sh v0.5.0（需要先构建前端）
set -eu

tag=${1:-}
case $tag in
v[0-9]*.[0-9]*.[0-9]*) ;;
*) echo "用法：$0 v主版本.次版本.修订号" >&2; exit 2 ;;
esac
case $tag in *[!A-Za-z0-9.-]*) echo "版本号含有不支持的字符" >&2; exit 2 ;; esac

cd "$(dirname -- "$0")/.."
[ -f web/dist/index.html ] || { echo "请先运行 make web" >&2; exit 1; }
rm -rf dist
mkdir -p dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export CGO_ENABLED=0 COPYFILE_DISABLE=1

# build 角色 系统 架构
build() {
	role=$1 os=$2 arch=$3
	name=nodewatch-$role-$os-$arch
	dir=$work/$name
	mkdir -p "$dir"
	bin=nodewatch-$role
	[ "$os" = windows ] && bin=$bin.exe
	goarch=$arch goarm=
	[ "$arch" = armv7 ] && goarch=arm goarm=7
	GOOS=$os GOARCH=$goarch GOARM=$goarm go build -trimpath \
		-ldflags="-s -w -X nodewatch/internal/version.Version=${tag#v}" -o "$dir/$bin" "./cmd/nodewatch-$role"
	cp LICENSE "$dir/"
	if [ "$os" = linux ]; then
		cp deploy/install.sh "deploy/nodewatch-$role.service" "$dir/"
		if [ "$role" = server ]; then
			cp deploy/server.env deploy/nodewatch-geoip.service deploy/nodewatch-geoip.timer "$dir/"
		else
			cp deploy/nodewatch-agent-nvidia.conf "$dir/"
		fi
	fi
	if [ "$os" = windows ]; then
		(cd "$dir" && zip -q -X "$OLDPWD/dist/$name.zip" ./*)
	else
		tar -C "$dir" -czf "dist/$name.tar.gz" .
	fi
	echo "$name"
}

for arch in amd64 arm64; do build server linux $arch; done
for arch in amd64 arm64 armv7 386; do build agent linux $arch; done
build agent windows amd64
for arch in amd64 arm64; do build agent darwin $arch; done

sum() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
(cd dist && sum ./*.tar.gz ./*.zip | sed 's#\./##') >"$work/sums"

# 把版本和校验值写进安装脚本：脚本可信，下载的程序就可信，即使程序经由镜像下载。
awk -v tag="$tag" -v sums="$work/sums" '
	$0 == "@CHECKSUMS@" { while ((getline line < sums) > 0) if (line ~ /linux/) print line; next }
	{ gsub(/@TAG@/, tag); print }
' deploy/online-install.sh >dist/install.sh
if grep -q '@TAG@\|@CHECKSUMS@' dist/install.sh; then echo "安装脚本模板没有替换完整" >&2; exit 1; fi
sh -n dist/install.sh
(cd dist && sum install.sh) >>"$work/sums"
cp "$work/sums" dist/SHA256SUMS
echo "已生成 dist/（${tag}）"
