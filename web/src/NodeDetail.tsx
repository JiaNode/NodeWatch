import { ChartLineIcon, PencilIcon, TableIcon, TriangleAlertIcon } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api, type LatencyHistory, type Node } from "./api";
import { ChartGrid, ChartSkeleton } from "./ChartCard";
import { Empty, ErrorText, StatusDot } from "./common";
import type { NodeAction } from "./Dashboard";
import { DataTable } from "./DataTable";
import { bytes, dateTime, daysUntil, duration, expiryText, issues, latencyText, milliseconds, shortDuration, systemText } from "./format";
import { Performance, RANGES, stepLabel, useRange } from "./History";
import { LineChart, timeLabel } from "./LineChart";
import { GeoCredit, NodeMenu, OfflineBadge } from "./Nodes";
import { TrafficPanel } from "./Traffic";

export function NodeDetail({ node, loading, onAction }: { node: Node | undefined; loading: boolean; onAction: NodeAction }) {
  const [tab, setTab] = useState("performance");
  const [range, setRange] = useState<number>(86400);
  const [table, setTable] = useState(false);
  if (!node)
    return loading ? (
      <ChartSkeleton />
    ) : (
      <Empty title="没有找到这个节点">
        它可能已被删除。
        <Button asChild variant="outline" className="mt-4 flex"><a href="#/nodes">返回节点列表</a></Button>
      </Empty>
    );
  const { meta, metrics: m } = node;
  const facts = [
    systemText(node.host),
    node.online && m && m.uptime > 0 && `已运行 ${shortDuration(m.uptime)}`,
    meta.expires_on && expiryText(daysUntil(meta.expires_on)).replace(/后$/, "后到期"),
    meta.price,
    meta.auto_renewal && "自动续费",
  ].filter(Boolean);
  return (
    <>
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="mr-1 text-2xl font-semibold tracking-tight wrap-anywhere">{node.name}</h1>
            {node.online ? <Badge variant="outline"><StatusDot online />在线</Badge> : <OfflineBadge node={node} />}
            {node.region && <Badge variant="outline">{node.region}</Badge>}
            {meta.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}
          </div>
          <p className="mt-1 text-sm text-muted-foreground">{facts.join(" · ")}</p>
          {meta.note && <p className="mt-1 text-sm wrap-anywhere whitespace-pre-wrap text-muted-foreground">{meta.note}</p>}
        </div>
        <Button variant="outline" onClick={() => onAction("edit", node)}><PencilIcon />编辑</Button>
        <NodeMenu node={node} onAction={onAction} />
      </div>
      {issues(node).map((i) => (
        <Alert key={i.kind} variant={i.severe ? "destructive" : "default"} role="status">
          <TriangleAlertIcon />
          <AlertTitle>{i.title}</AlertTitle>
          <AlertDescription>{i.detail}</AlertDescription>
        </Alert>
      ))}
      <Tabs value={tab} onValueChange={setTab} className="gap-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <TabsList>
            <TabsTrigger value="performance" className="px-3">性能</TabsTrigger>
            <TabsTrigger value="latency" className="px-3">延迟</TabsTrigger>
            <TabsTrigger value="traffic" className="px-3">流量</TabsTrigger>
            <TabsTrigger value="system" className="px-3">系统</TabsTrigger>
          </TabsList>
          <div className="flex items-center gap-2">
            {(tab === "performance" || tab === "latency") && (
              <NativeSelect aria-label="时间范围" value={range} onChange={(e) => setRange(Number(e.target.value))}>
                {RANGES.map(([label, secs]) => <NativeSelectOption key={secs} value={secs}>最近 {label}</NativeSelectOption>)}
              </NativeSelect>
            )}
            {tab !== "system" && (
              <Button variant="outline" onClick={() => setTable(!table)}>
                {table ? <ChartLineIcon /> : <TableIcon />}
                {table ? "看图表" : "看表格"}
              </Button>
            )}
          </div>
        </div>
        <TabsContent value="performance" className="grid gap-4"><Performance node={node} range={range} table={table} /></TabsContent>
        <TabsContent value="latency" className="grid gap-4"><LatencyPanel node={node} range={range} table={table} /></TabsContent>
        <TabsContent value="traffic" className="grid gap-4 justify-items-start *:w-full *:[[role=group]]:w-fit"><TrafficPanel node={node} table={table} /></TabsContent>
        <TabsContent value="system"><System node={node} /></TabsContent>
      </Tabs>
      <GeoCredit nodes={[node]} />
    </>
  );
}

