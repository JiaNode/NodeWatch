import { useEffect, useState } from "react";
import { api, type History, type Node } from "./api";
import { bytes } from "./format";
import { ChartGrid, ChartSkeleton } from "./ChartCard";
import { Empty, ErrorText, errorMessage } from "./common";
import { DataTable } from "./DataTable";
import { LineChart, timeLabel } from "./LineChart";

export const RANGES = [
  ["1 小时", 3600],
  ["6 小时", 6 * 3600],
  ["24 小时", 86400],
  ["7 天", 7 * 86400],
  ["30 天", 30 * 86400],
  ["90 天", 90 * 86400],
] as const;

const percent = (v: number) => `${v.toFixed(v > 0 && v < 10 ? 1 : 0)}%`;
const rate = (v: number) => `${bytes(v)}/s`;
const load = (v: number) => v.toFixed(v < 10 ? 2 : 1);
const ratio = (used: number | null, total: number | null) => (used === null || !total ? null : (used / total) * 100);

/** 按时间范围加载数据，每分钟刷新；切换范围后忽略旧请求的结果。 */
export function useRange<T>(range: number, fetcher: (from: number, to: number) => Promise<T>, id: string) {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    const load = async () => {
      setLoading(true);
      const now = Math.floor(Date.now() / 1000);
      try {
        const next = await fetcher(now - range, now);
        if (!current) return;
        setData(next);
        setError("");
      } catch (e) {
        if (current) setError(errorMessage(e));
      }
      if (current) setLoading(false);
    };
    load();
    const timer = setInterval(load, 60_000);
    return () => {
      current = false;
      clearInterval(timer);
    };
    // fetcher 只依赖 id，不需要作为依赖项
  }, [id, range]);
  return { data, loading, error };
}

export const stepLabel = (step: number) => (step < 3600 ? `${step / 60} 分钟` : `${step / 3600} 小时`);

export function Performance({ node, range, table }: { node: Node; range: number; table: boolean }) {
  const { data, loading, error } = useRange<History>(range, (from, to) => api.history(node.id, from, to), node.id);
  const [hover, setHover] = useState<number | null>(null);
  const points = data?.points ?? [];
  const mem = points.map((p) => ratio(p.mem_used, p.mem_total));
  const disk = points.map((p) => ratio(p.disk_used, p.disk_total));
  const cell = (v: number | null | undefined, format: (v: number) => string) =>
    v === null || v === undefined ? "—" : format(v);

  if (!data) return error ? <ErrorText>{error}</ErrorText> : <ChartSkeleton />;
  if (!points.length)
    return (
      <>
        <ErrorText>{error}</ErrorText>
        <Empty title="这段时间还没有历史数据">节点上线后，每分钟保存一次。</Empty>
      </>
    );
  const shared = { times: points.map((p) => p.ts), from: data.from, to: data.to, step: data.step, hover, onHover: setHover };
  const m = node.online ? node.metrics : null;
  const now = (v: number | null | undefined, format: (v: number) => string) => (v === null || v === undefined ? undefined : `现在 ${format(v)}`);
  return (
    <>
      <ErrorText>{error}</ErrorText>
      {table ? (
        <DataTable
          head={["时间", "CPU", "内存", "磁盘", "负载", "下行", "上行"]}
          rows={points
            .map((p, i) => [
              timeLabel(p.ts, 0, true),
              cell(p.cpu, percent),
              cell(mem[i], percent),
              cell(disk[i], percent),
              cell(p.load1, load),
              cell(p.rx_rate, rate),
              cell(p.tx_rate, rate),
            ])
            .reverse()}
        />
      ) : (
        <ChartGrid stale={loading}>
          <LineChart {...shared} title="CPU" note={now(m?.cpu, percent)} max={100} format={percent} series={[{ label: "CPU", color: 1, values: points.map((p) => p.cpu) }]} />
          <LineChart {...shared} title="内存" note={m ? now(ratio(m.mem_used, m.mem_total), percent) : undefined} max={100} format={percent} series={[{ label: "内存", color: 1, values: mem }]} />
          <LineChart
            {...shared}
            title="网速"
            note={m ? `现在 ↓ ${rate(node.rx_rate)} ↑ ${rate(node.tx_rate)}` : undefined}
            binary
            format={rate}
            series={[
              { label: "下行", color: 1, values: points.map((p) => p.rx_rate) },
              { label: "上行", color: 2, values: points.map((p) => p.tx_rate) },
            ]}
          />
          <LineChart {...shared} title="磁盘" note={m ? now(ratio(m.disk_used, m.disk_total), percent) : undefined} max={100} format={percent} series={[{ label: "磁盘", color: 1, values: disk }]} />
          <LineChart {...shared} title="负载（1 分钟）" note={now(m?.load1, load)} format={load} series={[{ label: "负载", color: 1, values: points.map((p) => p.load1) }]} />
        </ChartGrid>
      )}
      <p className="text-xs text-muted-foreground">每个点是 {stepLabel(data.step)}的平均值，短暂的峰值会被平滑。断开处没有数据，通常是节点离线。</p>
    </>
  );
}
