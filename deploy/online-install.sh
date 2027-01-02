#!/bin/sh
# NodeWatch @TAG@ 在线安装和升级（Linux + systemd）。
#
#   安装节点：curl -fsSL https://github.com/JiaNode/NodeWatch/releases/latest/download/install.sh | sudo sh -s -- agent --server 面板地址 --code 注册码
#   安装面板：…同上… | sudo sh -s -- server --public-url https://status.example.com
#   升级：    …同上… | sudo sh -s -- agent（或 server）
#
# 由 deploy/release.sh 从 deploy/online-install.sh 生成。全部内容放在 main 里，下载中断时不会执行一半。
set -eu

main() {
	tag=@TAG@
	checksums='
@CHECKSUMS@
'
	role=${1:-}
	case $role in server | agent) shift ;; -h | --help) usage; exit 0 ;; *) usage >&2; exit 2 ;; esac
	server='' code='' public_url='' mirror='' allow_http='' reenroll=''
	while [ $# -gt 0 ]; do
		case $1 in
		--allow-http) allow_http=1; shift; continue ;;
		--re-enroll) reenroll=1; shift; continue ;;
		-h | --help) usage; exit 0 ;;
		--server | --code | --public-url | --mirror) [ $# -ge 2 ] || die "$1 缺少内容" ;;
		*) die "不认识的参数：$1" ;;
		esac
		case $1 in
		--server) server=${2%/} ;;
		--code) code=$2 ;;
		--public-url) public_url=${2%/} ;;
		--mirror) mirror=${2%/} ;;
		esac
		shift 2
	done

	# ---- 先检查全部条件，再改动系统 ----
	[ "$(uname -s)" = Linux ] || die "只支持 Linux；其他系统请下载对应的程序手动运行"
	[ "$(id -u)" -eq 0 ] || die "需要 root 权限，请用 sudo 运行"
	[ -d /run/systemd/system ] || die "没有检测到 systemd，请下载程序手动运行"
	for c in systemctl runuser tar sha256sum install useradd; do
		command -v $c >/dev/null 2>&1 || die "缺少命令 $c"
	done
	case $mirror in '' | https://*) ;; *) die "--mirror 必须以 https:// 开头" ;; esac

	name=nodewatch-$role
	data=/var/lib/$name
	binary=/usr/local/bin/$name
	unit=/etc/systemd/system/$name.service
	env_file=/etc/nodewatch/server.env
	fresh=1
	if [ "$role" = agent ]; then
		[ -z "$public_url" ] || die "--public-url 只用于安装面板"
		[ ! -e "$data/agent.json" ] || fresh=
		if [ -n "$fresh$reenroll" ]; then
			[ -n "$server" ] && [ -n "$code" ] || die "需要 --server 和 --code，请在面板点“添加节点”获取完整命令"
			check_url "$server"
		elif [ -n "$server$code" ]; then
			die "本机已经注册过。只想升级：去掉 --server 和 --code；要用新的注册码重新注册：加上 --re-enroll"
		fi
	else
		[ -z "$server$code$reenroll" ] || die "--server、--code 和 --re-enroll 只用于安装节点"
		[ ! -e "$data/nodewatch.db" ] || fresh=
		if [ -z "$fresh" ]; then
			[ -z "$public_url$allow_http" ] || die "面板已经安装。升级时去掉 --public-url 和 --allow-http；修改地址请编辑 $env_file"
		elif [ -n "$public_url" ]; then
			check_url "$public_url"
		elif [ ! -e $env_file ]; then
			die "首次安装面板需要 --public-url，例如 --public-url https://status.example.com"
		fi
	fi

	arch=$(uname -m)
	case $arch in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	armv7* | armv8l) arch=armv7 ;;
	i?86) arch=386 ;;
	*) die "不支持的处理器架构：$arch" ;;
	esac
	# 64 位内核配 32 位系统时，以系统为准
	if [ "$(getconf LONG_BIT 2>/dev/null || echo 64)" = 32 ]; then
		case $arch in amd64) arch=386 ;; arm64) arch=armv7 ;; esac
	fi
	file=$name-linux-$arch.tar.gz
	want=$(printf '%s\n' "$checksums" | awk -v f="$file" '$2 == f { print $1 }')
	[ -n "$want" ] || die "没有提供 $name 的 $arch 版本"

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	say "下载 $name ${tag}（${arch}）…"
	download "${mirror:+$mirror/}https://github.com/JiaNode/NodeWatch/releases/download/$tag/$file" "$tmp/$file" || die "下载失败，系统没有改动。可以用 --mirror 指定 GitHub 下载代理"
	got=$(sha256sum "$tmp/$file" | awk '{ print $1 }')
	[ "$got" = "$want" ] || die "校验值不一致，文件可能损坏或被篡改，已停止。系统没有改动"
	mkdir "$tmp/new"
	tar -xzof "$tmp/$file" -C "$tmp/new"
	# 有些系统的 /tmp 禁止执行程序，所以安装后才运行；这里只确认文件齐全
	[ -f "$tmp/new/$name" ] && [ -f "$tmp/new/install.sh" ] || die "下载的文件不完整，系统没有改动"

	# ---- 开始改动系统 ----
	was_active=
	if systemctl is-active --quiet $name; then was_active=1; fi
	if [ -e $binary ]; then cp -p $binary "$tmp/old"; fi
	if [ -e $unit ]; then cp -p $unit "$tmp/old.service"; fi
	sh "$tmp/new/install.sh" $role "$tmp/new/$name" >"$tmp/log" 2>&1 || {
		cat "$tmp/log" >&2
		rollback
		die "安装失败"
	}

	if [ -z "$fresh$reenroll" ]; then
		if [ -z "$was_active" ]; then
			say "已升级到 ${tag}。服务原本没有运行，需要时执行：systemctl start $name"
		elif running; then
			say "已升级到 ${tag}，服务正在运行。数据和配置没有改动。"
		else
			journalctl -u $name -n 15 --no-pager >&2 || true
			rollback
			die "新版本没有正常启动，已换回原来的版本。上面是它的日志"
		fi
	elif [ "$role" = agent ]; then
		install_agent
	else
		install_server
	fi
}

