import { type KeyboardEvent, type PointerEvent, useRef } from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { spanText } from "./format";
import { timeLabel } from "./LineChart";

const clamp = (v: number, min: number, max: number) => Math.min(Math.max(v, min), max);

interface Props {
  /** 总范围 */
  from: number;
  to: number;
  /** 选中的时段 */
  start: number;
  end: number;
  /** 最短可选时长（秒） */
  min: number;
  /** 缩略走势，每条线是 [时间, 值]；null 处断开 */
  lines: [number, number | null][][];
  onChange: (start: number, end: number) => void;
  className?: string;
}

/** 时间条：拖两端缩放，拖中间平移，在其他位置拖动重新框选，双击恢复全部。 */
export function TimeBrush({ from, to, start, end, min, lines, onChange, className }: Props) {
  const track = useRef<HTMLDivElement>(null);
  const drag = useRef<{ mode: "start" | "end" | "pan" | "new"; at: number; px: number } | null>(null);
  const full = start <= from && end >= to;
  const percent = (ts: number) => ((ts - from) / (to - from)) * 100;

  const resize = (edge: "start" | "end", ts: number) =>
    edge === "start" ? onChange(clamp(ts, from, end - min), end) : onChange(start, clamp(ts, start + min, to));
  const timeAt = (event: PointerEvent) => {
    const r = track.current!.getBoundingClientRect();
    return clamp(Math.round((from + ((event.clientX - r.left) / r.width) * (to - from)) / 60) * 60, from, to);
  };
  const onDown = (event: PointerEvent<HTMLDivElement>) => {
    if (event.button !== 0) return;
    const part = (event.target as HTMLElement).dataset.part;
    const ts = timeAt(event);
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current =
      part === "start" || part === "end"
        ? { mode: part, at: ts, px: event.clientX }
        : part === "window" && !full
          ? { mode: "pan", at: ts - start, px: event.clientX }
          : { mode: "new", at: ts, px: event.clientX };
  };
  const onMove = (event: PointerEvent) => {
    const d = drag.current;
    if (!d) return;
    const ts = timeAt(event);
    if (d.mode === "pan") {
      const length = end - start;
      const next = clamp(ts - d.at, from, to - length);
      onChange(next, next + length);
    } else if (d.mode === "new") {
      if (Math.abs(event.clientX - d.px) < 6) return; // 只是点击
      const a = clamp(Math.min(ts, d.at), from, to - min);
      onChange(a, Math.max(ts, d.at, a + min));
    } else resize(d.mode, ts);
  };
  const stop = () => {
    drag.current = null;
  };
  const onKey = (edge: "start" | "end") => (event: KeyboardEvent) => {
    const step = Math.max(60, Math.round((to - from) / 200 / 60) * 60);
    const moves: Record<string, number> = { ArrowLeft: -step, ArrowDown: -step, ArrowRight: step, ArrowUp: step, PageDown: -step * 10, PageUp: step * 10, Home: from - to, End: to - from };
    const delta = moves[event.key];
    if (delta === undefined) return;
    event.preventDefault();
    resize(edge, (edge === "start" ? start : end) + delta);
  };

  const values = lines.flatMap((l) => l.flatMap(([, v]) => (v === null ? [] : [v])));
  const low = values.reduce((a, b) => Math.min(a, b), Infinity);
  const high = values.reduce((a, b) => Math.max(a, b), -Infinity);
  const path = (line: [number, number | null][]) => {
    let pen = "M";
    let d = "";
    for (const [ts, v] of line) {
      if (v === null) {
        pen = "M";
        continue;
      }
      d += `${pen}${(percent(ts) * 10).toFixed(1)} ${(37 - ((v - low) / Math.max(high - low, 1)) * 32).toFixed(1)}`;
      pen = "L";
    }
    return d;
  };

  return (
    <div className="grid gap-2">
      <div
        className={cn("relative h-11 cursor-crosshair touch-none select-none", className)}
        onPointerDown={onDown}
        onPointerMove={onMove}
        onPointerUp={stop}
        onPointerCancel={stop}
        onDoubleClick={() => onChange(from, to)}
      >
        <div ref={track} className="relative h-full rounded-md bg-muted/50">
          <svg className="pointer-events-none absolute inset-0 size-full" viewBox="0 0 1000 42" preserveAspectRatio="none" aria-hidden="true">
            {lines.map((l, i) => (
              <path key={i} d={path(l)} fill="none" className="stroke-muted-foreground opacity-60" vectorEffect="non-scaling-stroke" />
            ))}
          </svg>
          <div className="pointer-events-none absolute inset-y-0 left-0 bg-card/70" style={{ width: `${percent(start)}%` }} />
          <div className="pointer-events-none absolute inset-y-0 right-0 bg-card/70" style={{ width: `${100 - percent(end)}%` }} />
          <div
            data-part="window"
            className={cn("absolute inset-y-0 rounded-md border border-muted-foreground/70 bg-chart-1/10", !full && "cursor-grab active:cursor-grabbing")}
            style={{ left: `${percent(start)}%`, width: `${percent(end) - percent(start)}%` }}
          />
          {(["start", "end"] as const).map((edge) => (
            <div
              key={edge}
              data-part={edge}
              role="slider"
              tabIndex={0}
              aria-label={edge === "start" ? "开始时间" : "结束时间"}
              aria-valuemin={edge === "start" ? from : start + min}
              aria-valuemax={edge === "start" ? end - min : to}
              aria-valuenow={edge === "start" ? start : end}
              aria-valuetext={timeLabel(edge === "start" ? start : end, 0, true)}
              onKeyDown={onKey(edge)}
              className="absolute inset-y-0 -ml-3 grid w-6 cursor-ew-resize place-items-center rounded-md outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50"
              style={{ left: `${percent(edge === "start" ? start : end)}%` }}
            >
              <span className="pointer-events-none grid h-6 w-2.5 place-items-center rounded-full border border-muted-foreground/70 bg-background shadow-xs">
                <span className="h-2.5 w-0.5 bg-muted-foreground" />
              </span>
            </div>
          ))}
        </div>
      </div>
      <div className="flex min-h-8 flex-wrap items-center gap-x-3 gap-y-1 text-sm">
        <span className="font-medium tabular-nums">
          {timeLabel(start, 0, true)} – {timeLabel(end, 0, true)}，共 {spanText(end - start)}
        </span>
        <span className="text-xs text-muted-foreground">拖两端缩放，拖中间平移，双击恢复</span>
        {!full && <Button variant="outline" size="sm" className="ml-auto" onClick={() => onChange(from, to)}>恢复全部</Button>}
      </div>
    </div>
  );
}
