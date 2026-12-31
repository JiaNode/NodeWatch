import { memo, useEffect, useMemo, useState } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { load, store } from "@/lib/storage";
import { cn } from "@/lib/utils";
import { api, type HistorySource, type LatencyHistory, type Node } from "./api";
import { ChartGrid, ChartSkeleton } from "./ChartCard";
import { Empty, ErrorText } from "./common";
import { DataTable } from "./DataTable";
import { latencyText, milliseconds, spanText } from "./format";
import { SinceNote, stepLabel, useRange } from "./History";
import { LatencyChart, type Line, Swatch } from "./LatencyChart";
import { LineChart, linePath, timeLabel } from "./LineChart";
import { TimeBrush } from "./TimeBrush";

export type LatencyMode = "merged" | "split";
type Probe = LatencyHistory["probes"][number];

const lossText = (v: number) => `${v.toFixed(v > 0 && v < 10 ? 1 : 0)}%`;

/** 平滑时前后各取几个点：总时长约为所看时段的 1/24，因此放大后仍能看到细节。 */
const reach = (span: number, step: number) => Math.max(1, Math.round(span / 48 / step));

/** 中位数平滑：偶发的尖峰不影响结果，持续升高才会抬高。没有数据的时间点保持为空。 */
function median(points: Probe["points"], half: number): (number | null)[] {
  return points.map((p, i) => {
    if (p.ms === null) return null;
    const near: number[] = [];
    for (let k = i; k >= 0 && p.ts - points[k]!.ts <= half; k--) if (points[k]!.ms !== null) near.push(points[k]!.ms!);
    for (let k = i + 1; k < points.length && points[k]!.ts - p.ts <= half; k++) if (points[k]!.ms !== null) near.push(points[k]!.ms!);
    near.sort((a, b) => a - b);
    const mid = near.length >> 1;
    return near.length % 2 ? near[mid]! : (near[mid - 1]! + near[mid]!) / 2;
  });
}

/** 颜色按目标的顺序固定，隐藏其他目标时不会改变。 */
function toLines(data: LatencyHistory, half: number): Line[] {
  return data.probes.map((p, i) => ({
    id: p.id,
    name: p.name,
    color: (i % 8) + 1,
    dashed: i >= 8,
    times: p.points.map((v) => v.ts),
    raw: p.points.map((v) => v.ms),
    smooth: median(p.points, half),
    loss: p.points.map((v) => v.loss),
  }));
}

function crop(line: Line, from: number, to: number): Line {
  const keep = <T,>(list: T[]) => list.filter((_, i) => line.times[i]! >= from && line.times[i]! <= to);
  return { ...line, times: keep(line.times), raw: keep(line.raw), smooth: keep(line.smooth), loss: keep(line.loss) };
}

/** 本机记住隐藏了哪些目标，新添加的目标默认显示。 */
const HIDDEN = "nodewatch.latency-hidden";
function loadHidden(): Set<number> {
  try {
    return new Set((localStorage.getItem(HIDDEN) ?? "").split(",").filter(Boolean).map(Number));
  } catch {
    return new Set();
  }
}

/** 所选时段的数据；比总范围的精度更细时才采用。 */
function useDetail(source: HistorySource, id: string, data: LatencyHistory | null, first: number, from: number, to: number, zoomed: boolean) {
  const [detail, setDetail] = useState<LatencyHistory | null>(null);
  const [failed, setFailed] = useState(false);
  const wanted = zoomed && data !== null && data.step > 60;
  useEffect(() => {
    setFailed(false);
    if (!wanted) return;
    let current = true;
    // 拖动停下后再请求。两侧多取一点，让边缘的平滑也有依据。
    const timer = setTimeout(async () => {
      const pad = Math.ceil((to - from) / 40);
      try {
        const next = await source.latency(id, Math.max(from - pad, first), Math.min(to + pad, data.to));
        if (current) setDetail(next);
      } catch {
        if (current) setFailed(true);
      }
    }, 250);
    return () => {
      current = false;
      clearTimeout(timer);
    };
    // data 每分钟更新，只有选中的时段变化才需要重新请求
  }, [id, wanted, from, to]);
  const usable = wanted && detail !== null && detail.step < data.step && detail.from <= from && detail.to >= to - 120;
  return { detail: usable ? detail : null, failed };
}