function LatencyPanel({ node, range, table }: { node: Node; range: number; table: boolean }) {
  const { data, loading, error } = useRange<LatencyHistory>(range, (from, to) => api.latency(node.id, from, to), node.id);
  // 各目标的时间点可能不同，按时间而不是序号同步准线
  const [hoverTs, setHoverTs] = useState<number | null>(null);
  if (!data) return error ? <ErrorText>{error}</ErrorText> : <ChartSkeleton />;
  if (!data.probes.length)
    return (
      <Empty title="这个节点还没有监测目标">
        添加目标后，节点会每分钟测量一次延迟和丢包。
        <Button asChild variant="outline" className="mt-4 flex"><a href="#/probes">去添加</a></Button>
      </Empty>
    );
  const times = [...new Set(data.probes.flatMap((p) => p.points.map((v) => v.ts)))].sort((a, b) => a - b);
  return (
    <>
      <ErrorText>{error}</ErrorText>
      {table ? (
        <DataTable
          head={["时间", ...data.probes.map((p) => p.name)]}
          rows={times
            .map((ts) => [
              timeLabel(ts, 0, true),
              ...data.probes.map((p) => {
                const v = p.points.find((x) => x.ts === ts);
                if (!v) return "—";
                return v.ms === null ? "全部失败" : milliseconds(v.ms) + (v.loss > 0 ? `（丢包 ${v.loss.toFixed(0)}%）` : "");
              }),
            ])
            .reverse()}
        />
      ) : (
        <ChartGrid stale={loading}>
          {data.probes.map((p) => {
            const ok = p.points.filter((v) => v.ms !== null);
            const mean = ok.reduce((t, v) => t + v.ms!, 0) / ok.length;
            const loss = p.points.reduce((t, v) => t + v.loss, 0) / p.points.length;
            const latest = node.latency.find((l) => l.probe_id === p.id);
            const failure = latest?.ms === null ? `现在：${latencyText(latest)}` : "";
            const summary = p.points.length > 0 && `${ok.length ? `平均 ${milliseconds(mean)} · ` : ""}丢包 ${loss.toFixed(loss > 0 && loss < 10 ? 1 : 0)}%`;
            const index = p.points.findIndex((v) => v.ts === hoverTs);
            return (
              <LineChart
                key={p.id}
                title={p.name}
                note={[summary, failure].filter(Boolean).join(" · ")}
                times={p.points.map((v) => v.ts)}
                from={data.from}
                to={data.to}
                step={data.step}
                format={milliseconds}
                series={[{ label: p.name, color: 1, values: p.points.map((v) => v.ms) }]}
                loss={p.points.map((v) => v.loss)}
                hover={index < 0 ? null : index}
                onHover={(i) => setHoverTs(i === null ? null : p.points[i]!.ts)}
              />
            );
          })}
        </ChartGrid>
      )}
      <p className="text-xs text-muted-foreground">
        每分钟测 4 次 TCP 连接耗时，图上每个点是 {stepLabel(data.step)}的平均值。红色刻度表示有丢包，越高越严重。
      </p>
    </>
  );
}

function System({ node }: { node: Node }) {
  const { host, metrics: m } = node;
  const loads = [m?.load1, m?.load5, m?.load15];
  const facts: [string, ReactNode][] = [
    ["主机名", host.hostname],
    ["系统", [host.platform || host.os, host.arch].filter(Boolean).join(" · ")],
    ["内核", host.kernel],
    ["虚拟化", host.virt],
    ["CPU", host.cpu_model && `${host.cpu_model}（${host.cpu_physical_cores ? `${host.cpu_physical_cores} 物理核心，` : ""}${host.cpu_cores} 逻辑核心）`],
    ["内存", m && m.mem_total > 0 && `${bytes(m.mem_used)} / ${bytes(m.mem_total)}`],
    ["交换分区", m && (m.swap_total > 0 ? `${bytes(m.swap_used)} / ${bytes(m.swap_total)}` : "未启用")],
    ["磁盘", m && m.disk_total > 0 && `${bytes(m.disk_used)} / ${bytes(m.disk_total)}`],
    ["负载（1 / 5 / 15 分钟）", loads.some((v) => typeof v === "number") && loads.map((v) => v?.toFixed(2) ?? "—").join(" / ")],
    ...(m?.gpus ?? []).map((g, i): [string, ReactNode] => [
      m!.gpus!.length > 1 ? `GPU ${i + 1}` : "GPU",
      [
        g.name,
        g.usage !== null && `使用率 ${g.usage.toFixed(0)}%`,
        g.mem_total > 0 && `显存 ${bytes(g.mem_used)} / ${bytes(g.mem_total)}`,
        g.temp !== null && `${g.temp.toFixed(0)} °C`,
      ].filter(Boolean).join(" · "),
    ]),
    ["CPU 温度", typeof m?.temp === "number" && `${m.temp.toFixed(0)} °C`],
    ["TCP / UDP 连接数", typeof m?.tcp === "number" && `${m.tcp} / ${m.udp ?? "—"}`],
    ["进程数", m?.processes],
    ["已运行", m && m.uptime > 0 && duration(m.uptime)],
    ["连接来源 IP", node.ip],
    ["地区", node.region && `${node.region}${node.region_source === "manual" ? "" : "（自动识别）"}`],
    ["agent 版本", host.agent_version],
    ["添加时间", dateTime(node.created_at)],
    ["最后在线", node.online ? "现在" : node.last_seen > 0 && dateTime(node.last_seen)],
  ];
  return (
    <Card className="p-5 md:p-6">
      <dl className="grid gap-x-6 gap-y-5 text-sm sm:grid-cols-2 xl:grid-cols-3">
        {facts.map(([label, value]) => (
          <div key={label} className="min-w-0">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd className="mt-0.5 font-medium wrap-anywhere tabular-nums">{value || "—"}</dd>
          </div>
        ))}
      </dl>
    </Card>
  );
}
