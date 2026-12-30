import type { ReactNode } from "react";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { cn } from "@/lib/utils";

type Color = 1 | 2;

export function ChartGrid({ stale, children }: { stale: boolean; children: ReactNode }) {
  return <div className={cn("grid gap-4 transition-opacity lg:grid-cols-2", stale && "opacity-60")}>{children}</div>;
}

export function ChartSkeleton() {
  return (
    <div className="grid gap-4 lg:grid-cols-2" role="status" aria-label="加载中">
      {[1, 2, 3, 4].map((i) => <Skeleton key={i} className="h-64 rounded-xl" />)}
    </div>
  );
}

function Swatch({ color }: { color: Color }) {
  return <span aria-hidden="true" className={cn("size-2.5 shrink-0 rounded-[3px]", color === 1 ? "bg-chart-1" : "bg-chart-2")} />;
}

export function ChartCard({ title, note, keys, children }: { title: string; note?: string; keys?: [string, Color][]; children: ReactNode }) {
  return (
    <Card className="min-w-0 gap-3 p-5">
      <figure className="contents">
        <figcaption className="flex flex-wrap items-baseline gap-x-3 gap-y-1 text-sm">
          <span className="font-semibold">{title}</span>
          {keys?.map(([label, color]) => (
            <span key={label} className="flex items-center gap-1.5 text-xs text-muted-foreground">
              <Swatch color={color} />
              {label}
            </span>
          ))}
          {note && <span className="ml-auto text-muted-foreground tabular-nums">{note}</span>}
        </figcaption>
        {children}
      </figure>
    </Card>
  );
}

export function ChartTip(props: {
  title: string;
  x: number;
  width: number;
  rows: { value: string; label?: string; color?: Color }[];
  children?: ReactNode;
}) {
  const { x, width } = props;
  return (
    <div
      role="status"
      className="pointer-events-none absolute top-1 z-10 grid gap-0.5 rounded-md border bg-popover px-3 py-2 text-xs whitespace-nowrap text-popover-foreground tabular-nums shadow-md"
      style={x > width / 2 ? { right: width - x + 12 } : { left: x + 12 }}
    >
      <span className="text-muted-foreground">{props.title}</span>
      {props.rows.map((r, i) => (
        <span key={r.label ?? i} className="flex items-center gap-1.5">
          {r.color && <Swatch color={r.color} />}
          <strong className="font-semibold">{r.value}</strong>
          {r.label && <span className="text-muted-foreground">{r.label}</span>}
        </span>
      ))}
      {props.children}
    </div>
  );
}
