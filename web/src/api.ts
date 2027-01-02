export interface Metrics {
  cpu: number | null;
  load1: number | null;
  load5: number | null;
  load15: number | null;
  swap_used: number;
  swap_total: number;
  mem_used: number;
  mem_total: number;
  disk_used: number;
  disk_total: number;
  net_rx_total: number;
  net_tx_total: number;
  /** 旧版 agent 没有这两项。 */
  disk_read_total?: number | null;
  disk_write_total?: number | null;
  uptime: number;
  tcp: number | null;
  udp: number | null;
  processes: number | null;
  temp: number | null;
  gpus: Gpu[] | null;
}

export interface Gpu {
  name: string;
  usage: number | null;
  mem_used: number;
  mem_total: number;
  temp: number | null;
}

export interface Latency {
  probe_id: number;
  name: string;
  ms: number | null;
  loss: number;
  error: "" | "dns" | "blocked" | "refused" | "timeout";
  avg_1h: number | null;
  min_1h: number | null;
  max_1h: number | null;
  tail_1h: number | null;
  loss_1h: number | null;
}

export interface Probe {
  id: number;
  name: string;
  host: string;
  port: number;
  all_nodes: boolean;
  node_ids: string[];
}

export interface LatencyHistory {
  from: number;
  to: number;
  step: number;
  probes: { id: number; name: string; host: string; port: number; points: { ts: number; ms: number | null; loss: number }[] }[];
}

export interface TrafficHistory {
  days: { day: string; rx: number; tx: number }[];
  period_start: string;
  next_reset: string;
}

export interface NodeMeta {
  group: string;
  note: string;
  public_note: string;
  region: string;
  tags: string[];
  price: string;
  price_amount: number;
  currency: string;
  cycle_days: number;
  auto_renewal: boolean;
  expires_on: string;
  sort: number;
  public: boolean;
  traffic_limit: number;
  traffic_mode: "sum" | "out" | "max";
  reset_day: number;
}

export interface Node {
  id: string;
  name: string;
  online: boolean;
  host: {
    hostname: string;
    os: string;
    platform: string;
    arch: string;
    cpu_model: string;
    cpu_cores: number;
    cpu_physical_cores: number;
    kernel: string;
    virt: string;
    agent_version: string;
    /** 指定统计的网卡，空表示自动选择。 */
    nics: string;
  };
  created_at: number;
  last_seen: number;
  metrics: Metrics | null;
  sampled_at: number;
  ip: string;
  latency: Latency[];
  rx_rate: number;
  tx_rate: number;
  disk_read_rate: number | null;
  disk_write_rate: number | null;
  meta: NodeMeta;
  region: string;
  region_source: "" | "manual" | "db-ip" | "maxmind" | "other";
  traffic_rx: number;
  traffic_tx: number;
  traffic_used: number;
  /** 手动校正的差额，已计入 traffic_used。 */
  traffic_adjust: number;
}

/** 公开状态页额外公开的内容。 */
export interface PublicShow {
  metrics: boolean;
  latency: boolean;
  traffic: boolean;
  info: boolean;
  billing: boolean;
  conns: boolean;
  disk_io: boolean;
  hardware: boolean;
}

/** 硬件详情，不含内核版本；节点离线时用量为 null。 */
export interface PublicHardware {
  cpu_model: string;
  arch: string;
  virt: string;
  mem_used: number | null;
  mem_total: number | null;
  disk_used: number | null;
  disk_total: number | null;
  swap_used: number | null;
  /** 0 表示没有启用。 */
  swap_total: number | null;
  processes: number | null;
}

export interface PublicNode {
  /** 只用于公开接口，不是真实的节点 ID；没有可查看的详情时省略。 */
  id?: string;
  name: string;
  group: string;
  note: string;
  online: boolean;
  cpu: number | null;
  mem: number | null;
  disk: number | null;
  rx_rate: number;
  tx_rate: number;
  uptime: number;
  latency?: Pick<Latency, "probe_id" | "name" | "ms" | "loss">[];
  traffic?: { rx: number; tx: number; used: number; limit: number; mode: NodeMeta["traffic_mode"] };
  info?: { os: string; cpu_cores: number; region: string; region_source: Node["region_source"]; tags: string[] };
  hardware?: PublicHardware;
  tcp?: number;
  udp?: number;
  disk_read_rate?: number;
  disk_write_rate?: number;
  billing?: { expires_on: string; price: string; auto_renewal: boolean };
}

export interface PublicStatus {
  title: string;
  show: PublicShow;
  nodes: PublicNode[];
}

export interface StatusPageSettings {
  enabled: boolean;
  title: string;
  show: PublicShow;
}

export interface ApiKey {
  id: number;
  name: string;
  scopes: string[];
  allowed_ips: string[];
  expires_at: number;
  last_used_at: number;
  last_used_ip: string;
}

