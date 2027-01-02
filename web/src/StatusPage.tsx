import { ArrowLeftIcon, ChevronRightIcon } from "lucide-react";
import { useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ApiError, api, type Node, type PublicNode, publicSource, type PublicShow, type PublicStatus, type StatusPageSettings } from "./api";
import { Empty, ErrorText, errorMessage, StatusDot, ThemeMenu } from "./common";
import { cn } from "@/lib/utils";
import { Actions, Command, Field, Toggle, useSubmit } from "./form";
import { bytes, daysUntil, expiryText, grouped, shortDuration, systemText } from "./format";
import { Meter, usage } from "./Meter";
import { GeoCredit } from "./Nodes";
import { Hardware } from "./NodeSystem";
import { type NodeTab, NodeTabs } from "./NodeTabs";
import { Section, SettingsPage } from "./SettingsPage";

/** 图表组件使用的节点数据；没有公开的字段保持为空。 */
function toNode(n: PublicNode): Node {
  const share = (v: number | null) => ({ used: v ?? 0, total: v === null ? 0 : 100 }); // 只公开了百分比
  const [mem, disk] = [share(n.mem), share(n.disk)];
  return {
    id: n.id ?? "",
    name: n.name,
    online: n.online,
    host: { hostname: "", os: "", platform: n.info?.os ?? "", arch: "", cpu_model: "", cpu_cores: n.info?.cpu_cores ?? 0, cpu_physical_cores: 0, kernel: "", virt: "", agent_version: "", nics: "" },
    created_at: 0,
    last_seen: 0,
    metrics: n.online
      ? {
          cpu: n.cpu, load1: null, load5: null, load15: null, swap_used: 0, swap_total: 0,
          mem_used: mem.used, mem_total: mem.total, disk_used: disk.used, disk_total: disk.total,
          net_rx_total: 0, net_tx_total: 0, uptime: n.uptime, tcp: n.tcp ?? null, udp: n.udp ?? null, processes: null, temp: null, gpus: null,
        }
      : null,
    sampled_at: 0,
    ip: "",
    latency: (n.latency ?? []).map((l) => ({ ...l, error: "", avg_1h: null, min_1h: null, max_1h: null, tail_1h: null, loss_1h: null })),
    rx_rate: n.rx_rate,
    tx_rate: n.tx_rate,
    disk_read_rate: n.disk_read_rate ?? null,
    disk_write_rate: n.disk_write_rate ?? null,
    meta: {
      group: n.group, note: "", public_note: n.note, region: "", tags: n.info?.tags ?? [], price: n.billing?.price ?? "", price_amount: 0, currency: "",
      cycle_days: 0, auto_renewal: n.billing?.auto_renewal ?? false, expires_on: n.billing?.expires_on ?? "", sort: 0, public: true,
      traffic_limit: n.traffic?.limit ?? 0, traffic_mode: n.traffic?.mode ?? "sum", reset_day: 1,
    },
    region: n.info?.region ?? "",
    region_source: n.info?.region_source ?? "",
    traffic_rx: n.traffic?.rx ?? 0,
    traffic_tx: n.traffic?.tx ?? 0,
    traffic_used: n.traffic?.used ?? 0,
    traffic_adjust: 0,
  };
}

/** 系统、到期日和价格；没有公开时为空。 */
function facts({ info, billing }: PublicNode): string {
  return [
    info?.os && systemText({ platform: info.os, cpu_cores: info.cpu_cores }),
    billing?.expires_on && expiryText(daysUntil(billing.expires_on)).replace(/后$/, "后到期"),
    billing?.price,
    billing?.auto_renewal && "自动续费",
  ].filter(Boolean).join(" · ");
}

function Tags({ info }: Pick<PublicNode, "info">) {
  if (!info?.region && !info?.tags.length) return null;
  return (
    <div className="flex flex-wrap gap-1.5">
      {info.region && <Badge variant="outline">{info.region}</Badge>}
      {info.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}
    </div>
  );
}