install_agent() {
	if [ -e $data/agent.json ]; then
		mv $data/agent.json $data/agent.json.old # 注册失败时换回
	fi
	if ! runuser -u $name -- $binary enroll -server="$server" -code="$code" -config=$data/agent.json ${allow_http:+-allow-http}; then
		if [ -e $data/agent.json.old ]; then
			mv $data/agent.json.old $data/agent.json
			if [ -n "$was_active" ]; then systemctl restart $name || true; fi
			die "注册失败，已恢复原来的注册信息"
		fi
		die "注册失败。程序已经装好，请在面板重新生成命令再试"
	fi
	rm -f $data/agent.json.old
	systemctl enable $name >/dev/null 2>&1
	systemctl restart $name
	running || { journalctl -u $name -n 15 --no-pager >&2 || true; die "已注册，但服务没有正常启动，上面是它的日志"; }
	say "安装完成，节点正在上报，可以回到面板查看。"
}

install_server() {
	if [ -n "$public_url" ]; then
		case $public_url in
		http://localhost* | http://127.*) args= ;;
		http://*)
			port=${public_url##*:}
			case $port in *[!0-9]*) port=80 ;; esac
			args="-allow-http -listen :$port"
			;;
		*) args=-trust-proxy ;; # 面板本身不提供 HTTPS，所以前面一定有反向代理
		esac
		cp -p $env_file "$tmp/env"
		sed -e "s#^NODEWATCH_PUBLIC_URL=.*#NODEWATCH_PUBLIC_URL=$public_url#" -e "s#^NODEWATCH_ARGS=.*#NODEWATCH_ARGS=$args#" "$tmp/env" >$env_file
	fi
	if ! (: </dev/tty) 2>/dev/null; then
		say "程序已装好。当前没有终端，请执行下面两条命令设置密码并启动："
		say "  sudo runuser -u $name -- $binary set-password -data $data"
		say "  sudo systemctl enable --now $name"
		return
	fi
	say "设置管理员 admin 的密码："
	tries=3
	until runuser -u $name -- $binary set-password -data $data </dev/tty; do
		tries=$((tries - 1))
		[ $tries -gt 0 ] || die "没有设置密码。程序已装好，可稍后执行：sudo runuser -u $name -- $binary set-password -data ${data}，再执行 sudo systemctl enable --now $name"
	done
	systemctl enable $name >/dev/null 2>&1
	systemctl restart $name
	running || { journalctl -u $name -n 15 --no-pager >&2 || true; die "服务没有正常启动，上面是它的日志。请检查 $env_file"; }
	say "面板已启动：$(sed -n 's/^NODEWATCH_PUBLIC_URL=//p' $env_file)"
	case $public_url in https://*) say "请把 HTTPS 反向代理指向 127.0.0.1:8090，README 里有 Caddy 示例。" ;; esac
}

# running 等几秒再判断：启动后立刻崩溃的服务，刚启动时也会显示正常
running() {
	sleep 4
	systemctl is-active --quiet $name
}

rollback() {
	if [ ! -e "$tmp/old" ]; then return 0; fi
	install -m 0755 "$tmp/old" $binary
	if [ -e "$tmp/old.service" ]; then install -m 0644 "$tmp/old.service" $unit; fi
	systemctl daemon-reload
	if [ -n "$was_active" ]; then systemctl reset-failed $name 2>/dev/null || true; systemctl restart $name || true; fi
}

# 地址会写进配置文件，只接受最简单的形式
check_url() {
	rest=${1#*://}
	case $1 in https://* | http://*) ;; *) die "地址必须以 https:// 开头：$1" ;; esac
	case $rest in '' | *[!A-Za-z0-9.:_-]*) die "地址只能包含域名或 IP 和端口：$1" ;; esac
	case $1 in
	http://localhost* | http://127.*) ;;
	http://*) [ -n "$allow_http" ] || die "拒绝使用明文 HTTP：密码和凭证可能被窃听。确认风险后可加上 --allow-http" ;;
	esac
	if [ "$role" = server ]; then
		case $1 in http://*)
			port=${rest##*:}
			case $port in *[!0-9]*) port=80 ;; esac
			[ "$port" -ge 1024 ] || die "使用 HTTP 时请在地址里写明 1024 以上的端口，例如 http://$rest:8090"
			;;
		esac
	fi
}

download() {
	if command -v curl >/dev/null 2>&1; then
		curl -fL --proto '=https' --proto-redir '=https' --connect-timeout 15 --retry 3 -sS -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -T 30 -O "$2" "$1"
	else
		die "缺少 curl 或 wget"
	fi
}

usage() {
	cat <<'EOF'
用法：
  install.sh agent --server 面板地址 --code 注册码   安装节点
  install.sh server --public-url 面板地址            安装面板
  install.sh agent | server                         升级，保留数据和配置

选项：
  --mirror https://代理地址   经由 GitHub 下载代理下载程序，仍会核对校验值
  --allow-http               允许使用明文 HTTP（不安全）
  --re-enroll                节点已注册时，用新的注册码重新注册
EOF
}

say() { printf '%s\n' "$*"; }
die() { printf '错误：%s\n' "$*" >&2; exit 1; }

main "$@"