export interface NewApiKey {
  name: string;
  scopes: string[];
  allowed_ips: string[];
  days: number;
  password: string;
  code: string;
}

export interface Session {
  username: string;
  csrf_token: string;
  version: string;
}

export interface EnrollCode {
  code: string;
  expires_at: number;
  server: string;
}

export interface LoginSession {
  id: string;
  created_at: number;
  last_seen: number;
  ip: string;
  user_agent: string;
  current: boolean;
}

export interface TotpStatus {
  enabled: boolean;
  recovery_left: number;
}

export interface TotpSetup {
  secret: string;
  uri: string;
}

export interface RecoveryCodes {
  recovery_codes: string[];
}

export interface Point {
  ts: number;
  cpu: number | null;
  load1: number | null;
  mem_used: number | null;
  mem_total: number | null;
  disk_used: number | null;
  disk_total: number | null;
  rx_rate: number | null;
  tx_rate: number | null;
  tcp: number | null;
  udp: number | null;
  disk_read_rate: number | null;
  disk_write_rate: number | null;
}

export interface History {
  from: number;
  to: number;
  step: number;
  points: Point[];
}

export type Channel = "telegram" | "webhook" | "bark" | "email";

export interface EmailSettings {
  enabled: boolean;
  host: string;
  port: number;
  security: "tls" | "starttls";
  username: string;
  /** 留空时用 username。 */
  from: string;
  to: string[];
}

export type RuleKind = "cpu" | "mem" | "disk" | "latency" | "loss" | "conn" | "rx" | "tx";

export interface Site {
  id: number;
  name: string;
  url: string;
  /** 0 表示 2xx 都算正常。 */
  expect_status: number;
  /** 0 表示还没检测过。 */
  checked_at: number;
  ok: boolean;
  status: number;
  ms: number;
  error: string;
  cert_expires_at: number;
  fail_since: number;
  uptime_24h: number | null;
  uptime_30d: number | null;
  avg_ms_24h: number | null;
  hours: { hour: number; total: number; ok: number }[];
}

/** threshold 的单位是百分比，延迟为毫秒，连接数为个，网速为 Mbps。 */
export interface AlertRule {
  enabled: boolean;
  threshold: number;
  minutes: number;
}

export interface AlertEvent {
  id: number;
  node_name: string;
  kind: RuleKind | "offline" | "site";
  target_name: string;
  value: number;
  offline_since: number;
  fired_at: number;
  resolved_at: number | null;
}

export interface Alerts {
  enabled: boolean;
  grace_sec: number;
  expiry: boolean;
  traffic: boolean;
  rules: Record<RuleKind, AlertRule>;
  sites: boolean;
  telegram: { enabled: boolean; chat_id: string; has_token: boolean };
  webhook: { enabled: boolean; url_hint: string; has_secret: boolean };
  bark: { enabled: boolean; server: string; has_key: boolean };
  email: EmailSettings & { has_password: boolean };
  backlog: Record<Channel, { pending: number; last_error: string }>;
  events: AlertEvent[];
}

/** 密钥字段省略表示保留原值，空字符串表示清除。 */
export interface AlertsUpdate {
  password: string;
  code: string;
  enabled: boolean;
  grace_sec: number;
  expiry: boolean;
  traffic: boolean;
  rules: Record<RuleKind, AlertRule>;
  sites: boolean;
  telegram: { enabled: boolean; chat_id: string; token?: string };
  webhook: { enabled: boolean; url?: string; secret?: string };
  bark: { enabled: boolean; server: string; key?: string };
  email: EmailSettings & { password?: string };
}

export type LogCategory = "auth" | "action" | "node" | "system";

export interface LogEntry {
  id: number;
  first_at: number;
  ts: number;
  level: "info" | "warn" | "error";
  category: LogCategory;
  actor: string;
  ip: string;
  message: string;
  count: number;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly reason?: string,
  ) {
    super(message);
  }
}

let csrf = "";

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET") headers["X-CSRF-Token"] = csrf;
  let res: Response;
  try {
    res = await fetch(`/api/v1${path}`, {
      method,
      headers,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "无法连接面板，请检查网络");
  }
  if (!res.ok) {
    const data = await res.json().catch(() => null);
    throw new ApiError(res.status, data?.error ?? `请求失败（HTTP ${res.status}）`, data?.reason);
  }
  return res.status === 204 ? (undefined as T) : res.json();
}

/** 供接口文档页发送只读请求，原样返回结果。 */
export async function tryRequest(path: string): Promise<{ status: number; ms: number; text: string }> {
  const start = performance.now();
  const res = await fetch(path);
  const text = await res.text();
  return { status: res.status, ms: Math.round(performance.now() - start), text };
}

async function withSession(request: Promise<Session>): Promise<Session> {
  const session = await request;
  csrf = session.csrf_token;
  return session;
}