export function LatencyPanel({ node, range, table, mode, source = api }: { node: Node; range: number; table: boolean; mode: LatencyMode; source?: HistorySource }) {
  const { data, since, stale, error } = useRange<LatencyHistory>(
    range,
    (from, to) => source.latency(node.id, from, to),
    (d) => {
      const starts = d.probes.flatMap((p) => p.points.slice(0, 1).map((v) => v.ts));
      return starts.length ? Math.min(...starts) : undefined;
    },
    node.id,
  );
  // end 为 Infinity 表示一直跟到最新
  const [picked, setPicked] = useState<{ start: number; end: number } | null>(null);
  const [hidden, setHidden] = useState(loadHidden);
  const [smooth, setSmooth] = useState(() => load("latency-smooth", ["on", "off"]) === "on");
  const [hot, setHot] = useState<number | null>(null);
  // 各目标的时间点可能不同，按时间而不是序号同步准线
  const [hoverTs, setHoverTs] = useState<number | null>(null);
  useEffect(() => setPicked(null), [range]);

  // 最短可选时长：太短时图上只剩几个点；7 天以前只有 15 分钟的精度
  const first = data ? Math.max(data.from, data.to - range) : 0; // 服务端会把 from 向前对齐到整点
  const outer = data ? data.to - first : range;
  const min = outer < 2 * 3600 ? 600 : outer < 8 * 86400 ? 1800 : 6 * 3600;
  let from = first;
  let to = data?.to ?? 0;
  if (data && picked) {
    const [start, end] = [Math.max(picked.start, from), Math.min(picked.end, to)];
    // 选中的时段随时间推移移出总范围后，回到完整范围
    if (end - start >= min / 2) [from, to] = [start, end];
  }
  const zoomed = data !== null && (from > first || to < data.to);
  const { detail, failed } = useDetail(source, node.id, data, first, from, to, zoomed);
  const shown = detail ?? data;
  const k = shown ? reach(to - from, shown.step) : 1;

  const lines = useMemo(() => (shown ? toLines(shown, k * shown.step).map((l) => crop(l, from, to)) : []), [shown, k, from, to]);
  const overview = useMemo(() => (data ? toLines(data, reach(data.to - first, data.step) * data.step).map((l) => crop(l, first, data.to)) : []), [data, first]);
  const visible = useMemo(() => lines.filter((l) => !hidden.has(l.id)), [lines, hidden]);
  const mini = useMemo(
    () =>
      overview
        .filter((l) => mode === "split" || table || !hidden.has(l.id))
        .map((l) =>
          l.times.flatMap((ts, i): [number, number | null][] => {
            const gap = i > 0 && ts - l.times[i - 1]! > data!.step * 1.5;
            return gap ? [[ts, null], [ts, l.smooth[i]!]] : [[ts, l.smooth[i]!]];
          }),
        ),
    [overview, hidden, mode, table],
  );

  if (!data || !shown) return error ? <ErrorText>{error}</ErrorText> : <ChartSkeleton />;
  if (!data.probes.length)
    return (
      <Empty title="这个节点还没有监测目标">
        {source === api && "添加目标后，节点会每分钟测量一次延迟和丢包。"}
        {source === api && <Button asChild variant="outline" className="mt-4 flex"><a href="#/probes">去添加</a></Button>}
      </Empty>
    );

  const hide = (next: Set<number>) => {
    setHidden(next);
    store("latency-hidden", [...next].join(","));
  };
  const toggle = (id: number) => {
    const next = new Set(hidden);
    if (!next.delete(id)) next.add(id);
    hide(next);
  };
  const allShown = visible.length === lines.length;
  const brush = (className: string) => (
    <TimeBrush
      from={first}
      to={data.to}
      start={from}
      end={to}
      min={Math.min(min, data.to - first)}
      lines={mini}
      onChange={(start, end) => setPicked(start <= first && end >= data.to ? null : { start, end: end >= data.to ? Infinity : end })}
      className={className}
    />
  );
  const times = [...new Set(lines.flatMap((l) => l.times))].sort((a, b) => b - a);
  const merged = !table && mode === "merged";
  return (
    <>
      <ErrorText>{error}</ErrorText>
      <SinceNote since={since} />
      {!merged && <Card className="p-5">{brush("px-3")}</Card>}
      {table ? (
        <DataTable
          head={["时间", ...lines.map((l) => l.name)]}
          rows={times.map((ts) => [
            timeLabel(ts, 0, true),
            ...lines.map((l) => {
              const i = l.times.indexOf(ts);
              if (i < 0) return "—";
              const [ms, loss] = [l.raw[i]!, l.loss[i]!];
              return ms === null ? "全部失败" : milliseconds(ms) + (loss > 0 ? `（丢包 ${loss.toFixed(0)}%）` : "");
            }),
          ])}
        />
      ) : merged ? (
        <Card className={cn("min-w-0 gap-4 p-5 transition-opacity", stale && "opacity-60")}>
          <div className="flex flex-wrap items-baseline gap-x-3">
            <h2 className="text-sm font-semibold">延迟对比</h2>
            <span className="text-sm text-muted-foreground" aria-live="polite">显示 {visible.length} / {lines.length} 个目标</span>
          </div>
          <div role="group" aria-label="筛选监测目标" className="flex flex-wrap gap-1.5">
            {lines.length > 1 && (
              <Button variant="ghost" size="sm" className="px-2 text-muted-foreground" onClick={() => hide(allShown ? new Set([...hidden, ...lines.map((l) => l.id)]) : new Set([...hidden].filter((id) => !lines.some((l) => l.id === id))))}>
                {allShown ? "全部隐藏" : "全部显示"}
              </Button>
            )}
            {lines.map((l) => (
              <Button
                key={l.id}
                variant="outline"
                size="sm"
                aria-pressed={!hidden.has(l.id)}
                className={cn("max-w-full", hidden.has(l.id) && "border-dashed text-muted-foreground [&_svg]:opacity-35", l.id === hot && "border-foreground")}
                onClick={() => toggle(l.id)}
                onPointerEnter={() => setHot(l.id)}
                onPointerLeave={() => setHot(null)}
              >
                <Swatch line={l} />
                <span className="truncate">{l.name}</span>
              </Button>
            ))}
          </div>
          <LineKey
            smooth={smooth}
            step={shown.step}
            half={k * shown.step}
            onSmooth={(on) => {
              setSmooth(on);
              store("latency-smooth", on ? "on" : "off");
            }}
          />
          <LatencyChart lines={visible} from={from} to={to} step={shown.step} smooth={smooth} hot={hot} onHot={setHot} />
          {brush("pl-[58px] pr-[10px]")}
          <Stats node={node} lines={lines} overview={overview} hidden={hidden} hot={hot} onHot={setHot} from={from} to={to} range={[first, data.to]} step={data.step} />
        </Card>
      ) : (
        <ChartGrid stale={stale}>
          {lines.map((l) => {
            const s = stats(l);
            const latest = node.latency.find((v) => v.probe_id === l.id);
            const failure = latest?.ms === null ? `现在：${latencyText(latest)}` : "";
            const index = hoverTs === null ? -1 : l.times.indexOf(hoverTs);
            return (
              <LineChart
                key={l.id}
                title={l.name}
                note={[s.avg !== null && `平均 ${milliseconds(s.avg)}`, s.loss !== null && `丢包 ${lossText(s.loss)}`, failure].filter(Boolean).join(" · ")}
                times={l.times}
                from={from}
                to={to}
                step={shown.step}
                format={milliseconds}
                series={[{ label: l.name, color: 1, values: l.raw }]}
                loss={l.loss}
                hover={index < 0 ? null : index}
                onHover={(i) => setHoverTs(i === null ? null : l.times[i]!)}
              />
            );
          })}
        </ChartGrid>
      )}
      <p className="text-xs text-muted-foreground">
        每分钟测 4 次 TCP 连接耗时，当前每个点是 {stepLabel(shown.step)}的平均值。
        {zoomed ? "" : shown.step > 60 && "缩短时间范围后会显示更细的数据；7 天以前最细为 15 分钟。"}
        {failed && "更细的数据读取失败，当前显示的精度较低。"}
        {!table && mode === "split" && "红色刻度表示有丢包，越高越严重。"}
      </p>
    </>
  );
}