/** 地址 # 后面是节点编号，可以直接分享某个节点的详情。 */
function useSelected(): string {
  const read = () => location.hash.replace(/^#\/?/, "");
  const [id, setId] = useState(read);
  useEffect(() => {
    const update = () => {
      setId(read());
      window.scrollTo(0, 0);
    };
    addEventListener("hashchange", update);
    return () => removeEventListener("hashchange", update);
  }, []);
  return id;
}

/** 无需登录的公开状态页。 */
export function StatusPage() {
  const [data, setData] = useState<PublicStatus | null>(null);
  const [error, setError] = useState("");
  const selected = useSelected();

  useEffect(() => {
    let stopped = false;
    let timer: number | undefined;
    const load = async () => {
      try {
        const next = await api.publicStatus();
        if (stopped) return;
        setData(next);
        setError("");
        document.title = next.title;
      } catch (e) {
        if (stopped) return;
        if (e instanceof ApiError && e.status === 404) setData(null);
        setError(errorMessage(e));
      }
      timer = window.setTimeout(load, 5000); // 上一次完成后再计时，避免慢网络下请求堆积
    };
    load();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, []);

  if (!data)
    return <p className="grid min-h-svh place-items-center p-6 text-sm text-muted-foreground">{error || "加载中…"}</p>;
  if (selected) return <PublicDetail data={data} node={data.nodes.find((n) => n.id === selected)} failed={!!error} />;
  const online = data.nodes.filter((n) => n.online).length;
  const all = online === data.nodes.length;
  return (
    <main className="mx-auto grid max-w-6xl gap-6 p-4 py-8 md:p-8">
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">{data.title}</h1>
          <p className="mt-1.5 flex flex-wrap items-center gap-x-2 text-sm text-muted-foreground" role="status">
            <StatusDot online={all} />
            {all ? `${online} 个节点全部在线` : `${online} / ${data.nodes.length} 个节点在线`}
            {error && <span className="text-destructive">更新失败，正在重试</span>}
          </p>
        </div>
        <ThemeMenu />
      </div>
      {grouped(data.nodes, (n) => n.group).map(([group, nodes]) => (
        <section key={group} className="grid gap-3">
          {group && <h2 className="text-sm font-medium text-muted-foreground">{group}</h2>}
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(17rem,100%),1fr))] gap-4">
            {nodes.map((n, i) => (
              <li key={i} className="flex min-w-0">
                <Card className={cn("w-full min-w-0 gap-4 p-5", n.id && "relative transition-colors hover:border-foreground/30 has-[a:focus-visible]:ring-[3px] has-[a:focus-visible]:ring-ring/50")}>
                  <div>
                    <div className="flex items-center gap-2">
                      <StatusDot online={n.online} />
                      <h3 className="min-w-0 flex-1 truncate font-semibold" title={n.name}>
                        {/* 链接覆盖整张卡片 */}
                        {n.id ? <a href={`#${n.id}`} className="outline-none after:absolute after:inset-0">{n.name}</a> : n.name}
                      </h3>
                      <span className={n.online ? "text-xs text-success" : "text-xs font-medium text-destructive"}>{n.online ? "在线" : "离线"}</span>
                      {n.id && <ChevronRightIcon aria-hidden="true" className="-mr-1 size-4 text-muted-foreground" />}
                    </div>
                    {facts(n) && <p className="mt-1 text-xs text-muted-foreground">{facts(n)}</p>}
                    {n.note && <p className="mt-1 text-sm wrap-anywhere whitespace-pre-wrap text-muted-foreground">{n.note}</p>}
                  </div>
                  <Tags info={n.info} />
                  {n.online && (
                    <>
                      <div className="grid gap-2.5">
                        <Meter label="CPU" percent={n.cpu} detail="" />
                        <Meter label="内存" percent={n.mem} detail={usage(n.hardware?.mem_used ?? 0, n.hardware?.mem_total ?? 0).detail} />
                        <Meter label="磁盘" percent={n.disk} detail={usage(n.hardware?.disk_used ?? 0, n.hardware?.disk_total ?? 0).detail} />
                      </div>
                      <p className="mt-auto text-xs text-muted-foreground tabular-nums">
                        ↓ {bytes(n.rx_rate)}/s · ↑ {bytes(n.tx_rate)}/s
                        {n.uptime > 0 && ` · 已运行 ${shortDuration(n.uptime)}`}
                      </p>
                    </>
                  )}
                </Card>
              </li>
            ))}
          </ul>
        </section>
      ))}
      <GeoCredit nodes={data.nodes.map(toNode)} />
    </main>
  );
}

