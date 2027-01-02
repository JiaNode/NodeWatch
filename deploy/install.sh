#!/bin/sh
# 安装或升级 NodeWatch 的 systemd 服务。
# 用法：sudo ./install.sh server|agent 二进制文件
set -eu

role=${1:-}
binary=${2:-}
case $role in server | agent) ;; *) echo "用法：sudo $0 server|agent 二进制文件" >&2; exit 2 ;; esac
[ -f "$binary" ] || { echo "找不到二进制文件：$binary" >&2; exit 2; }
[ "$(id -u)" -eq 0 ] || { echo "需要 root 权限，请用 sudo 运行" >&2; exit 1; }

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
name=nodewatch-$role

if ! id "$name" >/dev/null 2>&1; then
	useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$name"
fi
install -d -m 0700 -o "$name" -g "$name" "/var/lib/$name"
install -m 0755 "$binary" "/usr/local/bin/$name"
install -m 0644 "$here/$name.service" "/etc/systemd/system/$name.service"
if [ "$role" = server ]; then
	install -m 0644 "$here/nodewatch-geoip.service" "$here/nodewatch-geoip.timer" /etc/systemd/system/
fi
if [ "$role" = server ] && [ ! -e /etc/nodewatch/server.env ]; then
	install -d -m 0755 /etc/nodewatch
	install -m 0640 "$here/server.env" /etc/nodewatch/server.env
fi
if [ "$role" = server ]; then
	chmod 0640 /etc/nodewatch/server.env # 可能含代理密码；由 systemd 以 root 读取。同时收紧旧版本装的文件
fi
systemctl daemon-reload
systemctl try-restart "$name" # 升级时重启；首次安装时不做任何事

echo "已安装 ${name}。"
if [ "$role" = server ] && [ ! -e /var/lib/$name/nodewatch.db ]; then
	cat <<EOF
接下来：
  1. 编辑 /etc/nodewatch/server.env
  2. sudo runuser -u $name -- /usr/local/bin/$name set-password -data /var/lib/$name
  3. sudo systemctl enable --now $name
EOF
elif [ "$role" = agent ] && [ ! -e /var/lib/$name/agent.json ]; then
	cat <<EOF
接下来，在面板中点“添加节点”生成注册码，然后：
  1. sudo runuser -u $name -- /usr/local/bin/$name enroll -server 面板地址 -code 注册码 -config /var/lib/$name/agent.json
  2. sudo systemctl enable --now $name
EOF
fi
