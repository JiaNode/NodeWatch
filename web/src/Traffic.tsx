import { type KeyboardEvent, type PointerEvent, useEffect, useRef, useState } from "react";
import { api, type HistorySource, type Node, type TrafficHistory } from "./api";
import { bytes } from "./format";
import { niceMax } from "./LineChart";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Progress } from "@/components/ui/progress";
import { cn } from "@/lib/utils";
import { ChartCard, ChartTip } from "./ChartCard";
import { ErrorText, errorMessage, Segmented } from "./common";
import { DataTable } from "./DataTable";
import { Actions, Field, Modal, useSubmit } from "./form";
import { usage } from "./Meter";

const MODES = { sum: "上行 + 下行", out: "仅上行", max: "取较大的一项" };
const HEIGHT = 260;
const M = { top: 8, right: 4, bottom: 22, left: 62 };
const short = (day: string) => day.slice(5).replace("-", "/").replace(/^0/, "").replace("/0", "/");

export function TrafficPanel({ node, table, source = api }: { node: Node; table: boolean; source?: HistorySource }) {
  const [days, setDays] = useState(30);
  const [data, setData] = useState<TrafficHistory | null>(null);
  const [error, setError] = useState("");
  const [correcting, setCorrecting] = useState(false);
  useEffect(() => {
    let current = true;
    const load = () =>
      source.traffic(node.id, days).then(
        (d) => {
          if (!current) return;
          setData(d);
          setError("");
        },
        (e) => current && setError(errorMessage(e)),
      );
    load();
    const timer = setInterval(load, 60_000);
    return () => {
      current = false;
      clearInterval(timer);
    };
  }, [node.id, days]);

  if (!data) return error ? <ErrorText>{error}</ErrorText> : <p className="text-sm text-muted-foreground">加载中…</p>;
  const total = (key: "rx" | "tx") => data.days.reduce((t, d) => t + d[key], 0);
  const { traffic_limit: limit, traffic_mode: mode } = node.meta;
  const used = usage(node.traffic_used, limit);
  return (
    <>
      <ErrorText>{error}</ErrorText>
      <Card className="gap-3 p-5">
        <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1">
          <h2 className="font-semibold">本周期</h2>
          <span className="text-sm text-muted-foreground tabular-nums">
            {limit > 0 ? `已用 ${used.detail}（${used.percent!.toFixed(0)}%）` : `已用 ${bytes(node.traffic_used)}，未设置上限`}
          </span>
        </div>
        {limit > 0 && (
          <Progress
            value={Math.min(used.percent!, 100)}
            aria-label="本周期流量"
            className={cn("bg-primary/12", used.percent! >= 100 ? "*:data-[slot=progress-indicator]:bg-destructive" : used.percent! >= 80 && "*:data-[slot=progress-indicator]:bg-warning-mark")}
          />
        )}
        <p className="text-sm text-muted-foreground tabular-nums">
          从 {data.period_start} 开始，{data.next_reset} 重置 · ↓ {bytes(node.traffic_rx)} · ↑ {bytes(node.traffic_tx)}
          {(limit > 0 || mode !== "sum") && ` · 计费方式：${MODES[mode]}`}
          {limit > 0 && ` · 剩余 ${bytes(Math.max(limit - node.traffic_used, 0))}`}
        </p>
        {source === api && (
          <div className="flex flex-wrap items-center gap-3">
            <Button variant="outline" size="sm" onClick={() => setCorrecting(true)}>校正已用流量</Button>
            {node.traffic_adjust !== 0 && (
              <span className="text-sm text-muted-foreground tabular-nums">已校正：比实际统计{node.traffic_adjust > 0 ? "多" : "少"} {bytes(Math.abs(node.traffic_adjust))}，下次重置后失效</span>
            )}
          </div>
        )}
        {correcting && <Correct node={node} onClose={() => setCorrecting(false)} />}
      </Card>
      <Segmented label="天数" value={days} onChange={setDays} options={[30, 90, 365].map((d) => ({ value: d, label: d === 365 ? "1 年" : `${d} 天` }))} />
      {table ? (
        <DataTable head={["日期", "下行", "上行", "合计"]} rows={[...data.days].reverse().map((d) => [d.day, bytes(d.rx), bytes(d.tx), bytes(d.rx + d.tx)])} />
      ) : (
        <DailyBars days={data.days} />
      )}
      <p className="text-xs text-muted-foreground">
        这 {data.days.length} 天合计：下行 {bytes(total("rx"))}，上行 {bytes(total("tx"))}。日期按面板所在时区划分，约有 1 分钟延迟。
      </p>
    </>
  );
}

const GB = 1024 ** 3;