function PublicDetail({ data, node, failed }: { data: PublicStatus; node: PublicNode | undefined; failed: boolean }) {
  const { show } = data;
  const all: [boolean, NodeTab][] = [[show.metrics || show.conns || show.disk_io, "performance"], [show.latency, "latency"], [show.traffic, "traffic"], [show.hardware, "hardware"]];
  const tabs = all.filter(([on]) => on).map(([, tab]) => tab);
  return (
    <main className="mx-auto grid max-w-6xl grid-cols-1 gap-6 p-4 py-8 md:p-8">
      <div className="flex items-center justify-between gap-4">
        <Button asChild variant="ghost" size="sm" className="-ml-2 min-w-0"><a href="#"><ArrowLeftIcon /><span className="truncate">{data.title}</span></a></Button>
        <ThemeMenu />
      </div>
      {!node ? (
        <Empty title="没有找到这个节点">它可能已被删除，或不再公开。</Empty>
      ) : (
        <>
          <div className="grid gap-2">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="mr-1 text-2xl font-semibold tracking-tight wrap-anywhere">{node.name}</h1>
              <Badge variant="outline" className={node.online ? undefined : "text-destructive"}><StatusDot online={node.online} />{node.online ? "在线" : "离线"}</Badge>
              <Tags info={node.info} />
              {failed && <span className="text-sm text-destructive">更新失败，正在重试</span>}
            </div>
            <p className="text-sm text-muted-foreground">
              {[facts(node), node.uptime > 0 && `已运行 ${shortDuration(node.uptime)}`].filter(Boolean).join(" · ")}
            </p>
            {node.note && <p className="text-sm wrap-anywhere whitespace-pre-wrap text-muted-foreground">{node.note}</p>}
          </div>
          <NodeTabs key={node.id} node={toNode(node)} tabs={tabs} source={publicSource} hardware={node.hardware && <Hardware hardware={node.hardware} />} />
          <GeoCredit nodes={[toNode(node)]} />
        </>
      )}
    </main>
  );
}

const SHOW: [keyof PublicShow, string, string][] = [
  ["metrics", "性能图表", "CPU、内存、磁盘、网速和负载的历史，最长 90 天"],
  ["conns", "连接数图表", "TCP 和 UDP 连接数的历史。只有数量，不含连接的地址"],
  ["disk_io", "磁盘读写图表", "磁盘读写速度的历史，需要 0.6 或更新的 agent"],
  ["latency", "延迟图表", "延迟和丢包的历史。目标名称会公开，地址和端口不会"],
  ["traffic", "流量统计", "每日流量、本周期用量和上限"],
  ["info", "系统、地区和标签", "操作系统、CPU 核心数、地区和标签"],
  ["hardware", "硬件详情", "CPU 型号、架构、虚拟化、进程数，以及内存、磁盘和交换分区的容量与用量。不含内核版本"],
  ["billing", "到期日和价格", "到期日、价格和是否自动续费"],
];

export function StatusSettings({ publicCount }: { publicCount: number }) {
  const [settings, setSettings] = useState<StatusPageSettings | null>(null);
  const [loadError, setLoadError] = useState("");
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    api.statusPage().then(setSettings, (e) => setLoadError(errorMessage(e)));
  }, []);
  const { busy, error, submit } = useSubmit(async (form) => {
    const next = { enabled: form.has("enabled"), title: String(form.get("title")), show: Object.fromEntries(SHOW.map(([key]) => [key, form.has(key)])) as unknown as PublicShow };
    await api.saveStatusPage(next);
    setSettings(next);
    setSaved(true);
  });
  return (
    <SettingsPage description="任何人无需登录即可查看。默认只显示名称、分组、在线状态、资源占用、网速、运行时间和公开备注，其他内容由你选择。">
      <ErrorText>{loadError}</ErrorText>
      {settings && (
        <Section
          title="公开状态页"
          description={
            <span className={publicCount ? undefined : "text-warning"}>
              {publicCount ? `已选择公开 ${publicCount} 个节点。` : "还没有公开任何节点。"}在节点的“编辑”里可以更改。
            </span>
          }
        >
          <form onSubmit={submit} onChange={() => setSaved(false)} className="grid gap-5">
            <Toggle name="enabled" label="开启公开状态页" defaultChecked={settings.enabled} />
            <Field label="标题">
              <Input name="title" defaultValue={settings.title} maxLength={64} required />
            </Field>
            <fieldset className="grid gap-4 border-t pt-5">
              <legend className="sr-only">额外公开的内容</legend>
              <div className="grid gap-1">
                <p className="text-sm font-medium">额外公开的内容</p>
                <p className="text-xs text-muted-foreground">对所有公开的节点生效。主机名、IP、内核版本、私有备注和监测目标的地址始终不公开。</p>
              </div>
              {SHOW.map(([key, label, hint]) => <Toggle key={key} name={key} label={label} hint={hint} defaultChecked={settings.show[key]} />)}
            </fieldset>
            {settings.enabled && <Command text={`${location.origin}/status`} />}
            {error}
            <Actions>
              {saved && <span role="status" className="mr-2 text-sm text-success">已保存</span>}
              {settings.enabled && <Button asChild variant="outline"><a href="/status" target="_blank" rel="noreferrer">打开状态页</a></Button>}
              <Button disabled={busy}>保存</Button>
            </Actions>
          </form>
        </Section>
      )}
    </SettingsPage>
  );
}
