import type { ReactNode } from "react";
import { Card } from "@/components/ui/card";
import type { Node, PublicHardware } from "./api";
import { bytes, dateTime, duration } from "./format";

export function System({ node }: { node: Node }) {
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
    ["磁盘读写", node.disk_read_rate !== null && node.disk_write_rate !== null && `读 ${bytes(node.disk_read_rate)}/s · 写 ${bytes(node.disk_write_rate)}/s`],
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
    ["统计的网卡", host.nics ? `${host.nics}${m && m.net_rx_total + m.net_tx_total === 0 ? "（没有找到，请检查名称）" : ""}` : "自动选择"],
    ["连接来源 IP", node.ip],
    ["地区", node.region && `${node.region}${node.region_source === "manual" ? "" : "（自动识别）"}`],
    ["agent 版本", host.agent_version],
    ["添加时间", dateTime(node.created_at)],
    ["最后在线", node.online ? "现在" : node.last_seen > 0 && dateTime(node.last_seen)],
  ];
  return <Facts facts={facts} />;
}

/** 公开状态页的硬件详情。 */
export function Hardware({ hardware: h }: { hardware: PublicHardware }) {
  const used = (used: number | null, total: number | null) => used !== null && !!total && `${bytes(used)} / ${bytes(total)}`;
  return (
    <Facts
      facts={[
        ["CPU", h.cpu_model],
        ["架构", h.arch],
        ["虚拟化", h.virt],
        ["内存", used(h.mem_used, h.mem_total)],
        ["磁盘", used(h.disk_used, h.disk_total)],
        ["交换分区", h.swap_total === 0 ? "未启用" : used(h.swap_used, h.swap_total)],
        ["进程数", h.processes],
      ]}
    />
  );
}

function Facts({ facts }: { facts: [string, ReactNode][] }) {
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