export const api = {
  session: () => withSession(call("GET", "/session")),
  login: (username: string, password: string, code: string) =>
    withSession(call("POST", "/login", { username, password, code })),
  logout: () => call<void>("POST", "/logout"),
  sessions: async () => (await call<{ sessions: LoginSession[] }>("GET", "/sessions")).sessions,
  revokeSession: (id: string) => call<void>("DELETE", `/sessions/${encodeURIComponent(id)}`),
  revokeOtherSessions: () => call<void>("DELETE", "/sessions"),
  changePassword: (update: { password: string; code: string; new_password: string; revoke_api_keys: boolean }) => call<void>("PUT", "/password", update),
  totp: () => call<TotpStatus>("GET", "/2fa"),
  totpSetup: (password: string) => call<TotpSetup>("POST", "/2fa/setup", { password, code: "" }),
  totpEnable: (code: string) => call<RecoveryCodes>("POST", "/2fa/enable", { code }),
  totpRecoveryCodes: (password: string, code: string) =>
    call<RecoveryCodes>("POST", "/2fa/recovery-codes", { password, code }),
  totpDisable: (password: string, code: string) => call<void>("POST", "/2fa/disable", { password, code }),
  nodes: async () => (await call<{ nodes: Node[] }>("GET", "/nodes")).nodes,
  history: (id: string, from: number, to: number) =>
    call<History>("GET", `/nodes/${id}/metrics?from=${from}&to=${to}`),
  latency: (id: string, from: number, to: number) =>
    call<LatencyHistory>("GET", `/nodes/${id}/latency?from=${from}&to=${to}`),
  traffic: (id: string, days: number) => call<TrafficHistory>("GET", `/nodes/${id}/traffic?days=${days}`),
  probes: () => call<{ probes: Probe[]; max: number }>("GET", "/probes"),
  saveProbe: (probe: Probe) => call<void>(probe.id ? "PUT" : "POST", probe.id ? `/probes/${probe.id}` : "/probes", probe),
  deleteProbe: (id: number) => call<void>("DELETE", `/probes/${id}`),
  sites: () => call<{ sites: Site[]; max: number }>("GET", "/sites"),
  saveSite: ({ id, ...site }: Pick<Site, "id" | "name" | "url" | "expect_status">) => call<void>(id ? "PUT" : "POST", id ? `/sites/${id}` : "/sites", site),
  deleteSite: (id: number) => call<void>("DELETE", `/sites/${id}`),
  alerts: () => call<Alerts>("GET", "/alerts"),
  saveAlerts: (update: AlertsUpdate) => call<void>("PUT", "/alerts", update),
  logs: ({ category, problems, query, before }: { category: LogCategory | ""; problems: boolean; query: string; before?: number }) => {
    const q = new URLSearchParams();
    if (category) q.set("category", category);
    if (problems) q.set("problems", "1");
    if (query) q.set("q", query);
    if (before) q.set("before", String(before));
    return call<{ logs: LogEntry[]; more: boolean }>("GET", `/logs?${q}`);
  },
  testAlert: (channel: Channel) => call<void>("POST", "/alerts/test", { channel }),
  createEnrollCode: (name: string) => call<EnrollCode>("POST", "/enroll-codes", { name }),
  update: (id: string, name: string, meta: NodeMeta) => call<void>("PATCH", `/nodes/${id}`, { name, meta }),
  correctTraffic: (id: string, used: number) => call<void>("PUT", `/nodes/${id}/traffic-correction`, { used }),
  clearTrafficCorrection: (id: string) => call<void>("DELETE", `/nodes/${id}/traffic-correction`),
  publicStatus: () => call<PublicStatus>("GET", "/public/status"),
  statusPage: () => call<StatusPageSettings>("GET", "/status-page"),
  saveStatusPage: (settings: StatusPageSettings) => call<void>("PUT", "/status-page", settings),
  apiKeys: async () => (await call<{ keys: ApiKey[] }>("GET", "/api-keys")).keys,
  createApiKey: async (key: NewApiKey) => (await call<{ key: string }>("POST", "/api-keys", key)).key,
  deleteApiKey: (id: number) => call<void>("DELETE", `/api-keys/${id}`),
  remove: (id: string) => call<void>("DELETE", `/nodes/${id}`),
};

/** 历史图表的数据来源：后台用登录后的接口，状态页用公开接口。 */
export type HistorySource = Pick<typeof api, "history" | "latency" | "traffic">;

export const publicSource: HistorySource = {
  history: (id, from, to) => call<History>("GET", `/public/nodes/${id}/metrics?from=${from}&to=${to}`),
  latency: (id, from, to) => call<LatencyHistory>("GET", `/public/nodes/${id}/latency?from=${from}&to=${to}`),
  traffic: (id, days) => call<TrafficHistory>("GET", `/public/nodes/${id}/traffic?days=${days}`),
};
