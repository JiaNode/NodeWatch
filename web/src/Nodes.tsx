import {
  ActivityIcon,
  ArrowDownIcon,
  ArrowUpIcon,
  ChevronDownIcon,
  EllipsisIcon,
  GaugeIcon,
  LayoutGridIcon,
  PencilIcon,
  ServerIcon,
  TableIcon,
  Trash2Icon,
  TriangleAlertIcon,
  WifiOffIcon,
} from "lucide-react";
import { type MouseEvent, type ReactNode, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { load, store } from "@/lib/storage";
import { cn } from "@/lib/utils";
import type { Node } from "./api";
import { Empty, Segmented, StatusDot } from "./common";
import type { NodeAction } from "./Dashboard";
import { bytes, dateTime, daysUntil, expiryText, issues, latencyText, milliseconds, shortDuration, systemText } from "./format";
import { gpuUsage, Meter, MeterCell, usage } from "./Meter";
import { nodeHref } from "./useRoute";

const SORTS = { default: "默认排序", issues: "需要处理优先", cpu: "CPU 从高到低", mem: "内存从高到低", name: "按名称" };
type Sort = keyof typeof SORTS;
const VIEWS = ["cards", "table"] as const;
const ALL = ""; // 未分组的节点只出现在“全部”里

function sorted(nodes: Node[], sort: Sort): Node[] {
  const by = (value: (n: Node) => number) => [...nodes].sort((a, b) => value(b) - value(a));
  const live = (n: Node) => (n.online ? n.metrics : null);
  switch (sort) {
    case "issues":
      return by((n) => issues(n).length);
    case "cpu":
      return by((n) => live(n)?.cpu ?? -1);
    case "mem":
      return by((n) => usage(live(n)?.mem_used ?? 0, live(n)?.mem_total ?? 0).percent ?? -1);
    case "name":
      return [...nodes].sort((a, b) => a.name.localeCompare(b.name, "zh-CN", { numeric: true }));
    default:
      return nodes;
  }
}

const matches = (n: Node, words: string[]) => {
  const text = [n.name, n.host.hostname, n.host.platform, n.ip, n.region, n.meta.group, n.meta.note, ...n.meta.tags].join(" ").toLowerCase();
  return words.every((w) => text.includes(w));
};

export function Nodes({ nodes, query, onAction, onAdd }: { nodes: Node[] | null; query: string; onAction: NodeAction; onAdd: () => void }) {
  const [view, setView] = useState(() => load("view", VIEWS));
  const [sort, setSort] = useState<Sort>(() => load("sort", Object.keys(SORTS) as [Sort, ...Sort[]]));
  const [chosen, setGroup] = useState(ALL);

  if (nodes === null)
    return (
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3" role="status" aria-label="正在获取节点">
        {[1, 2, 3].map((i) => <Skeleton key={i} className="h-72 rounded-xl" />)}
      </div>
    );
  if (!nodes.length)
    return (
      <Empty title="还没有节点">
        <p>生成注册命令，在要监控的服务器上运行即可。</p>
        <Button className="mt-4" onClick={onAdd}>添加节点</Button>
      </Empty>
    );

  const groups = [...new Set(nodes.map((n) => n.meta.group).filter(Boolean))];
  const group = groups.includes(chosen) ? chosen : ALL;
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const visible = sorted(nodes.filter((n) => (group === ALL || n.meta.group === group) && matches(n, words)), sort);
  return (
    <>
      <Stats nodes={nodes} />
      <div className="flex flex-wrap items-center gap-2">
        {groups.length > 0 && (
          <Segmented
            label="分组"
            value={group}
            onChange={setGroup}
            options={[
              { value: ALL, label: `全部 ${nodes.length}` },
              ...groups.map((g) => ({ value: g, label: `${g} ${nodes.filter((n) => n.meta.group === g).length}` })),
            ]}
          />
        )}
        <div className="ml-auto flex items-center gap-2">
          <DropdownMenu modal={false}>
            <DropdownMenuTrigger asChild>
              <Button variant="outline" aria-label={`排序方式：${SORTS[sort]}`}>
                {SORTS[sort]}
                <ChevronDownIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuRadioGroup
                value={sort}
                onValueChange={(v) => {
                  setSort(v as Sort);
                  store("sort", v);
                }}
              >
                {Object.entries(SORTS).map(([key, label]) => (
                  <DropdownMenuRadioItem key={key} value={key}>{label}</DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <Segmented
            label="显示方式"
            value={view}
            onChange={(v) => {
              setView(v);
              store("view", v);
            }}
            options={[
              { value: "cards", label: <LayoutGridIcon />, name: "卡片" },
              { value: "table", label: <TableIcon />, name: "表格" },
            ]}
          />
        </div>
      </div>
      {!visible.length ? (
        <Empty title="没有符合条件的节点">换个关键词或分组试试。</Empty>
      ) : view === "table" ? (
        <NodeTable nodes={visible} onAction={onAction} />
      ) : (
        <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(19rem,100%),1fr))] gap-4">
          {visible.map((n) => <NodeCard key={n.id} node={n} onAction={onAction} />)}
        </ul>
      )}
      <GeoCredit nodes={nodes} />
    </>
  );
}

function Stats({ nodes }: { nodes: Node[] }) {
  const online = nodes.filter((n) => n.online);
  const sum = (list: Node[], value: (n: Node) => number) => list.reduce((total, n) => total + value(n), 0);
  const kinds = new Set(nodes.flatMap(issues).map((i) => i.kind));
  const count = sum(nodes, (n) => issues(n).length);
  const names = { offline: "离线", disk: "磁盘", traffic: "流量", expiry: "到期" };
  const offline = nodes.length - online.length;
  return (
    <div className="grid grid-cols-2 gap-3 md:gap-4 xl:grid-cols-4">
      <Stat
        label="在线节点"
        icon={<ServerIcon />}
        value={<>{online.length}<span className="text-base font-medium text-muted-foreground"> / {nodes.length}</span></>}
        note={offline ? <span className="text-destructive">{offline} 个离线</span> : "全部在线"}
      />
      <Stat label="实时下行" icon={<ActivityIcon />} value={`${bytes(sum(online, (n) => n.rx_rate))}/s`} note={`上行 ${bytes(sum(online, (n) => n.tx_rate))}/s`} />
      <Stat
        label="本月流量"
        icon={<GaugeIcon />}
        value={bytes(sum(nodes, (n) => n.traffic_rx + n.traffic_tx))}
        note={`↓ ${bytes(sum(nodes, (n) => n.traffic_rx))} · ↑ ${bytes(sum(nodes, (n) => n.traffic_tx))}`}
      />
      <Stat
        label="需要处理"
        icon={<TriangleAlertIcon />}
        value={count}
        note={count ? Object.entries(names).filter(([k]) => kinds.has(k as keyof typeof names)).map(([, v]) => v).join("、") : "一切正常"}
      />
    </div>
  );
}

function Stat({ label, icon, value, note }: { label: string; icon: ReactNode; value: ReactNode; note: ReactNode }) {
  return (
    <Card className="min-w-0 gap-1 p-4 md:px-5">
      <div className="flex items-center justify-between text-sm text-muted-foreground [&_svg]:size-4">
        {label}
        {icon}
      </div>
      <div className="text-xl font-semibold tracking-tight tabular-nums md:text-2xl">{value}</div>
      <div className="text-xs text-muted-foreground tabular-nums">{note}</div>
    </Card>
  );
}

function NodeCard({ node, onAction }: { node: Node; onAction: NodeAction }) {
  const { metrics: m, meta } = node;
  return (
    <li className="flex min-w-0">
      <Card className="relative w-full min-w-0 gap-4 p-5 transition-colors hover:border-ring/60">
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <StatusDot online={node.online} />
              <h2 className="truncate font-semibold" title={node.name}>
                <a href={nodeHref(node.id)} className="rounded-xl outline-none after:absolute after:inset-0 after:rounded-xl focus-visible:after:ring-[3px] focus-visible:after:ring-ring/50">
                  {node.name}
                </a>
              </h2>
              {node.region && <Badge variant="outline">{node.region}</Badge>}
              <OfflineBadge node={node} />
            </div>
            <p className="mt-0.5 truncate text-sm text-muted-foreground" title={`${node.host.hostname} ${node.host.cpu_model}`}>
              {systemText(node.host)}
              {node.online && m && m.uptime > 0 && ` · 已运行 ${shortDuration(m.uptime)}`}
            </p>
          </div>
          <NodeMenu node={node} onAction={onAction} className="relative z-10 -mt-1.5 -mr-2" />
        </div>
        {node.online && m ? (
          <div className="grid gap-2.5">
            <Meter label="CPU" percent={m.cpu} detail={m.load1 === null ? "" : `负载 ${m.load1.toFixed(2)}`} />
            <Meter label="内存" {...usage(m.mem_used, m.mem_total)} />
            <Meter label="磁盘" {...usage(m.disk_used, m.disk_total)} />
            {m.gpus && m.gpus.length > 0 && <Meter label="GPU" {...gpuUsage(m.gpus)} />}
          </div>
        ) : (
          <Waiting node={node} />
        )}
        <Separator />
        <dl className="grid grid-cols-2 gap-x-4 gap-y-3 text-sm">
          <Fact label="网速"><Rates node={node} /></Fact>
          <Fact label="延迟"><Latencies node={node} /></Fact>
          <Fact label="本月流量"><TrafficText node={node} /></Fact>
          <Fact label="到期"><Expiry node={node} /></Fact>
        </dl>
        {meta.tags.length > 0 && (
          <div className="flex flex-wrap gap-1.5">
            {meta.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}
          </div>
        )}
        {meta.note && <p className="line-clamp-2 text-xs wrap-anywhere whitespace-pre-wrap text-muted-foreground">{meta.note}</p>}
      </Card>
    </li>
  );
}

function Waiting({ node }: { node: Node }) {
  const [title, detail] = node.online
    ? ["已连接", "等待数据…"]
    : node.last_seen
      ? [`已离线 ${shortDuration(Date.now() / 1000 - node.last_seen)}`, `最后在线 ${dateTime(node.last_seen)}`]
      : ["尚未连接", "已注册，等待 agent 上报"];
  return (
    <div className="flex min-h-21 items-center gap-3 rounded-lg border px-4 py-3 text-sm">
      <WifiOffIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
      <div>
        <p className="font-medium">{title}</p>
        <p className="text-xs text-muted-foreground">{detail}</p>
      </div>
    </div>
  );
}

export function OfflineBadge({ node }: { node: Node }) {
  if (node.online) return <span className="sr-only">在线</span>;
  return (
    <Badge variant="outline" className="border-destructive/40 bg-destructive/10 text-destructive">
      <WifiOffIcon />
      {node.last_seen ? "离线" : "未连接"}
    </Badge>
  );
}

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="font-medium tabular-nums">{children}</dd>
    </div>
  );
}

