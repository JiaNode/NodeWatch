import { type KeyboardEvent, type PointerEvent, useRef, useState } from "react";
import { cn } from "@/lib/utils";
import { milliseconds } from "./format";
import { linePath, timeLabel, useWidth } from "./LineChart";

export interface Line {
  id: number;
  name: string;
  /** 颜色序号 1–8；超过 8 个目标时重复使用并改为虚线 */
  color: number;
  dashed: boolean;
  times: number[];
  raw: (number | null)[];
  smooth: (number | null)[];
  loss: number[];
}

const HEIGHT = 320;
const M = { top: 10, right: 10, bottom: 24, left: 58 };
const STEPS = [0.25, 0.5, 1, 2, 5, 10, 20, 25, 50, 75, 100, 150, 200, 250, 500, 1000, 2000, 5000];

/** 纵轴：分 4 格。所有数值都远离 0 时不从 0 开始，让差别更明显。 */
function axis(low: number, high: number): { base: number; step: number } {
  const pick = (base: number) => STEPS.find((s) => s * 4 >= high - base) ?? Math.ceil((high - base) / 4);
  let base = 0;
  let step = pick(0);
  if (low <= high * 0.2) return { base, step };
  for (let i = 0; i < 4; i++) {
    base = Math.floor(low / step) * step;
    step = pick(base);
  }
  // 步长变化后重新对齐，并保证最高值仍在图内
  base = Math.floor(low / step) * step;
  while (base + step * 4 < high) step = STEPS.find((s) => s > step) ?? step * 2;
  return { base, step };
}

export function Swatch({ line }: { line: Pick<Line, "color" | "dashed"> }) {
  return (
    <svg className={`s${line.color} size-4 shrink-0`} viewBox="0 0 16 16" aria-hidden="true">
      <line x2="16" y1="8" y2="8" stroke="var(--series)" strokeWidth="3" strokeDasharray={line.dashed ? "4 2" : undefined} />
    </svg>
  );
}