function Correct({ node, onClose }: { node: Node; onClose: () => void }) {
  const [clearing, setClearing] = useState(false);
  const [clearError, setClearError] = useState("");
  const clear = async () => {
    setClearing(true);
    try {
      await api.clearTrafficCorrection(node.id);
      onClose();
    } catch (e) {
      setClearError(errorMessage(e));
      setClearing(false);
    }
  };
  const { busy, error, submit } = useSubmit(async (form) => {
    await api.correctTraffic(node.id, Math.round(Number(form.get("used")) * Number(form.get("unit"))));
    onClose();
  });
  return (
    <Modal title="校正已用流量" description="填写服务商后台现在显示的本周期已用流量，之后的流量在此基础上继续累加。" onClose={onClose}>
      <form onSubmit={submit} className="grid gap-5">
        <div className="grid grid-cols-[1fr_6rem] gap-4">
          <Field label="已用流量" hint={`按“${MODES[node.meta.traffic_mode]}”计算，面板目前显示 ${bytes(node.traffic_used)}`}>
            <Input name="used" type="number" inputMode="decimal" min={0} step="any" required defaultValue={+(node.traffic_used / GB).toFixed(2)} />
          </Field>
          <Field label="单位">
            <NativeSelect name="unit" defaultValue={GB}>
              <NativeSelectOption value={GB}>GB</NativeSelectOption>
              <NativeSelectOption value={GB * 1024}>TB</NativeSelectOption>
            </NativeSelect>
          </Field>
        </div>
        <p className="text-sm text-muted-foreground">只影响本周期用量和流量提醒，不改动每日流量图。下次重置、修改重置日或计费方式后失效。</p>
        {error}
        <ErrorText>{clearError}</ErrorText>
        <Actions>
          {node.traffic_adjust !== 0 && <Button variant="outline" type="button" className="mr-auto" disabled={busy || clearing} onClick={clear}>取消校正</Button>}
          <Button type="button" variant="outline" onClick={onClose}>关闭</Button>
          <Button disabled={busy || clearing}>保存</Button>
        </Actions>
      </form>
    </Modal>
  );
}

function DailyBars({ days }: { days: TrafficHistory["days"] }) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(600);
  const [hover, setHover] = useState<number | null>(null);
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => entry && setWidth(entry.contentRect.width));
    observer.observe(box.current!);
    return () => observer.disconnect();
  }, []);
  const max = niceMax(Math.max(0, ...days.map((d) => d.rx + d.tx)), true);
  const bottom = HEIGHT - M.bottom;
  const slot = Math.max(width - M.left - M.right, 1) / days.length;
  const bar = Math.max(Math.min(slot * 0.7, 28), 1);
  const x = (i: number) => M.left + slot * (i + 0.5);
  const h = (v: number) => (v / max) * (bottom - M.top);
  const ticks = width < 420 ? 3 : 6;
  const labels = [...new Set(Array.from({ length: ticks }, (_, i) => Math.round(((days.length - 1) * i) / (ticks - 1))))];
  const onPointer = (event: PointerEvent<HTMLDivElement>) => {
    const px = event.clientX - event.currentTarget.getBoundingClientRect().left - M.left;
    setHover(Math.min(Math.max(Math.floor(px / slot), 0), days.length - 1));
  };
  const onKey = (event: KeyboardEvent) => {
    const delta = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!delta) return;
    event.preventDefault();
    setHover(Math.min(Math.max((hover ?? days.length) + delta, 0), days.length - 1));
  };
  const current = hover === null ? undefined : days[hover];
  return (
    <ChartCard title="每日流量" keys={[["下行", 1], ["上行", 2]]}>
      <div
        ref={box}
        className="plot relative rounded-md outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
        style={{ height: HEIGHT }}
        tabIndex={0}
        role="group"
        aria-label="每日流量柱状图，用左右方向键查看各天"
        onPointerMove={onPointer}
        onPointerLeave={() => setHover(null)}
        onBlur={() => setHover(null)}
        onKeyDown={onKey}
      >
        <svg className="absolute inset-0 block" width={width} height={HEIGHT} aria-hidden="true">
          {[0, 0.5, 1].map((f) => (
            <g key={f}>
              <line className="grid-line" x1={M.left} x2={width - M.right} y1={bottom - h(max * f)} y2={bottom - h(max * f)} />
              <text x={M.left - 8} y={bottom - h(max * f) + 4} textAnchor="end">
                {bytes(max * f)}
              </text>
            </g>
          ))}
          {labels.map((i, n) => (
            <text key={i} x={n === 0 ? M.left : n === labels.length - 1 ? width - M.right : x(i)} y={HEIGHT - 5} textAnchor={n === 0 ? "start" : n === labels.length - 1 ? "end" : "middle"}>
              {short(days[i]!.day)}
            </text>
          ))}
          {days.map((d, i) => {
            const dim = hover !== null && hover !== i ? " dim" : "";
            const rx = h(d.rx);
            const tx = h(d.tx);
            const gap = rx > 3 && tx > 3 ? 2 : 0; // 两段之间留缝，不只靠颜色区分
            return (
              <g key={d.day}>
                <rect className={`bar s1${dim}`} x={x(i) - bar / 2} width={bar} y={bottom - rx} height={rx} />
                <rect className={`bar s2${dim}`} x={x(i) - bar / 2} width={bar} y={bottom - rx - tx} height={Math.max(tx - gap, 0)} />
              </g>
            );
          })}
        </svg>
        {current && (
          <ChartTip
            title={current.day}
            x={x(hover!)}
            width={width}
            rows={[
              { value: bytes(current.rx), label: "下行", color: 1 },
              { value: bytes(current.tx), label: "上行", color: 2 },
            ]}
          />
        )}
      </div>
    </ChartCard>
  );
}