function Rates({ node }: { node: Node }) {
  const rate = (v: number) => (node.online ? `${bytes(v)}/s` : "—");
  const row = "flex items-center gap-1 whitespace-nowrap [&_svg]:size-3.5";
  return (
    <>
      <span className={row}><ArrowDownIcon aria-label="下行" />{rate(node.rx_rate)}</span>
      <span className={row}><ArrowUpIcon aria-label="上行" />{rate(node.tx_rate)}</span>
    </>
  );
}

/** 列出前两个目标，其余在详情中查看。 */
function Latencies({ node, compact }: { node: Node; compact?: boolean }) {
  if (!node.online || !node.latency.length) return <span className="text-muted-foreground">—</span>;
  const rest = node.latency.length - 2;
  return (
    <>
      {node.latency.slice(0, 2).map((l) => (
        <span key={l.probe_id} title={`${l.name} ${latencyText(l)}`} className={cn("block truncate", l.loss > 0 && l.error !== "blocked" && "text-destructive")}>
          {!compact && node.latency.length > 1 && <span className="font-normal text-muted-foreground">{l.name} </span>}
          {l.ms === null ? latencyText(l) : milliseconds(l.ms)}
        </span>
      ))}
      {rest > 0 && <span className="block text-xs font-normal text-muted-foreground">另有 {rest} 个</span>}
    </>
  );
}

