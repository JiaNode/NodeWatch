import { type KeyboardEvent, type PointerEvent, type RefObject, useEffect, useRef, useState } from "react";
import { ChartCard, ChartTip } from "./ChartCard";

export interface Series {
  label: string;
  color: 1 | 2;
  values: (number | null)[];
}

interface Props {
  title: string;
  times: number[];
  from: number;
  to: number;
  step: number;
  series: Series[];
  /** 固定的 Y 轴上限；省略时按数据取整。 */
  max?: number;
  /** 1024 进制的单位（字节）使用 2 的幂作刻度。 */
  binary?: boolean;
  format: (value: number) => string;
  /** 标题右侧的补充说明。 */
  note?: string;
  /** 每个时间点的丢包率；大于 0 时在横轴上画红色刻度。 */
  loss?: number[];
  /** 悬停位置由父组件持有，所有图表的准线同步移动。 */
  hover: number | null;
  onHover: (index: number | null) => void;
}

const HEIGHT = 190;
/** 刻度同时写日期和时间的范围：两到五天只写日期会重复。 */
const dated = (span: number) => span > 1.5 * 86400 && span < 5 * 86400;
const M = { top: 8, right: 10, bottom: 22, left: 62 };

export function niceMax(value: number, binary: boolean): number {
  if (value <= 0) return binary ? 1024 : 1;
  const unit = binary ? 1024 ** Math.floor(Math.log(value) / Math.log(1024)) : 1;
  const scaled = value / unit;
  const pow = 10 ** Math.floor(Math.log10(scaled));
  const lead = [1, 2, 3, 4, 6, 8, 10].find((n) => n * pow >= scaled) ?? 10;
  return lead * pow * unit;
}

export function timeLabel(ts: number, span: number, full = false): string {
  const options: Intl.DateTimeFormatOptions =
    full || dated(span)
      ? { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false }
      : span > 1.5 * 86400
        ? { month: "numeric", day: "numeric" }
        : { hour: "2-digit", minute: "2-digit", hour12: false };
  return new Date(ts * 1000).toLocaleString("zh-CN", options);
}

/** 元素的实际宽度，随布局变化更新。 */
export function useWidth(box: RefObject<HTMLElement | null>): number {
  const [width, setWidth] = useState(400);
  useEffect(() => {
    const observer = new ResizeObserver(([entry]) => entry && setWidth(entry.contentRect.width));
    observer.observe(box.current!);
    return () => observer.disconnect();
  }, []);
  return width;
}

/** 折线的 SVG 路径；给出 bottom 时闭合成面积。 */
export function linePath(times: number[], values: (number | null)[], step: number, x: (ts: number) => number, y: (v: number) => number, bottom?: number): string {
  let d = "";
  let last: number | null = null;
  const close = () => (bottom !== undefined && last !== null ? `V${bottom}Z` : "");
  values.forEach((v, i) => {
    if (v === null) return;
    const ts = times[i]!;
    // 缺数据的时段断开，不连线，否则离线期间看起来像有数据。
    // h0.01 让孤立的单个点也能靠圆形线帽显示出来。
    const at = `${x(ts).toFixed(1)} ${y(v).toFixed(1)}`;
    if (last !== null && ts - last <= step * 1.5) d += `L${at}`;
    else if (bottom !== undefined) d += `${close()}M${x(ts).toFixed(1)} ${bottom}L${at}`;
    else d += `M${at}h0.01`;
    last = ts;
  });
  return d + close();
}

