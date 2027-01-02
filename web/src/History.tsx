import { useEffect, useState } from "react";
import { api, type History, type HistorySource, type Node } from "./api";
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
const count = (v: number) => v.toFixed(v > 0 && v < 10 ? 1 : 0);
const load = (v: number) => v.toFixed(v < 10 ? 2 : 1);
const ratio = (used: number | null, total: number | null) => (used === null || !total ? null : (used / total) * 100);

/**
 * 按时间范围加载数据，每分钟刷新；切换范围后忽略旧请求的结果。
 * 范围开头没有数据时（例如节点刚添加不久），从第一条数据开始，图表不留大片空白；中间和末尾的空缺保留。
 */
export function useRange<T extends { from: number; to: number; step: number }>(
  range: number,
  fetcher: (from: number, to: number) => Promise<T>,
  firstPoint: (data: T) => number | undefined,
  id: string,
) {
  const [result, setResult] = useState<{ data: T; range: number; since: number | null } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    let current = true;
    let since: number | null = null; // 第一条数据的时间；开头没有空白时为 null
    const load = async () => {
      setLoading(true);
      const now = Math.floor(Date.now() / 1000);
      try {
        let next = await fetcher(Math.max(now - range, since ?? 0), now);
        const first = firstPoint(next);
        if (since === null && first !== undefined && first - (now - range) > next.step * 2) {
          since = first;
          // 实际时段更短，重新读取可以得到更细的数据
          if (next.step > 60) next = await fetcher(first, now);
        }
        if (!current) return;
        if (since !== null && since <= now - range) since = null;
        if (since !== null) {
          since = Math.max(since, firstPoint(next) ?? 0);
          next = { ...next, from: Math.min(since, next.to - 600) };
        }
        setResult({ data: next, range, since });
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
  // stale：正在切换范围，显示的还是上一个范围
  return { data: result?.data ?? null, since: result?.since ?? null, stale: loading && result !== null && result.range !== range, loading, error };
}

export function SinceNote({ since }: { since: number | null }) {
  return since === null ? null : <p className="text-sm text-muted-foreground">从 {timeLabel(since, 0, true)} 开始有数据，更早的空白时段已省略。</p>;
}

export const stepLabel = (step: number) => (step < 3600 ? `${step / 60} 分钟` : `${step / 3600} 小时`);

export function Performance({ node, range, table, source = api }: { node: Node; range: number; table: boolean; source?: HistorySource }) {
  const { data, since, loading, error } = useRange<History>(range, (from, to) => source.history(node.id, from, to), (d) => d.points[0]?.ts, node.id);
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
  // 旧版 agent、部分系统没有某些项，公开状态页也可能没有公开，不显示空图
  const hasCore = points.some((p) => p.cpu !== null || p.mem_used !== null || p.disk_used !== null || p.rx_rate !== null || p.load1 !== null);
  const hasDisk = points.some((p) => p.disk_read_rate !== null);
  const hasConn = points.some((p) => p.tcp !== null || p.udp !== null);
  const now = (v: number | null | undefined, format: (v: number) => string) => (v === null || v === undefined ? undefined : `现在 ${format(v)}`);
  if (!hasCore && !hasDisk && !hasConn) return <Empty title="这段时间没有可显示的数据">节点的系统或 agent 版本可能不支持采集这些项目。</Empty>;
  return (
    <>
      <ErrorText>{error}</ErrorText>
      <SinceNote since={since} />
      {table ? (
        <DataTable
          head={["时间", ...(hasCore ? ["CPU", "内存", "磁盘", "负载", "下行", "上行"] : []), ...(hasDisk ? ["磁盘读", "磁盘写"] : []), ...(hasConn ? ["TCP", "UDP"] : [])]}
          rows={points
            .map((p, i) => [
              timeLabel(p.ts, 0, true),
              ...(hasCore
                ? [cell(p.cpu, percent), cell(mem[i], percent), cell(disk[i], percent), cell(p.load1, load), cell(p.rx_rate, rate), cell(p.tx_rate, rate)]
                : []),
              ...(hasDisk ? [cell(p.disk_read_rate, rate), cell(p.disk_write_rate, rate)] : []),
              ...(hasConn ? [cell(p.tcp, count), cell(p.udp, count)] : []),
            ])
            .reverse()}
        />
      ) : (
        <ChartGrid stale={loading}>
          {hasCore && (
            <>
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
            </>
          )}
          {hasDisk && (
            <LineChart
              {...shared}
              title="磁盘读写"
              note={node.disk_read_rate !== null && node.disk_write_rate !== null ? `现在 读 ${rate(node.disk_read_rate)} 写 ${rate(node.disk_write_rate)}` : undefined}
              binary
              format={rate}
              series={[
                { label: "读取", color: 1, values: points.map((p) => p.disk_read_rate) },
                { label: "写入", color: 2, values: points.map((p) => p.disk_write_rate) },
              ]}
            />
          )}
          {hasConn && (
            <LineChart
              {...shared}
              title="连接数"
              note={typeof m?.tcp === "number" ? `现在 TCP ${m.tcp} UDP ${m.udp ?? "—"}` : undefined}
              format={count}
              series={[
                { label: "TCP", color: 1, values: points.map((p) => p.tcp) },
                { label: "UDP", color: 2, values: points.map((p) => p.udp) },
              ]}
            />
          )}
          {hasCore && <LineChart {...shared} title="负载（1 分钟）" note={now(m?.load1, load)} format={load} series={[{ label: "负载", color: 1, values: points.map((p) => p.load1) }]} />}
        </ChartGrid>
      )}
      <p className="text-xs text-muted-foreground">每个点是 {stepLabel(data.step)}的平均值，短暂的峰值会被平滑。断开处没有数据，通常是节点离线。</p>
    </>
  );
}