function TrafficText({ node }: { node: Node }) {
  const limit = node.meta.traffic_limit;
  const title = `↓ ${bytes(node.traffic_rx)} · ↑ ${bytes(node.traffic_tx)}`;
  if (!limit) return <span title={title}>{bytes(node.traffic_rx + node.traffic_tx)}</span>;
  const used = node.traffic_used / limit;
  return (
    <span title={title} className={used >= 1 ? "text-destructive" : used >= 0.8 ? "text-warning" : undefined}>
      {bytes(node.traffic_used)} / {bytes(limit)}
    </span>
  );
}

function Expiry({ node }: { node: Node }) {
  const { expires_on: date, price, auto_renewal: renews } = node.meta;
  const days = date ? daysUntil(date) : null;
  return (
    <span title={date}>
      {days === null ? (
        <span className="font-normal text-muted-foreground">未设置</span>
      ) : (
        <span className={days < 0 ? "text-destructive" : days <= 7 ? "text-warning" : undefined}>{expiryText(days)}</span>
      )}
      {(price || renews) && <span className="block text-xs font-normal text-muted-foreground">{[price, renews && "自动续费"].filter(Boolean).join(" · ")}</span>}
    </span>
  );
}

export function NodeMenu({ node, onAction, className }: { node: Node; onAction: NodeAction; className?: string }) {
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon-sm" className={className} aria-label={`${node.name} 的更多操作`}>
          <EllipsisIcon />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuItem onSelect={() => onAction("edit", node)}><PencilIcon />编辑</DropdownMenuItem>
        <DropdownMenuItem variant="destructive" onSelect={() => onAction("delete", node)}><Trash2Icon />删除</DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function NodeTable({ nodes, onAction }: { nodes: Node[]; onAction: NodeAction }) {
  const gpu = nodes.some((n) => n.metrics?.gpus?.length);
  const openRow = (event: MouseEvent<HTMLElement>, id: string) => {
    const target = event.target as HTMLElement;
    // 菜单渲染在行外，但 React 事件仍会冒泡到这里
    if (!event.currentTarget.contains(target) || target.closest("a, button")) return;
    location.hash = nodeHref(id);
  };
  return (
    <Card className="overflow-hidden py-0">
      <Table>
        <TableHeader>
          <TableRow>
            {["节点", "CPU", "内存", "磁盘", ...(gpu ? ["GPU"] : []), "网速", "延迟", "本月流量", "到期"].map((h) => (
              <TableHead key={h} className="h-11 px-2 text-muted-foreground first:pl-4 2xl:px-3">{h}</TableHead>
            ))}
            <TableHead><span className="sr-only">操作</span></TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {nodes.map((n) => {
            const m = n.online ? n.metrics : null;
            return (
              <TableRow key={n.id} className="cursor-pointer *:px-2 *:py-2.5 *:first:pl-4 2xl:*:px-3" onClick={(e) => openRow(e, n.id)}>
                <TableCell>
                  <div className="flex items-center gap-2.5">
                    <StatusDot online={n.online} />
                    <div className="max-w-52 min-w-0">
                      <div className="flex items-center gap-2">
                        <a href={nodeHref(n.id)} title={n.name} className="truncate rounded-sm font-medium outline-none hover:underline focus-visible:ring-[3px] focus-visible:ring-ring/50">{n.name}</a>
                        {n.region && <Badge variant="outline">{n.region}</Badge>}
                      </div>
                      <p className={cn("truncate text-xs", n.online ? "text-muted-foreground" : "text-destructive")}>
                        {n.online ? systemText(n.host) : n.last_seen ? `已离线 ${shortDuration(Date.now() / 1000 - n.last_seen)}` : "尚未连接"}
                      </p>
                    </div>
                  </div>
                </TableCell>
                <TableCell><MeterCell label="CPU" percent={m?.cpu ?? null} detail={typeof m?.load1 === "number" ? `负载 ${m.load1.toFixed(2)}` : ""} /></TableCell>
                <TableCell><MeterCell label="内存" {...usage(m?.mem_used ?? 0, m?.mem_total ?? 0)} /></TableCell>
                <TableCell><MeterCell label="磁盘" {...usage(m?.disk_used ?? 0, m?.disk_total ?? 0)} /></TableCell>
                {gpu && <TableCell><MeterCell label="GPU" {...gpuUsage(m?.gpus ?? [])} /></TableCell>}
                <TableCell className="tabular-nums"><Rates node={n} /></TableCell>
                <TableCell className="max-w-32 tabular-nums"><Latencies node={n} compact /></TableCell>
                <TableCell className="tabular-nums"><TrafficText node={n} /></TableCell>
                <TableCell className="tabular-nums"><Expiry node={n} /></TableCell>
                <TableCell className="text-right"><NodeMenu node={n} onAction={onAction} /></TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </Card>
  );
}

/** IP 库的许可要求在使用其结果的页面注明来源。 */
export function GeoCredit({ nodes }: { nodes: Node[] }) {
  const used = (source: Node["region_source"]) => nodes.some((n) => n.region_source === source);
  if (!used("db-ip") && !used("maxmind")) return null;
  return (
    <div className="mt-auto text-xs text-muted-foreground [&_a]:underline [&_a]:underline-offset-4">
      {used("db-ip") && <p><a href="https://db-ip.com" target="_blank" rel="noreferrer">IP Geolocation by DB-IP</a></p>}
      {used("maxmind") && (
        <p>
          This product includes GeoLite Data created by MaxMind, available from{" "}
          <a href="https://www.maxmind.com" target="_blank" rel="noreferrer">https://www.maxmind.com</a>.
        </p>
      )}
    </div>
  );
}
