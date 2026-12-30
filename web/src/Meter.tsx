import { Progress } from "@/components/ui/progress";
import { cn } from "@/lib/utils";
import type { Gpu } from "./api";
import { bytes } from "./format";

const text = (percent: number | null) => (percent === null ? "—" : percent > 999 ? ">999%" : `${percent.toFixed(0)}%`);

function Bar({ percent, label, className }: { percent: number | null; label: string; className?: string }) {
  return (
    <Progress
      value={Math.min(percent ?? 0, 100)}
      aria-label={label}
      className={cn(
        "bg-primary/12",
        percent !== null && percent >= 90
          ? "*:data-[slot=progress-indicator]:bg-destructive"
          : percent !== null && percent >= 75 && "*:data-[slot=progress-indicator]:bg-warning-mark",
        className,
      )}
    />
  );
}

export interface MeterValue {
  percent: number | null;
  detail: string;
}

/** 卡片中的一行：名称、进度条、百分比。 */
export function Meter({ label, percent, detail }: MeterValue & { label: string }) {
  return (
    <div className="flex items-center gap-3 text-sm" title={detail}>
      <span className="w-9 shrink-0 text-muted-foreground">{label}</span>
      <Bar percent={percent} label={label} />
      <span className={cn("w-11 shrink-0 text-right font-medium tabular-nums", percent !== null && percent >= 90 && "text-destructive")}>{text(percent)}</span>
    </div>
  );
}

/** 表格中的一格。 */
export function MeterCell({ label, percent, detail }: MeterValue & { label: string }) {
  if (percent === null) return <span className="text-muted-foreground">—</span>;
  return (
    <div className="flex items-center gap-2" title={detail}>
      <Bar percent={percent} label={label} className="w-10 2xl:w-16" />
      <span className={cn("tabular-nums", percent >= 90 && "text-destructive")}>{text(percent)}</span>
    </div>
  );
}

export function usage(used: number, total: number): MeterValue {
  return { percent: total > 0 ? (used / total) * 100 : null, detail: total > 0 ? `${bytes(used)} / ${bytes(total)}` : "" };
}

/** 多张显卡取平均使用率，显存合计。 */
export function gpuUsage(gpus: Gpu[]): MeterValue {
  const values = gpus.map((g) => g.usage).filter((v) => v !== null);
  const sum = (key: "mem_used" | "mem_total") => gpus.reduce((total, g) => total + g[key], 0);
  return {
    percent: values.length ? values.reduce((a, b) => a + b, 0) / values.length : null,
    detail: [
      gpus.length > 1 && `${gpus.length} 张显卡`,
      sum("mem_total") > 0 && `显存 ${bytes(sum("mem_used"))} / ${bytes(sum("mem_total"))}`,
    ].filter(Boolean).join(" · "),
  };
}
