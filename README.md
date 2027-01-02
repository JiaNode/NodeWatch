# NodeWatch

只读的服务器监控。agent 主动上报指标，面板实时展示；协议中没有任何让节点执行命令的消息；面板能让节点做的只有调整上报间隔，以及对指定地址测量 TCP 连接延迟。

## 目录结构

```
cmd/nodewatch-server   面板（HTTP + WebSocket，内嵌前端）
cmd/nodewatch-agent    被监控机器上的采集端
internal/server        接口、鉴权、告警
internal/store         SQLite 存储
internal/agent         指标采集与延迟检测
internal/protocol      agent 与面板之间的消息
web/                   React 前端
deploy/                systemd 配置、安装和打包脚本
```

## 构建

需要 Go 1.26+ 和 Node 22+。`go.mod` 指定了工具链版本，较旧的 Go（1.21 起）默认会自动下载它。

```bash
make build     # 前端 + 服务端 + 本机 agent，输出到 bin/
make release TAG=v0.5.0   # 打包各架构的发布文件到 dist/
make test      # go vet + go test -race
```

前端构建结果 `web/dist` 不入库，但会内嵌进面板。刚克隆的仓库要先运行一次 `make build`（或 `make web`），之后才能直接用 `go build`、`go test`。

## 快速开始（本机）

1. 构建并启动面板：

   ```bash
   make build
   ./bin/nodewatch-server set-password      # 创建管理员 admin，至少 12 个字符
   ./bin/nodewatch-server run               # 打开 http://localhost:8090
   ```

2. 登录后点“添加节点”得到注册码（10 分钟内有效，只能用一次）。
3. 另开一个终端接入本机：

   ```bash
   ./bin/nodewatch-agent enroll -server http://localhost:8090 -code 注册码
   ./bin/nodewatch-agent run
   ```

## 命令与参数

### nodewatch-server

| 命令 | 作用 |
|---|---|
| `set-password [-data DIR] [-username admin]` | 创建管理员或重置密码；同时注销会话、吊销所有 API Key。非终端时从标准输入读一行 |
| `run` | 启动面板，参数见下表 |
| `disable-2fa [-data DIR] [-username admin]` | 关闭两步验证 |
| `update-geoip [-data DIR]` | 下载 IP 库 |
| `version` | 显示版本 |

| `run` 的参数 | 默认值 | 说明 |
|---|---|---|
| `-data` | `data` | 数据目录 |
| `-listen` | `127.0.0.1:8090` | 监听地址 |
| `-public-url` | `http://localhost:8090` | 浏览器和 agent 访问面板的地址，必须完全一致 |
| `-interval` | `3` | agent 采集间隔，1–60 秒 |
| `-trust-proxy` | 关 | 从 `X-Forwarded-For` 取客户端 IP，仅用于反向代理之后 |
| `-allow-http` | 关 | 允许非本机地址使用明文 HTTP（不安全） |
| `-allow-private-webhook` | 关 | 允许 Webhook 和 Bark 使用 HTTP，并允许它们和邮件服务器使用内网地址 |
| `-allow-private-site` | 关 | 允许网站监测访问内网和本机地址 |

### nodewatch-agent

| 命令 | 参数 |
|---|---|
| `enroll` | `-server URL`、`-code CODE`、`-config FILE`、`-allow-http` |
| `run` | `-config FILE`、`-nic 网卡`、`-gpu`、`-no-probe`、`-allow-private-probe` |
| `nics` | 列出本机网卡、累计流量，以及默认是否统计 |
| `version` | 显示版本 |

`-config` 是凭证文件，默认在用户配置目录下的 `nodewatch/agent.json`。

## 部署（Linux + systemd）

### 一键安装

