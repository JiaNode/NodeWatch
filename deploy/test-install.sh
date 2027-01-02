#!/bin/sh
# 实际测试在线安装脚本：安装、升级、篡改和新版本启动失败。
# 会在本机安装服务，只能在用完即弃的机器上运行（发布流程会自动运行）。用法：deploy/test-install.sh dist
set -eu
[ "${CI:-}" = true ] || { echo "会改动本机的系统服务，只能在 CI 里运行" >&2; exit 2; }

R=${TEST_ROOT:-} # 仅供模拟环境使用，正常为空
dist=$(cd "$1" && pwd)
work=$(mktemp -d)
base=http://localhost:8090
real_curl=$(command -v curl)

pass() { last=$*; echo "通过：$*"; }
bad() {
	cat "$work/out" >&2
	# 显示在 GitHub 的运行页面上，不登录也能看到
	echo "::error::$* | $(tail -n 8 "$work/out" | tr '\n' ' ')"
	failed=1
	exit 1
}
failed=
trap '[ $? = 0 ] || [ -n "$failed" ] || echo "::error::测试意外中断，最后通过的是：${last:-无}"' EXIT

# 用本地文件代替 GitHub 下载，其余照常
mkdir "$work/bin"
cat >"$work/bin/curl" <<EOF
#!/bin/sh
out= url=
while [ \$# -gt 0 ]; do case \$1 in -o) out=\$2; shift ;; https://*) url=\$1 ;; esac; shift; done
cp "\$(cat "$work/source")/\${url##*/}" "\$out"
EOF
chmod +x "$work/bin/curl"
run() { # 像用户那样用管道执行，不提供终端
	src=$1; shift
	echo "$src" >"$work/source"
	sudo env PATH="$work/bin:$PATH" sh -s -- "$@" <"$src/install.sh" >"$work/out" 2>&1
}
ok() { run "$dist" "$@" || bad "$*"; }
refuse() { if run "$dist" "$@"; then bad "应当拒绝：$*"; fi; grep -q '^错误：' "$work/out" || bad "没有说明原因：$*"; pass "拒绝 $*"; }
api() { "$real_curl" -fsS -b "$work/jar" -c "$work/jar" -H "Origin: $base" -H 'Content-Type: application/json' -H "X-CSRF-Token: ${csrf:-}" "$@"; }
online() { # 最多等 20 秒
	for _ in 1 2 3 4 5 6 7 8 9 10; do
		if api $base/api/v1/nodes | grep -q '"online":true'; then return 0; fi
		sleep 2
	done
	return 1
}
field() { sed -n "s/.*\"$1\":\"\\([^\"]*\\)\".*/\\1/p"; }

refuse agent
refuse agent --server http://status.example.com --code x
refuse agent --server 'https://a.com$(id)' --code x
refuse server
refuse server --public-url http://192.0.2.1 --allow-http
refuse server --public-url https://a.com/path
refuse server --mirror http://mirror.example.com --public-url $base
[ ! -e $R/usr/local/bin/nodewatch-server ] || bad "被拒绝的命令改动了系统"

# 面板
ok server --public-url $base
sudo grep -qx "NODEWATCH_PUBLIC_URL=$base" $R/etc/nodewatch/server.env || bad "没有写入面板地址"
password=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
echo "$password" | sudo runuser -u nodewatch-server -- $R/usr/local/bin/nodewatch-server set-password -data $R/var/lib/nodewatch-server >/dev/null
sudo systemctl enable --now nodewatch-server
sleep 2
csrf=$(api -d "{\"username\":\"admin\",\"password\":\"$password\"}" $base/api/v1/login | field csrf_token)
[ -n "$csrf" ] || bad "面板无法登录"
pass "安装面板"

# 节点
code=$(api -d '{"name":"ci"}' $base/api/v1/enroll-codes | field code)
ok agent --server $base --code "$code"
online || bad "节点没有上线"
sudo cat $R/var/lib/nodewatch-agent/agent.json >"$work/cred"
pass "安装节点并上线"
sleep 4
api $base/api/v1/nodes | grep -q '"disk_read_total":[0-9]' || bad "没有读到磁盘读写数据"
pass "在 systemd 限制下读取磁盘读写"
refuse agent --server $base --code "$code"
if run "$dist" agent --re-enroll --server $base --code "$code"; then bad "注册码被重复使用"; fi
sudo cat $R/var/lib/nodewatch-agent/agent.json | cmp -s - "$work/cred" || bad "重新注册失败后没有保留原凭证"
sleep 1
sudo systemctl is-active --quiet nodewatch-agent || bad "重新注册失败后节点没有运行"
pass "重新注册失败时保留原凭证"

# 升级
env_before=$(sudo cat $R/etc/nodewatch/server.env)
for role in server agent; do
	ok $role
	grep -q "服务正在运行" "$work/out" || bad "升级 $role"
	pass "升级 $role"
done
[ "$env_before" = "$(sudo cat $R/etc/nodewatch/server.env)" ] || bad "升级改动了配置"

# 下载内容被篡改
cp -R "$dist" "$work/tampered"
for f in "$work"/tampered/*-linux-*.tar.gz; do echo x >>"$f"; done
sudo cat $R/usr/local/bin/nodewatch-agent | cksum >"$work/before"
if run "$work/tampered" agent; then bad "接受了被篡改的文件"; fi
grep -q "校验值不一致" "$work/out" || bad "没有提示校验失败"
pass "拒绝被篡改的文件"

# 新版本无法启动时换回
cp -R "$dist" "$work/broken"
for role in server agent; do
	for f in "$work"/broken/nodewatch-$role-linux-*.tar.gz; do
		d=$(mktemp -d)
		tar -xzf "$f" -C "$d"
		printf '#!/bin/sh\nexit 1\n' >"$d/nodewatch-$role"
		tar -C "$d" -czf "$f" .
		sum=$(sha256sum "$f" | awk '{ print $1 }')
		sed "s/^[0-9a-f]\{64\}  ${f##*/}\$/$sum  ${f##*/}/" "$work/broken/install.sh" >"$work/i" && cp "$work/i" "$work/broken/install.sh"
	done
	if run "$work/broken" $role; then bad "没有发现 $role 启动失败"; fi
	grep -q "已换回原来的版本" "$work/out" || bad "没有换回 $role"
	sleep 2
	sudo systemctl is-active --quiet nodewatch-$role || bad "换回后 $role 没有运行"
	pass "$role 新版本启动失败时换回"
done
sudo cat $R/usr/local/bin/nodewatch-agent | cksum | cmp -s - "$work/before" || bad "换回的程序不一致"
online || bad "最后节点不在线"
echo "全部通过"