/** 说明粗线和细线分别是什么，并可关闭平滑。 */
function LineKey({ smooth, step, half, onSmooth }: { smooth: boolean; step: number; half: number; onSmooth: (on: boolean) => void }) {
  const sample = (width: number, opacity: number) => (
    <svg width="24" height="12" viewBox="0 0 24 12" className="mt-0.5 shrink-0 text-foreground" aria-hidden="true">
      <path d={width > 1 ? "M1 7C7 7 9 5 13 5S19 6 23 6" : "M1 8L5 6L8 9L11 1L14 8L18 5L23 7"} fill="none" stroke="currentColor" strokeWidth={width} strokeLinecap="round" opacity={opacity} />
    </svg>
  );
  return (
    <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-3 rounded-lg bg-muted/50 px-3 py-2.5">
      <ul className="grid min-w-0 flex-1 basis-72 gap-1 text-xs text-muted-foreground">
        {smooth && (
          <li className="flex gap-2">
            {sample(2.5, 1)}
            <span><strong className="font-medium text-foreground">粗线：整体走势</strong>，取每个时间点前后各 {spanText(half)}的中位数，偶尔的尖峰不会影响它</span>
          </li>
        )}
        <li className="flex gap-2">
          {sample(1, smooth ? 0.6 : 1)}
          <span>
            <strong className="font-medium text-foreground">{smooth ? "细线：实测数据" : "线条：实测数据"}</strong>，每个点是 {spanText(step)}的平均值，能看到短暂波动
            {smooth && "；悬浮框和表格的数字都取自细线"}
          </span>
        </li>
      </ul>
      <Label className="h-5 shrink-0 text-sm font-normal"><Switch checked={smooth} onCheckedChange={onSmooth} />平滑</Label>
    </div>
  );
}

