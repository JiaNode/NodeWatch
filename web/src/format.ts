import type { Latency, Node } from "./api";

const UNITS = ["B", "KB", "MB", "GB", "TB", "PB"];

export function bytes(n: number): string {
  let i = 0;
  while (n >= 1024 && i < UNITS.length - 1) {
    n /= 1024;
    i++;
  }
  return `${n.toFixed(i === 0 || n >= 100 ? 0 : 1)} ${UNITS[i]}`;
}

export function duration(secs: number): string {
  const d = Math.floor(secs / 86400);
  const h = Math.floor((secs % 86400) / 3600);
  const m = Math.floor((secs % 3600) / 60);
  if (d > 0) return `${d} 天 ${h} 小时`;
  if (h > 0) return `${h} 小时 ${m} 分`;
  return `${m} 分钟`;
}

export function dateTime(unix: number): string {
  return new Date(unix * 1000).toLocaleString("zh-CN", { hour12: false });
}

/** 从 User-Agent 得出便于辨认的名称，只供参考：它由对方自行填写。 */
export function deviceName(userAgent: string): string {
  const find = (list: [RegExp, string][]) => list.find(([pattern]) => pattern.test(userAgent))?.[1];
  const browser = find([[/Edg/, "Edge"], [/OPR\//, "Opera"], [/Firefox|FxiOS/, "Firefox"], [/Chrome|CriOS/, "Chrome"], [/Safari/, "Safari"]]);
  const system = find([[/iPhone/, "iPhone"], [/iPad/, "iPad"], [/Android/, "Android"], [/Windows/, "Windows"], [/Mac OS X|Macintosh/, "macOS"], [/CrOS/, "ChromeOS"], [/Linux/, "Linux"]]);
  return [browser, system].filter(Boolean).join(" · ") || userAgent.split(" ")[0] || "未知设备";
}

/** 按日历日计算距离 YYYY-MM-DD 还有几天，不受时区和夏令时影响。 */
export function daysUntil(date: string): number {
  const now = new Date();
  return Math.round((Date.parse(`${date}T00:00:00Z`) - Date.UTC(now.getFullYear(), now.getMonth(), now.getDate())) / 86400000);
}

/** 按组归类并保持首次出现的顺序；未分组的排在最后。 */
export function grouped<T>(items: T[], key: (item: T) => string): [string, T[]][] {
  const map = new Map<string, T[]>();
  for (const item of items) {
    const k = key(item);
    const list = map.get(k);
    if (list) list.push(item);
    else map.set(k, [item]);
  }
  const groups = [...map].sort(([a], [b]) => Number(a === "") - Number(b === ""));
  // 只有未分组节点时不显示标题；与其他组并列时才需要区分。
  return groups.length > 1 ? groups.map(([k, list]) => [k || "未分组", list]) : groups;
}

export function milliseconds(v: number): string {
  return `${v.toFixed(v > 0 && v < 10 ? 1 : 0)} ms`;
}

const PROBE_ERRORS = { dns: "域名解析失败", blocked: "内网地址，已拒绝", refused: "端口未开放", timeout: "超时" };

export function latencyText(l: Latency): string {
  if (l.ms === null) return l.error ? PROBE_ERRORS[l.error] : "超时";
  return milliseconds(l.ms) + (l.loss > 0 ? `（丢包 ${l.loss.toFixed(0)}%）` : "");
}

/** 只保留最大的单位，用在空间有限的地方。 */
export function shortDuration(secs: number): string {
  if (secs < 60) return "不到 1 分钟";
  if (secs < 3600) return `${Math.floor(secs / 60)} 分钟`;
  return secs < 86400 ? `${Math.floor(secs / 3600)} 小时` : `${Math.floor(secs / 86400)} 天`;
}

/** 精确到分钟的时长，例如“7 小时 30 分钟”。 */
export function spanText(secs: number): string {
  const minutes = Math.round(secs / 60);
  const parts: [number, string][] = [[Math.floor(minutes / 1440), "天"], [Math.floor((minutes % 1440) / 60), "小时"], [minutes % 60, "分钟"]];
  return parts.filter(([n]) => n > 0).map(([n, unit]) => `${n} ${unit}`).join(" ") || "0 分钟";
}

export const systemText = (host: Pick<Node["host"], "platform" | "cpu_cores"> & { os?: string }) =>
  [(host.platform || host.os || "").replace(/^[a-z]/, (c) => c.toUpperCase()) || "等待首次上报", host.cpu_cores > 0 && `${host.cpu_cores} 核`].filter(Boolean).join(" · ");

export function expiryText(days: number): string {
  return days < 0 ? `已过期 ${-days} 天` : days === 0 ? "今天到期" : `${days} 天后`;
}

export interface Issue {
  kind: "offline" | "disk" | "traffic" | "expiry";
  severe: boolean;
  title: string;
  detail: string;
}

/** 需要处理的问题。流量和到期的阈值与后端的提醒一致。 */
export function issues(node: Node): Issue[] {
  const list: Issue[] = [];
  const { metrics: m, meta } = node;
  if (!node.online && node.last_seen) list.push({ kind: "offline", severe: true, title: "节点离线", detail: `最后在线 ${dateTime(node.last_seen)}` });
  if (node.online && m && m.disk_total > 0 && m.disk_used / m.disk_total >= 0.9)
    list.push({
      kind: "disk",
      severe: true,
      title: "磁盘空间不足",
      detail: `已使用 ${((m.disk_used / m.disk_total) * 100).toFixed(0)}%，还剩 ${bytes(m.disk_total - m.disk_used)}。`,
    });
  if (meta.traffic_limit > 0 && node.traffic_used / meta.traffic_limit >= 0.8)
    list.push({
      kind: "traffic",
      severe: node.traffic_used >= meta.traffic_limit,
      title: node.traffic_used >= meta.traffic_limit ? "本月流量已用完" : "本月流量即将用完",
      detail: `已用 ${bytes(node.traffic_used)} / ${bytes(meta.traffic_limit)}。`,
    });
  if (meta.expires_on) {
    const days = daysUntil(meta.expires_on);
    if (days <= 7) list.push({ kind: "expiry", severe: days < 0, title: days < 0 ? "已过期" : "即将到期", detail: `到期日 ${meta.expires_on}（${expiryText(days)}）。` });
  }
  return list;
}