程序从 [GitHub Releases](https://github.com/JiaNode/NodeWatch/releases/latest) 下载，服务器上不需要 Go 和 Node。

**面板**（会提示设置管理员 `admin` 的密码）：

```bash
curl -fsSL https://github.com/JiaNode/NodeWatch/releases/latest/download/install.sh | sudo sh -s -- server --public-url https://status.example.com
```

地址为 HTTPS 时会自动开启 `-trust-proxy`，还需要自行配置反向代理，见下面的 [HTTPS](#https)。没有域名、只能用 HTTP 时，写成 `--public-url http://服务器IP:8090 --allow-http`，此时面板直接对外监听，密码和数据可能被窃听。

**节点**：在面板点“添加节点”，复制生成的命令到目标服务器运行。

**升级**：在左下角账户菜单的“升级”里复制命令，或者：

```bash
curl -fsSL https://github.com/JiaNode/NodeWatch/releases/latest/download/install.sh | sudo sh -s -- server
```

```bash
curl -fsSL https://github.com/JiaNode/NodeWatch/releases/latest/download/install.sh | sudo sh -s -- agent
```

- 数据和配置会保留。升级面板前建议先备份 `/var/lib/nodewatch-server`。
- 新版本没有正常启动时，会换回原来的程序并显示日志。数据库不会回退。
- 安装脚本里写有每个程序的 SHA-256 校验值，不一致时停止，不改动系统。
- 安装其他版本：把地址中的 `latest/download` 换成 `download/v0.5.0`。
- GitHub 下载慢时，可加 `--mirror https://代理地址` 让程序经由下载代理下载。如果安装脚本本身也从代理下载，代理就能改动脚本，请只用可信的代理。
- 节点要用新的注册码重新注册时，加 `--re-enroll`。

| 系统 | 面板 | agent |
|---|---|---|
| Linux（systemd） | amd64、arm64 | amd64、arm64、armv7、386 |
| Windows | — | amd64，手动运行 |
| macOS | — | amd64、arm64，手动运行 |

### 手动安装

从发布页下载压缩包并解压，里面有程序、`install.sh` 和 systemd 配置；也可以自己编译，再把 `deploy/` 目录和二进制文件传到服务器。下面以后者为例；用压缩包时，把命令中的 `./deploy/install.sh` 换成 `./install.sh`。两个服务都以各自的非 root 用户运行，无任何 Linux capability。

**面板：**

```bash
sudo ./deploy/install.sh server ./nodewatch-server
sudo nano /etc/nodewatch/server.env
sudo runuser -u nodewatch-server -- /usr/local/bin/nodewatch-server set-password -data /var/lib/nodewatch-server
sudo systemctl enable --now nodewatch-server
```

**每台被监控的服务器：**（注册码从面板“添加节点”获取）

```bash
sudo ./deploy/install.sh agent ./nodewatch-agent
sudo runuser -u nodewatch-agent -- /usr/local/bin/nodewatch-agent enroll -server https://status.example.com -code 注册码 -config /var/lib/nodewatch-agent/agent.json
sudo systemctl enable --now nodewatch-agent
```

升级时用新的程序重新运行 `install.sh`，数据和配置会保留。查看日志：`journalctl -u nodewatch-server -f`。

### HTTPS

面板默认只监听 `127.0.0.1`，对外使用时放在 HTTPS 反向代理之后。`server.env` 中设置：

```
NODEWATCH_PUBLIC_URL=https://status.example.com
NODEWATCH_ARGS=-trust-proxy
```

Caddy 示例：

```
status.example.com {
    reverse_proxy 127.0.0.1:8090
}
```

- `-public-url` 必须与浏览器地址完全一致，它用于校验请求来源。
- `-trust-proxy` 只能在面板无法被绕过代理直接访问时开启；经代理访问却不开启时，所有人会共用同一个登录限速额度。
- 非本机地址默认拒绝明文 HTTP。
- 忘记密码时重新运行 `set-password`，旧会话和所有 API Key 都会立即失效。平时可在面板的“安全”页修改密码。

## 密码与登录设备

在“安全”页可以：

- **修改密码**：需要当前密码（启用两步验证时还需验证码）。修改后其他设备会全部注销，当前设备保持登录；怀疑密码泄露时，请同时勾选“吊销所有 API Key”。
- **查看登录设备**：显示浏览器、IP、登录时间和最近使用时间，可以注销单台或其他全部设备。被注销的设备立即无法操作，已打开页面的实时数据约 10 秒后断开。

登录 7 天后过期，需要重新登录。设备名称来自对方自报的 User-Agent，可以伪造，请以 IP 和时间为准。

## 两步验证

登录后点“安全”启用，支持任何 TOTP 验证器。启用时会给出 10 个一次性恢复码，请保存好。

验证器和恢复码都丢失时，在服务器上运行：

```bash
sudo runuser -u nodewatch-server -- /usr/local/bin/nodewatch-server disable-2fa -data /var/lib/nodewatch-server
```

- 15 分钟内，每个来源最多尝试登录 5 次，每个账号最多尝试 30 次验证码。账号被他人恶意锁住时，可以用恢复码登录。
- 两步验证依赖准确的时间，服务器需要开启时间同步（NTP）。
- TOTP 密钥必须能还原才能校验，因此在数据库中是明文。请像保护密码一样保护数据库及其备份。

## 历史图表

点节点进入详情页查看，支持最近 1 小时到 90 天。所选范围开头没有数据时，图表从第一条数据开始显示。

| 精度 | 保留时间 |
|---|---|
| 1 分钟平均 | 7 天 |
| 15 分钟平均 | 90 天 |

保存的是平均值，短暂的峰值会被平滑。每个节点存满后共约 1.9 万行。

## 节点信息与流量

点节点卡片上的“编辑”，可设置分组、排序、地区、标签、备注、价格和计费周期、到期日、月流量上限。备注分两种：普通备注仅自己可见，公开备注会显示在公开状态页。“自动续费”只是记录，不会改动到期日，也不影响到期提醒。

- 流量按 agent 所在机器的网卡计数累计，从首次上报开始算，不含安装前的流量；短暂断线期间的流量会在重连后补算。
- 断线期间如果机器重启过，重启前那段流量无法得知，会少算。
- 计费方式可选上行+下行、仅上行、取较大的一项。数值仅供参考，以服务商账单为准。
- “天”和重置日按面板所在机器的时区计算。需要改时，在 `server.env` 中加入 `TZ=Asia/Shanghai`。
- 重置日超过当月天数时，取当月最后一天。

**校正已用流量**：中途安装，或与服务商的数字对不上时，在“详情 → 流量”中点“校正已用流量”，填入服务商后台现在显示的数值，之后的流量继续累加。校正影响本周期用量、流量提醒和公开状态页，不改动每日流量图；下次重置、修改重置日或计费方式后失效。

**指定统计的网卡**：默认统计所有物理网卡，排除容器、VPN 等虚拟网卡。有内网网卡、只想统计公网流量时，先在节点上查看网卡名：

```bash
nodewatch-agent nics
```

再运行 `sudo systemctl edit nodewatch-agent`，加入下面的内容（多块网卡用逗号分隔），然后执行 `sudo systemctl restart nodewatch-agent`：

```ini
[Service]
Environment=NODEWATCH_NIC=eth0
```

- 不用 systemd 时，用 `run -nic eth0` 指定。这项设置只能在节点上改，面板无法修改。
- 更换网卡后，从更换时开始按新网卡累计，已有的流量不变。需要时可再校正一次。
- 指定的网卡有任何一块不存在时，网速显示为 0，流量停止累计，日志里会列出现有的网卡名。“详情 → 系统”中也有提示。

每日流量在“详情 → 流量”中查看，保留约 400 天。“详情 → 系统”显示内核、虚拟化、交换分区、连接来源 IP、CPU 温度、连接数、进程数等信息。取不到的项目显示为“—”，接口中为 `null`：

| 项目 | Linux | Windows | macOS |
|---|---|---|---|
| CPU 温度 | 有传感器时（虚拟机通常没有） | 无 | 无 |
| TCP / UDP 连接数 | 有，为正在使用的套接字数 | 有 | 无 |
| 进程数 | 有 | 有 | 有 |
| 磁盘读写速度 | 有，为所有物理硬盘之和 | 有 | 有 |

磁盘读写速度和连接数还有历史图表，需要 0.6 或更新的 agent（连接数的历史只需升级面板）。没有数据的图表不会显示。

Linux 上的进程数需要 systemd 配置中的 `ProtectProc=noaccess`。从 0.3 之前的版本升级时，除了替换程序，还要重新安装 `deploy/nodewatch-agent.service` 并执行 `sudo systemctl daemon-reload`，否则进程数为 `null`。

## 地区识别

面板按节点的连接来源 IP 查询本地 IP 库，得到国家/地区。查询不联网，节点 IP 不会发给第三方。在“编辑”中手动填写的地区优先；留空则使用自动识别的结果。

库文件不随程序提供。下载 DB-IP Lite 国家库，并开启每月自动更新：

```bash
sudo systemctl start nodewatch-geoip.service
sudo systemctl enable --now nodewatch-geoip.timer
```

不用 systemd 时运行 `nodewatch-server update-geoip -data 数据目录`。也可以自行把 MMDB 格式的国家库（如 GeoLite2-Country）放到数据目录，命名为 `country.mmdb`；此时不要开启上面的定时更新，否则会被覆盖。面板会在一两分钟内自动载入，无需重启。

- 面板在反向代理之后时必须开启 `-trust-proxy`，否则看到的是代理的 IP。
- 识别的是 IP 的登记地区，可能与机房实际位置不同；节点经代理或内网连接面板时也无法正确识别。这些情况请手动填写。
- DB-IP Lite 以 CC BY 4.0 许可提供，面板会在使用其结果时显示来源链接，请勿移除。

## 显卡

默认不采集。给 agent 加上 `-gpu` 参数后，每 10 秒读取一次型号、使用率、显存和温度，支持多张显卡，不保存历史。

| 显卡 | 读取方式 |
|---|---|
| NVIDIA（Linux、Windows） | 运行驱动自带的 `nvidia-smi` |
| AMD（Linux，amdgpu 驱动） | 读取 `/sys/class/drm` |

`nvidia-smi` 是 agent 唯一会启动的外部程序，路径和参数都写死在 agent 里，面板无法触发或修改。

**NVIDIA**：systemd 配置默认禁止访问设备，需要安装附带的配置，它只放行 NVIDIA 设备：

```bash
sudo install -D -m 0644 deploy/nodewatch-agent-nvidia.conf /etc/systemd/system/nodewatch-agent.service.d/nvidia.conf
sudo systemctl daemon-reload
sudo systemctl restart nodewatch-agent
```

**AMD**：不需要访问设备，用 `sudo systemctl edit nodewatch-agent` 覆盖 `ExecStart`，在末尾加上 `-gpu` 即可，写法见下文“延迟监测”。

同时使用 `-gpu` 和其他参数时，把它们写在同一行 `ExecStart` 中。没有数据时，用 `journalctl -u nodewatch-agent` 查看原因。

## 延迟监测

在侧栏的“延迟监测”中添加目标（域名或 IP，加端口），最多 10 个，可指定由哪些节点检测。每个节点每分钟对每个目标建立 4 次 TCP 连接，记录平均耗时和丢包率。结果在“详情 → 延迟”中查看，保留时间与历史图表相同。

延迟页默认把所有目标画在一张图里，也可以切换为每个目标一张图：

- **粗线**是平滑后的整体走势，取每个时间点前后一段时间的中位数，时长约为所看时段的 1/24，并随缩放变化。**细线**是实测数据。可以用“平滑”开关只看实测数据；悬浮框和表格的数字始终来自实测数据。
- 点图上方的目标名称可显示或隐藏，选择保存在当前浏览器。
- 拖动图下方的时间条可缩放或平移，表格中的平均、最高和丢包只统计选中的时段。缩短时段后会读取更细的数据：最近 7 天最细 1 分钟，更早为 15 分钟。

- 测的是 TCP 握手耗时，不是 ICMP ping，因此不需要 root 权限；目标端口必须开放。这里的“丢包”指连接失败的比例，端口关闭也会算作失败。
- 域名解析不计入耗时；同时有 IPv4 和 IPv6 时使用 IPv4。
- 节点上如果有接管全部流量的代理或 VPN，测到的可能只是到代理的延迟。

这个功能会让节点主动连接外部地址，所以限制都写在 agent 里，面板被攻陷也无法放宽：最多 10 个目标、两轮检测至少间隔 30 秒、不发送任何数据、拒绝内网和本机地址。节点可以自行调整，用 `sudo systemctl edit nodewatch-agent` 覆盖 `ExecStart` 并加上参数：

```ini
[Service]
ExecStart=
ExecStart=/usr/local/bin/nodewatch-agent run -config /var/lib/nodewatch-agent/agent.json -no-probe
```

| 参数 | 作用 |
|---|---|
| `-no-probe` | 完全不参与延迟监测 |
| `-allow-private-probe` | 允许检测内网和本机地址 |

## 网站监测

在侧栏的“网站监测”中添加网址，最多 50 个。面板每分钟请求一次，显示能否打开、响应时间、24 小时和 30 天可用率，以及 HTTPS 证书的到期时间。

- 默认返回 200–299 算正常，也可以指定期望的状态码。会跟随跳转（最多 5 次），10 秒内没有响应算失败。只读取响应头，不检查页面内容。
- 证书过期、与域名不符或不受信任时，网站算作异常。经过跳转时，显示遇到的第一个证书。
- 连续失败 3 次后通知，连续成功 2 次后通知恢复；证书在到期前 14 天和前 3 天各提醒一次。可在“通知”中关闭。
- 检测由面板所在的服务器直接发起，不经过代理，也不经过 agent，所以结果只代表从面板到网站的情况。面板自身断网时，所有网站都会显示异常。
- 默认拒绝内网和本机地址，跳转到内网也会被拒绝。需要监测内网服务时，用 `-allow-private-site` 启动面板。如果面板所在机器的代理软件使用 Fake-IP（域名解析成 `198.18.x.x`），公网网站也会被当成内网，同样需要这个参数。

## 公开状态页

点“状态页”开启，地址为 `/status`，无需登录。默认关闭，且只显示在“编辑”中勾选了“显示在公开状态页”的节点。

默认公开的内容仅有：名称、分组、公开备注、在线状态、CPU/内存/磁盘百分比、网速和运行时间。以下内容各有开关，默认全部关闭，对所有公开的节点生效：

| 开关 | 公开的内容 |
|---|---|
| 性能图表 | CPU、内存、磁盘、网速和负载的历史，最长 90 天（接口数据含内存和磁盘总量） |
| 连接数图表 | TCP 和 UDP 连接数的历史，只有数量，不含地址 |
| 磁盘读写图表 | 磁盘读写速度的历史 |
| 延迟图表 | 延迟和丢包的历史，以及监测目标的名称 |
| 流量统计 | 每日流量、本周期用量和上限 |
| 系统、地区和标签 | 操作系统、CPU 核心数、地区和标签 |
| 硬件详情 | CPU 型号、架构、虚拟化、进程数，以及内存、磁盘和交换分区的容量与用量，不含内核版本 |
| 到期日和价格 | 到期日、价格和是否自动续费 |

性能、连接数和磁盘读写图表互不影响，可以只打开其中一项。打开任意一种图表、流量统计或硬件详情后，访客可以点节点卡片查看详情。主机名、IP、内核版本、私有备注、真实的节点 ID 和监测目标的地址始终不公开。目标名称会公开，打开延迟图表前请先检查有没有不想公开的名称。

打开“硬件详情”后，`GET /api/v1/public/status` 的每个节点会多出 `hardware`，网站可以直接读取，不需要 API Key。容量单位是字节：

```json
"hardware": {
  "cpu_model": "Intel(R) Xeon(R) CPU E5-2680 v4", "arch": "amd64", "virt": "kvm",
  "mem_used": 354418688, "mem_total": 1008730112,
  "disk_used": 4724464026, "disk_total": 20615843020,
  "swap_used": 0, "swap_total": 0, "processes": 88
}
```

`swap_total` 为 0 表示没有启用交换分区。节点离线时，容量、用量和进程数为 `null`。开关关闭时没有 `hardware` 字段。

公开的图表接口限制每个 IP 每分钟 120 次请求，结果缓存 30 秒。使用反向代理时要加 `-trust-proxy`，否则所有访客会被算作同一个 IP。

## 通知

可通过 Telegram、Bark、邮件和 Webhook 发送，能同时开启多个。点“通知”设置，支持离线/恢复、资源、网络和延迟超限、网站异常和证书到期、节点到期（前 7 天和前 1 天）和月流量（80% 和 100%）。到期和流量提醒每个阈值每个周期只发一次。

### 离线告警

节点失联超过设定时间后通知一次，稳定恢复 30 秒后再通知一次。

- 同时离线的多个节点会合并成一条通知。
- 发送失败会自动重试，最长 24 小时；失败原因显示在设置界面。
- 面板重启不会重复通知；重启后会重新等待一个判定周期，避免误报。
- 面板自身宕机时无法发出告警，重要场景请另外监控面板的 `/healthz`。
- Telegram 需要代理时，在 `server.env` 中加入 `HTTPS_PROXY=http://代理地址:端口`。

### 资源、网络和延迟告警

可分别为 CPU、内存、磁盘、延迟、丢包、连接数、下行网速和上行网速设置阈值和持续时间（1–60 分钟），对所有节点生效。默认全部关闭。

- 连接数是 TCP 与 UDP 之和。网速单位为 Mbps，8 Mbps 约等于每秒 1 MB。
- 除丢包外，各项都按每分钟的平均值判断：持续时间内每分钟都达到阈值才通知，每分钟都低于阈值才算恢复。短暂的尖峰不会触发。
- 丢包按持续时间内的平均值判断，降到阈值的一半以下才算恢复。
- 延迟和丢包对每个监测目标分别判断。目标完全连不上时没有延迟数据，由丢包告警负责，建议两项一起开启。
- 允许缺少五分之一的数据（例如 10 分钟内缺 2 分钟），再少则不判断，保持原状态。节点离线时也不判断，由离线告警负责。
- 同一轮的变化合并成一条通知；面板重启不会重复通知。
- 关闭某项告警，或删除节点、监测目标时，未恢复的记录直接结束，不发送恢复通知。

### Bark

填写 Bark App 里的设备 Key，或直接粘贴 App 里复制的整个链接。默认使用官方服务器 `https://api.day.app`，自建服务器（需要支持 `/push` 接口的 bark-server 2.x）可修改地址。

- 离线、资源和延迟超限、网站异常会以“时效性通知”发送，专注模式下也会显示；恢复和到期等提醒为普通通知。
- 内容过长时会截断，因为苹果限制了推送的大小。
- 通知内容会经过 Bark 服务器和苹果，没有使用 Bark 的加密推送。

### 邮件

填写 SMTP 服务器、端口、加密方式、账号和收件人（最多 10 个）。常见邮箱：

| 邮箱 | 服务器 | 加密方式和端口 |
|---|---|---|
| QQ 邮箱 | `smtp.qq.com` | SSL/TLS，465 |
| 163 邮箱 | `smtp.163.com` | SSL/TLS，465 |
| Gmail | `smtp.gmail.com` | SSL/TLS 465，或 STARTTLS 587 |

- 这些邮箱要填授权码或应用专用密码，不是登录密码。
- 只使用加密连接并验证证书，服务器不支持时直接报错，不会退回明文。
- 支持 `PLAIN` 和 `LOGIN` 登录，不支持 OAuth，因此只允许 OAuth 登录的邮箱无法使用。
- 部分收件人被拒绝时，其他人仍会收到，不会重试；被拒绝的情况记录在日志中。
- 许多云服务器封锁 25 端口，请使用 465 或 587。

### Webhook

以 `POST` 发送 JSON，返回 2xx 视为成功：

```json
{
  "id": "k3J…",
  "event": "node.offline",
  "time": 1767000000,
  "text": "🔴 节点离线\n东京-1（已离线 3 分钟）",
  "nodes": [{"id": "abc", "name": "东京-1", "offline_since": 1766999820}]
}
```

- `event` 为以下之一：
  - `node.offline`；`node.online`，节点带 `recovered_at`
  - `node.threshold` 和 `node.threshold_recovered`，节点带 `metric`（`cpu`、`mem`、`disk`、`latency`、`loss`、`conn`、`rx`、`tx`；网速单位为 Mbps）、`value`（平均值）、`threshold`、`since`，延迟和丢包另有 `target`（目标名称），恢复时另有 `recovered_at`。同一节点有多项变化时会在 `nodes` 中出现多次
  - `node.expiring`，节点带 `expires_on`
  - `node.traffic`，节点带 `traffic_used` 和 `traffic_limit`（字节）
  - `site.down`、`site.up`、`site.cert_expiring`，此时 `nodes` 为空，内容在 `sites` 中：`id`、`name`、`host`，以及 `error`、`down_since`、`recovered_at`、`cert_expires_at` 中的相关项
  - `test`
- 重试时 `id` 不变，可用于去重。
- 设置签名密钥后，请求会带 `X-NodeWatch-Timestamp` 和 `X-NodeWatch-Signature`。签名为 `sha256=` 加上 `HMAC-SHA256(密钥, 时间戳 + "." + 请求体)` 的十六进制值；接收方应同时拒绝时间戳过旧的请求。
- 默认只允许 HTTPS 和公网地址。要发往内网服务，用 `-allow-private-webhook` 启动面板。

Bot Token、Bark 设备 Key、邮箱密码、Webhook 地址和签名密钥在数据库中是明文，接口不会返回它们。

## 日志

侧栏“日志”显示以下内容，可按类别、级别和关键词筛选：

| 类别 | 内容 |
|---|---|
| 登录与安全 | 登录成功和失败、退出、重新验证身份失败、修改密码、注销设备、两步验证和 API Key 的变化、注册码无效、命令行重置密码 |
| 操作 | 编辑和删除节点、生成注册码、修改通知、监测目标和状态页，以及由谁（用户或 API Key）、从哪个 IP 发起 |
| 节点 | 注册、上线、断开 |
| 系统 | 面板启动和停止、通知发送失败、内部错误 |

- 保留 90 天；每个类别的每个级别最多 5000 条，超出时删除最早的。
- 10 分钟内重复的警告、错误和节点事件合并成一条并计数，管理操作始终逐条记录。
- 不记录密码、验证码、密钥、Webhook 和邮箱地址，以及登录失败时输入的用户名。
- 日志不能在面板里修改或删除。能读写服务器上数据库文件的人仍可改动它，需要防篡改时请把系统日志转存到别处。
- 同样的内容也会输出到标准输出，用 systemd 部署时可运行 `journalctl -u nodewatch-server -f` 查看。agent 的日志只在各自的机器上。

## API

以下示例中 `$BASE` 为面板地址（与 `-public-url` 一致），例如 `http://localhost:8090`。响应均为 JSON，出错时为 `{"error": "说明"}`。

在面板的“API → 接口文档”中，可以复制已填好地址和节点 ID 的测试命令，也可以直接在页面上发送只读请求，查看返回结果。

### 用 API Key 调用（脚本推荐）

在侧栏“API”中创建（需输入当前密码）。Key 只显示一次，数据库中只保存哈希，可限制权限、有效期和来源 IP。

```bash
export BASE=http://localhost:8090
export KEY=nw_你的Key
```

节点列表和最新指标（`nodes:read`）：

```bash
curl -H "Authorization: Bearer $KEY" "$BASE/api/v1/nodes"
```

最近 1 小时的历史数据（`metrics:read`，把 `NODE_ID` 换成节点列表中的 `id`）：

```bash
curl -H "Authorization: Bearer $KEY" "$BASE/api/v1/nodes/NODE_ID/metrics?from=$(($(date +%s)-3600))&to=$(date +%s)"
```

延迟历史和最近 30 天流量（`metrics:read`）：

```bash
curl -H "Authorization: Bearer $KEY" "$BASE/api/v1/nodes/NODE_ID/latency?from=$(($(date +%s)-3600))&to=$(date +%s)"
curl -H "Authorization: Bearer $KEY" "$BASE/api/v1/nodes/NODE_ID/traffic?days=30"
```

生成注册码、改名、删除节点（`nodes:write`）：

```bash
curl -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" -d '{"name":"东京-1"}' "$BASE/api/v1/enroll-codes"
curl -X PATCH -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" -d '{"name":"新名称"}' "$BASE/api/v1/nodes/NODE_ID"
curl -X DELETE -H "Authorization: Bearer $KEY" "$BASE/api/v1/nodes/NODE_ID"
```

校正本周期已用流量，单位为字节（`nodes:write`）；改用 `DELETE` 可取消校正：

```bash
curl -X PUT -H "Authorization: Bearer $KEY" -H "Content-Type: application/json" -d '{"used":107374182400}' "$BASE/api/v1/nodes/NODE_ID/traffic-correction"
```

### 用会话调用（管理接口）

账号、通知、延迟目标、网站监测、状态页等只接受会话。写请求必须带 `Origin`（等于面板地址）和登录返回的 `X-CSRF-Token`。

```bash
read -rs PASS   # 输入管理员密码，避免写进命令历史
printf '{"username":"admin","password":"%s"}' "$PASS" |
  curl -c cookies.txt -H "Origin: $BASE" -H "Content-Type: application/json" -d @- "$BASE/api/v1/login"
# => {"username":"admin","csrf_token":"…"}
```

启用了两步验证时，请求体加上 `"code":"验证码"`。密码中含 `"` 或 `\` 时需按 JSON 转义。

```bash
export CSRF=上一步返回的csrf_token
curl -b cookies.txt "$BASE/api/v1/probes"
curl -b cookies.txt -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" -H "Content-Type: application/json" \
  -d '{"name":"示例","host":"example.com","port":443,"all_nodes":true}' "$BASE/api/v1/probes"
curl -b cookies.txt -X POST -H "Origin: $BASE" -H "X-CSRF-Token: $CSRF" "$BASE/api/v1/logout"
rm cookies.txt
```

### 无需登录

```bash
curl "$BASE/healthz"                 # ok
curl "$BASE/api/v1/public/status"    # 状态页未开启时返回 404
```

### 接口一览

| 接口 | 用途 | 鉴权 |
|---|---|---|
| `POST /api/v1/login` | 登录 | 密码 |
| `POST /api/v1/logout`、`GET /api/v1/session` | 退出、查询会话 | 会话 |
| `PUT /api/v1/password` | 修改密码 | 会话；需再次输入密码 |
| `GET`、`DELETE /api/v1/sessions`，`DELETE /api/v1/sessions/{id}` | 查看登录设备，注销其他全部或单台设备 | 会话 |
| `GET /api/v1/2fa`，`POST /api/v1/2fa/{setup,enable,recovery-codes,disable}` | 两步验证 | 会话；除 `enable` 外的写操作需再次输入密码 |
| `GET /api/v1/nodes` | 节点及最新指标 | 会话或 `nodes:read` |
| `GET /api/v1/nodes/{id}/metrics?from=&to=` | 历史数据，时间为 Unix 秒，最多 500 个点 | 会话或 `metrics:read` |
| `GET /api/v1/nodes/{id}/latency?from=&to=` | 延迟和丢包历史 | 会话或 `metrics:read` |
| `GET /api/v1/nodes/{id}/traffic?days=` | 每日流量，最多 400 天 | 会话或 `metrics:read` |
| `GET`、`POST /api/v1/probes`，`PUT`、`DELETE /api/v1/probes/{id}` | 管理延迟监测目标 | 会话 |
| `GET`、`POST /api/v1/sites`，`PUT`、`DELETE /api/v1/sites/{id}` | 管理网站监测，查看结果 | 会话 |
| `GET`、`PUT /api/v1/alerts`，`POST /api/v1/alerts/test` | 告警设置、记录和测试 | 会话；`PUT` 需再次输入密码 |
| `PATCH`、`DELETE /api/v1/nodes/{id}` | 修改名称和信息、删除并吊销 | 会话或 `nodes:write` |
| `PUT`、`DELETE /api/v1/nodes/{id}/traffic-correction` | 校正或取消校正本周期已用流量 | 会话或 `nodes:write` |
| `POST /api/v1/enroll-codes` | 生成一次性注册码（10 分钟） | 会话或 `nodes:write` |
| `GET`、`POST /api/v1/api-keys`，`DELETE /api/v1/api-keys/{id}` | 管理 API Key | 会话；创建需再次输入密码 |
| `GET /api/v1/logs?category=&problems=1&q=&before=&limit=` | 日志，从新到旧；`category` 为 `auth`、`action`、`node`、`system`，`before` 传上一页最后一条的 `id`，`limit` 最多 200 | 会话 |
| `GET`、`PUT /api/v1/status-page` | 状态页设置 | 会话 |
| `GET /api/v1/public/status` | 公开状态页数据 | 无，未开启时返回 404 |
| `GET /api/v1/public/nodes/{id}/metrics?from=&to=`、`/latency?from=&to=`、`/traffic?days=` | 公开节点的历史数据，`id` 取自上面的接口 | 无，未公开时返回 404 |
| `WS /api/v1/live` | 实时快照 | 会话 + Origin |
| `POST /api/v1/enroll` | 注册码换节点凭证 | 注册码 |
| `WS /api/v1/agent` | 上报 | 节点 token |

### 权限边界

修改通知设置（包括各通知渠道）需要重新输入密码（启用两步验证时还需验证码），防止会话被盗后被用来转移告警或滥用已存密钥签名。

API Key 不能管理账号、两步验证、通知、延迟监测目标、状态页或其他 API Key，也不能查看日志。`nodes:write` 可以删除节点，也可以通过修改 `meta.public` 让节点显示在已开启的公开状态页上（包括状态页中已打开的图表、价格等内容），请只在需要时授予。使用反向代理时必须加 `-trust-proxy`，IP 白名单才能识别真实来源。

### 节点字段

`GET /api/v1/nodes` 中容易误解的字段：

| 字段 | 说明 |
|---|---|
| `sampled_at` | `metrics` 的上报时间，Unix 秒；没有数据时为 0 |
| `host.cpu_physical_cores` | 物理核心数，0 表示未知 |
| `metrics.tcp`、`udp`、`processes`、`temp` | 取不到时为 `null`；温度单位为 °C |
| `metrics.disk_read_total`、`disk_write_total` | 所有物理硬盘自开机以来的读写字节数 |
| `disk_read_rate`、`disk_write_rate` | 硬盘读写速度，字节每秒；离线、刚上线或旧版 agent 为 `null` |
| `traffic_used`、`traffic_adjust` | 本周期已用流量（已含校正），以及校正的差额，单位为字节 |
| `host.nics` | 指定统计的网卡，空表示自动选择 |
| `latency[].ms`、`loss` | 最近一轮检测的平均延迟（毫秒）和丢包率（%） |
| `latency[].avg_1h`、`min_1h`、`max_1h`、`loss_1h` | 最近 1 小时的统计，按每分钟的平均值计算，不是单次连接的极值 |
| `latency[].tail_1h` | 波动：（最大值 − 中位数）÷ 中位数 |
| `region`、`region_source` | 实际生效的两位国家/地区代码及来源：`manual`、`db-ip`、`maxmind`、`other`，未知时为空 |
| `meta.region` | 手动填写的地区代码，留空则自动识别 |
| `metrics.gpus` | 显卡列表。`null` 表示未开启或读取失败，`[]` 表示没有找到显卡；其中 `usage`、`temp` 不支持时为 `null`，`mem_total` 为 0 表示未知 |
| `meta.price` | 展示用文字。`price_amount` 大于 0 时由金额、币种和周期生成 |
| `meta.cycle_days` | 计费周期天数，0 表示未设置 |

用 `PATCH /api/v1/nodes/{id}` 修改时，`meta` 会整体替换，没有传的字段会被清空。应先读取现有的 `meta`，改好后完整传回。

## 发布新版本

推送 `v1.2.3` 形式的标签后，GitHub Actions（`.github/workflows/release.yml`）会运行测试、打包各架构程序，并在 Ubuntu 的 amd64 和 arm64 机器上实际安装和升级一遍，全部通过后才发布：

```bash
git tag v0.5.0 && git push origin v0.5.0
```

## 前端开发

```bash
./bin/nodewatch-server run -public-url http://localhost:5173
cd web && npm run dev
```

界面使用 [shadcn/ui](https://ui.shadcn.com) 和 Tailwind CSS v4。组件源码在 `web/src/components/ui/`，可以直接修改；颜色和圆角在 `web/src/style.css` 顶部定义。

- 面板的 CSP 禁止内联 `<style>`。Radix 弹层锁定滚动时会用到它，已在 `web/src/lib/style-singleton.ts` 中改写。不要使用 shadcn 的 `Select` 和 `ScrollArea`，它们会注入内联样式；下拉框用 `NativeSelect`。
- 用 shadcn 命令添加组件后，确认 `cn` 是从 `@/lib/utils` 导入的。