/** 多个目标画在一张图里：粗线为平滑后的走势，细线为未平滑的数据。 */
export function LatencyChart(props: {
  lines: Line[];
  from: number;
  to: number;
  step: number;
  smooth: boolean;
  /** 突出显示的目标 */
  hot: number | null;
  onHot: (id: number | null) => void;
}) {
  const { lines, from, to, step, hot } = props;
  const box = useRef<HTMLDivElement>(null);
  const width = useWidth(box);
  const [hover, setHover] = useState<number | null>(null);

  const times = [...new Set(lines.flatMap((l) => l.times))].sort((a, b) => a - b);
  const values = lines.flatMap((l) => l.raw).filter((v): v is number => v !== null);
  const high = Math.max(1, ...values);
  const scale = axis(Math.min(high, ...values), high);
  const right = Math.max(width - M.right, M.left + 1);
  const bottom = HEIGHT - M.bottom;
  const x = (ts: number) => M.left + ((ts - from) / (to - from)) * (right - M.left);
  const y = (v: number) => bottom - ((v - scale.base) / (scale.step * 4)) * (bottom - M.top);

  // 数据刷新或缩放后，原来的时间点可能已经不在图中
  const at = hover !== null && times.includes(hover) ? hover : null;
  const rows = at === null ? [] : lines.flatMap((line) => {
    const i = line.times.indexOf(at);
    return i < 0 ? [] : [{ line, ms: line.raw[i]!, smooth: line.smooth[i]!, loss: line.loss[i]! }];
  }).sort((a, b) => (b.ms ?? Infinity) - (a.ms ?? Infinity));

  const onPointer = (event: PointerEvent<HTMLDivElement>) => {
    const r = event.currentTarget.getBoundingClientRect();
    const [px, py] = [event.clientX - r.left, event.clientY - r.top];
    let best: number | null = null;
    for (const ts of times) if (best === null || Math.abs(x(ts) - px) < Math.abs(x(best) - px)) best = ts;
    setHover(best);
    let near: number | null = null;
    let distance = 18;
    for (const line of lines) {
      const i = best === null ? -1 : line.times.indexOf(best);
      if (i < 0) continue;
      for (const v of props.smooth ? [line.smooth[i], line.raw[i]] : [line.raw[i]]) {
        if (v === null || v === undefined || Math.abs(y(v) - py) >= distance) continue;
        distance = Math.abs(y(v) - py);
        near = line.id;
      }
    }
    props.onHot(near);
  };
  const leave = () => {
    setHover(null);
    props.onHot(null);
  };
  const onKey = (event: KeyboardEvent) => {
    const delta = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!delta || !times.length) return;
    event.preventDefault();
    const now = at === null ? times.length : times.indexOf(at);
    setHover(times[Math.min(Math.max(now + delta, 0), times.length - 1)]!);
  };

  const narrow = width < 560;
  const ticks = narrow ? 3 : 5;
  const dim = hot !== null && lines.some((l) => l.id === hot);
  // 突出的线最后画，不被其他线遮住
  const ordered = [...lines].sort((a, b) => Number(a.id === hot) - Number(b.id === hot));
  return (
    <div
      ref={box}
      className="plot relative touch-pan-y rounded-md outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
      style={{ height: HEIGHT }}
      tabIndex={0}
      role="group"
      aria-label="延迟对比折线图，用左右方向键查看各时间点"
      onPointerDown={onPointer}
      onPointerMove={onPointer}
      onPointerLeave={leave}
      onBlur={leave}
      onKeyDown={onKey}
    >
      <svg className="absolute inset-0 block" width={width} height={HEIGHT} aria-hidden="true">
        {[0, 1, 2, 3, 4].map((i) => {
          const v = scale.base + scale.step * i;
          return (
            <g key={i}>
              <line className="grid-line" x1={M.left} x2={right} y1={y(v)} y2={y(v)} />
              <text x={M.left - 8} y={y(v) + 4} textAnchor="end">{Number(v.toFixed(2))} ms</text>
            </g>
          );
        })}
        {Array.from({ length: ticks }, (_, i) => {
          const ts = from + ((to - from) * i) / (ticks - 1);
          return (
            <text key={i} x={x(ts)} y={HEIGHT - 5} textAnchor={i === 0 ? "start" : i === ticks - 1 ? "end" : "middle"}>
              {timeLabel(ts, to - from)}
            </text>
          );
        })}
        {ordered.map((line) => {
          const on = line.id === hot;
          return (
            <g key={line.id} className={`s${line.color}`}>
              {props.smooth && (
                <path className="line" d={linePath(line.times, line.raw, step, x, y)} style={{ strokeWidth: 1, opacity: on ? 0.75 : dim ? 0.06 : 0.3 }} />
              )}
              <path
                className="line"
                d={linePath(line.times, props.smooth ? line.smooth : line.raw, step, x, y)}
                strokeDasharray={line.dashed ? "7 5" : undefined}
                style={{ strokeWidth: (props.smooth ? 2 : 1.5) + (on ? 1 : 0), opacity: !dim || on ? 1 : 0.18 }}
              />
            </g>
          );
        })}
        {at !== null && <line className="crosshair" x1={x(at)} x2={x(at)} y1={M.top} y2={bottom} />}
        {rows.map(({ line, ms }) => ms !== null && <circle key={line.id} className={`dot s${line.color}`} cx={x(at!)} cy={y(ms)} r={4} />)}
      </svg>
      {!values.length && (
        <p className="absolute inset-0 grid place-items-center pl-12 text-sm text-muted-foreground">{lines.length ? "这段时间没有延迟数据" : "没有选中目标，点上方的名称显示"}</p>
      )}
      {at !== null && rows.length > 0 && (
        <div
          role="status"
          className={cn(
            "pointer-events-none absolute z-10 rounded-md border bg-popover px-3 py-2 text-xs text-popover-foreground tabular-nums shadow-md",
            // 手机上放在图的上方，不挡住曲线
            narrow ? "inset-x-0 bottom-full mb-1" : "top-1 w-56",
          )}
          style={narrow ? undefined : x(at) > width / 2 ? { right: width - x(at) + 14 } : { left: x(at) + 14 }}
        >
          <p className="mb-1 text-muted-foreground">{timeLabel(at, 0, true)}</p>
          <div className={cn("grid gap-x-4 gap-y-0.5", narrow && rows.length > 4 && !rows.some((r) => r.loss > 0) && "grid-cols-2")}>
            {rows.map(({ line, ms, loss }) => (
              <div key={line.id} className={cn("flex min-w-0 items-center gap-1.5", line.id === hot && lines.length > 1 && "font-semibold")}>
                <Swatch line={line} />
                <span className="truncate">{line.name}</span>
                {loss > 0 && ms !== null && <span className="shrink-0 text-destructive">丢包 {loss.toFixed(0)}%</span>}
                <span className={cn("ml-auto shrink-0", ms === null && "text-destructive")}>{ms === null ? "全部失败" : milliseconds(ms)}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