export function LineChart(p: Props) {
  const box = useRef<HTMLDivElement>(null);
  const width = useWidth(box);

  const { times, from, to, hover } = p;
  const all = p.series.flatMap((s) => s.values).filter((v): v is number => v !== null);
  const max = p.max ?? niceMax(Math.max(0, ...all), p.binary ?? false);
  const right = Math.max(width - M.right, M.left + 1);
  const bottom = HEIGHT - M.bottom;
  const x = (ts: number) => M.left + ((ts - from) / (to - from)) * (right - M.left);
  const y = (v: number) => bottom - (Math.min(v, max) / max) * (bottom - M.top);

  const path = (values: (number | null)[], area = false) => linePath(times, values, p.step, x, y, area ? bottom : undefined);

  const onPointer = (event: PointerEvent<HTMLDivElement>) => {
    const px = event.clientX - event.currentTarget.getBoundingClientRect().left;
    let best: number | null = null;
    times.forEach((ts, i) => {
      if (best === null || Math.abs(x(ts) - px) < Math.abs(x(times[best]!) - px)) best = i;
    });
    p.onHover(best);
  };
  const onKey = (event: KeyboardEvent) => {
    const delta = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (!delta || !times.length) return;
    event.preventDefault();
    p.onHover(Math.min(Math.max((hover ?? times.length) + delta, 0), times.length - 1));
  };

  const ticks = width < (dated(to - from) ? 520 : 420) ? 3 : 5;
  const hoverTime = hover === null ? undefined : times[hover];
  const text = (v: number | null | undefined) => (v === null || v === undefined ? "—" : p.format(v));
  return (
    <ChartCard title={p.title} note={p.note} keys={p.series.length > 1 ? p.series.map((s) => [s.label, s.color]) : undefined}>
      <div
        ref={box}
        className="plot relative rounded-md outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
        style={{ height: HEIGHT }}
        tabIndex={0}
        role="group"
        aria-label={`${p.title}折线图，用左右方向键查看各时间点`}
        onPointerMove={onPointer}
        onPointerLeave={() => p.onHover(null)}
        onBlur={() => p.onHover(null)}
        onKeyDown={onKey}
      >
        <svg className="absolute inset-0 block" width={width} height={HEIGHT} aria-hidden="true">
          {[0, 0.5, 1].map((f) => (
            <g key={f}>
              <line className="grid-line" x1={M.left} x2={right} y1={y(max * f)} y2={y(max * f)} />
              <text x={M.left - 8} y={y(max * f) + 4} textAnchor="end">
                {p.format(max * f)}
              </text>
            </g>
          ))}
          {Array.from({ length: ticks }, (_, i) => {
            const ts = from + ((to - from) * i) / (ticks - 1);
            return (
              <text key={i} x={x(ts)} y={HEIGHT - 5} textAnchor={i === 0 ? "start" : i === ticks - 1 ? "end" : "middle"}>
                {timeLabel(ts, to - from)}
              </text>
            );
          })}
          {hoverTime !== undefined && <line className="crosshair" x1={x(hoverTime)} x2={x(hoverTime)} y1={M.top} y2={bottom} />}
          {p.loss?.map((v, i) => v > 0 && <line key={i} className="loss" x1={x(times[i]!)} x2={x(times[i]!)} y1={bottom - 4 - v / 10} y2={bottom} />)}
          {p.series.length === 1 && <path className={`area s${p.series[0]!.color}`} d={path(p.series[0]!.values, true)} />}
          {p.series.map((s) => (
            <path key={s.label} className={`line s${s.color}`} d={path(s.values)} />
          ))}
          {hoverTime !== undefined &&
            p.series.map((s) => {
              const v = s.values[hover!];
              return v === null || v === undefined ? null : (
                <circle key={s.label} className={`dot s${s.color}`} cx={x(hoverTime)} cy={y(v)} r={4} />
              );
            })}
        </svg>
        {!all.length && !p.loss?.some((v) => v > 0) && <p className="absolute inset-0 grid place-items-center pl-12 text-sm text-muted-foreground">这段时间没有数据</p>}
        {hoverTime !== undefined && (
          <ChartTip
            title={timeLabel(hoverTime, 0, true)}
            x={x(hoverTime)}
            width={width}
            rows={p.series.map((s) => ({ value: text(s.values[hover!]), label: p.series.length > 1 ? s.label : undefined, color: p.series.length > 1 ? s.color : undefined }))}
          >
            {p.loss && <span className={p.loss[hover!] ? "text-destructive" : "text-muted-foreground"}>丢包 {(p.loss[hover!] ?? 0).toFixed(0)}%</span>}
          </ChartTip>
        )}
      </div>
    </ChartCard>
  );
}