function stats(line: Line): { avg: number | null; max: number | null; loss: number | null } {
  const ok = line.raw.filter((v): v is number => v !== null);
  return {
    avg: ok.length ? ok.reduce((a, b) => a + b, 0) / ok.length : null,
    max: ok.length ? Math.max(...ok) : null,
    loss: line.loss.length ? line.loss.reduce((a, b) => a + b, 0) / line.loss.length : null,
  };
}

const COLUMNS = [["name", "监测目标"], ["now", "现在"], ["avg", "平均"], ["max", "最高"], ["loss", "丢包"]] as const;
type Column = (typeof COLUMNS)[number][0];

const Stats = memo(function Stats(props: {
  node: Node;
  lines: Line[];
  overview: Line[];
  hidden: Set<number>;
  hot: number | null;
  onHot: (id: number | null) => void;
  from: number;
  to: number;
  range: [number, number];
  /** overview 的精度 */
  step: number;
}) {
  const [sort, setSort] = useState<{ by: Column; down: boolean }>({ by: "name", down: false });
  const rows = props.lines.map((line, index) => {
    const latest = props.node.latency.find((l) => l.probe_id === line.id);
    return { line, index, latest, now: latest?.ms ?? null, ...stats(line) };
  });
  // “监测目标”按添加顺序排列；没有数据的始终排在最后
  if (sort.by === "name") {
    if (sort.down) rows.reverse();
  } else {
    const by = sort.by;
    rows.sort((a, b) => (a[by] === null || b[by] === null ? Number(a[by] === null) - Number(b[by] === null) : (a[by] - b[by]) * (sort.down ? -1 : 1)));
  }
  const [start, end] = props.range;
  const x = (ts: number) => ((ts - start) / (end - start)) * 180;
  const zoomed = props.from > start || props.to < end;
  const text = (v: number | null) => (v === null ? "—" : milliseconds(v));
  return (
    <div className="-mx-5 -mb-5 border-t">
      <Table className="tabular-nums">
        <TableHeader>
          <TableRow>
            {COLUMNS.map(([key, label], i) => (
              <TableHead key={key} aria-sort={sort.by === key ? (sort.down ? "descending" : "ascending") : undefined} className={i ? "text-right" : "pl-5"}>
                <button
                  type="button"
                  className={cn("rounded-sm outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50", sort.by !== key && "text-muted-foreground")}
                  onClick={() => setSort({ by: key, down: sort.by === key ? !sort.down : key !== "name" })}
                >
                  {label}{sort.by === key && (key !== "name" || sort.down) ? (sort.down ? " ↓" : " ↑") : ""}
                </button>
              </TableHead>
            ))}
            <TableHead className="pr-5 text-right text-muted-foreground">总范围走势（红色为丢包）</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map(({ line, latest, now, avg, max, loss }) => {
            const all = props.overview.find((l) => l.id === line.id);
            const ok = all?.raw.filter((v): v is number => v !== null) ?? [];
            const low = Math.min(...ok);
            const height = Math.max(Math.max(...ok) - low, low * 0.3, 1);
            const failed = latest?.ms === null;
            return (
              <TableRow
                key={line.id}
                className={cn(props.hidden.has(line.id) && "text-muted-foreground", line.id === props.hot && "bg-muted/50 font-medium")}
                onPointerEnter={() => props.onHot(line.id)}
                onPointerLeave={() => props.onHot(null)}
              >
                <TableCell className="pl-5"><span className="flex items-center gap-2"><Swatch line={line} /><span className="max-w-56 truncate">{line.name}</span></span></TableCell>
                <TableCell className={cn("text-right", failed && "text-destructive")}>{failed ? latencyText(latest!) : text(now)}</TableCell>
                <TableCell className="text-right">{text(avg)}</TableCell>
                <TableCell className="text-right">{text(max)}</TableCell>
                <TableCell className={cn("text-right", loss !== null && loss >= 1 && "text-destructive")}>{loss === null ? "—" : lossText(loss)}</TableCell>
                <TableCell className="pr-5">
                  <svg width="180" height="28" className={`s${line.color} ml-auto block`} aria-hidden="true">
                    {zoomed && <rect x={x(props.from)} width={x(props.to) - x(props.from)} height="28" className="fill-muted" />}
                    {all && ok.length > 0 && (
                      <path d={linePath(all.times, all.raw, props.step, x, (v) => 20 - ((v - low) / height) * 18)} fill="none" stroke="var(--series)" strokeWidth="1.2" strokeLinejoin="round" />
                    )}
                    {all?.loss.map((v, i) => v > 0 && <rect key={i} x={x(all.times[i]!)} y="23" width="1.5" height="5" className="fill-destructive" />)}
                  </svg>
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
    </div>
  );
});
