import { ChevronDownIcon } from "lucide-react";
import { type ReactNode, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { api, type Node, tryRequest } from "./api";
import { ErrorText, errorMessage } from "./common";
import { Command, Field } from "./form";
import { Section } from "./SettingsPage";

type Rows = [name: string, text: string][];

interface Endpoint {
  method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** {id} 会替换成所选节点的 ID。 */
  path: string;
  title: string;
  /** 空表示无需鉴权。 */
  scope: string;
  note?: string;
  params?: Rows;
  /** 命令里的查询参数，可以包含 shell 表达式。 */
  query?: string;
  /** 在页面上发送时使用的查询参数。 */
  liveQuery?: () => string;
  body?: string;
  fields?: Rows;
  /** 命令里保留 NODE_ID，避免误复制后操作了真实节点。 */
  placeholder?: boolean;
}

const HOUR = "from=$(($(date +%s)-3600))&to=$(date +%s)";
const lastHour = () => {
  const now = Math.floor(Date.now() / 1000);
  return `from=${now - 3600}&to=${now}`;
};
const RANGE: Rows = [
  ["from、to", "开始和结束时间，Unix 秒，最近 90 天内。最多返回 500 个点，范围越大每个点代表的时间越长"],
];

const ENDPOINTS: Endpoint[] = [
  {
    method: "GET", path: "/api/v1/nodes", title: "节点列表和最新指标", scope: "nodes:read",
    fields: [
      ["nodes[].id", "节点 ID，其他接口会用到"],
      ["online、last_seen", "是否在线，最后在线时间（Unix 秒）"],
      ["metrics", "最近一次上报：cpu（%）、mem_used / mem_total（字节）、disk_used / disk_total、load1、tcp、udp、uptime（秒）等。取不到的为 null"],
      ["rx_rate、tx_rate", "下行和上行网速，字节每秒"],
      ["disk_read_rate、disk_write_rate", "硬盘读写速度，字节每秒；旧版 agent 为 null"],
      ["traffic_used", "本周期已用流量，字节，已包含手动校正"],
      ["traffic_adjust", "手动校正的差额，0 表示没有校正"],
      ["latency[]", "到各监测目标的延迟 ms 和丢包率 loss（%）"],
      ["meta", "分组、标签、到期日、流量上限等手动填写的信息"],
    ],
  },
  {
    method: "GET", path: "/api/v1/nodes/{id}/metrics", title: "性能历史", scope: "metrics:read", params: RANGE, query: HOUR, liveQuery: lastHour,
    fields: [
      ["step", "每个点代表的秒数"],
      ["points[]", "ts、cpu、load1、mem_used、mem_total、disk_used、disk_total、rx_rate、tx_rate、tcp、udp、disk_read_rate、disk_write_rate，均为平均值；没有数据为 null"],
    ],
  },
  {
    method: "GET", path: "/api/v1/nodes/{id}/latency", title: "延迟和丢包历史", scope: "metrics:read", params: RANGE, query: HOUR, liveQuery: lastHour,
    fields: [["probes[].points[]", "ts、ms（毫秒，全部失败时为 null）、loss（%）"]],
  },
  {
    method: "GET", path: "/api/v1/nodes/{id}/traffic", title: "每日流量", scope: "metrics:read", params: [["days", "最近多少天，1–400"]], query: "days=30", liveQuery: () => "days=30",
    fields: [["days[]", "day、rx（下行）、tx（上行），字节"], ["period_start、next_reset", "本周期开始日和下次重置日"]],
  },
  {
    method: "POST", path: "/api/v1/enroll-codes", title: "生成注册码", scope: "nodes:write", body: '{"name":"东京-1"}', note: "用来添加新节点，10 分钟内有效，只能使用一次。",
    fields: [["code", "注册码"], ["server", "agent 要连接的面板地址"], ["expires_at", "过期时间，Unix 秒"]],
  },
  {
    method: "PATCH", path: "/api/v1/nodes/{id}", title: "修改节点名称和信息", scope: "nodes:write", body: '{"name":"新名称"}', note: "成功时返回 204，没有内容。也可以传 meta，但它会整体替换：请先从节点列表读取现有的 meta，改好后完整传回，否则没传的字段会被清空。",
  },
  {
    method: "PUT", path: "/api/v1/nodes/{id}/traffic-correction", title: "校正本周期已用流量", scope: "nodes:write", body: '{"used":107374182400}', params: [["used", "现在的已用流量，字节，按节点的计费方式计算。示例为 100 GB"]], note: "成功时返回 204。之后的流量继续累加，下次重置后失效。",
  },
  { method: "DELETE", path: "/api/v1/nodes/{id}/traffic-correction", title: "取消流量校正", scope: "nodes:write", note: "成功时返回 204。" },
  { method: "DELETE", path: "/api/v1/nodes/{id}", title: "删除节点", scope: "nodes:write", placeholder: true, note: "把 NODE_ID 换成节点列表中的 id。会立即删除节点和全部历史数据，并让它的凭证失效，无法恢复。" },
  { method: "GET", path: "/api/v1/public/status", title: "公开状态页数据", scope: "", note: "没有开启状态页时返回 404。默认只有百分比；在“状态页”打开“硬件详情”后，每个节点会多出 hardware，含 CPU 型号和内存、磁盘容量等。" },
  { method: "GET", path: "/healthz", title: "面板是否正常", scope: "", note: "正常时返回 ok，适合给外部监控使用。" },
];

const ERRORS: Rows = [
  ["400", "参数不正确，error 里有说明"],
  ["401", "没有提供 API Key，或 Key 无效、已过期、已删除"],
  ["403", "Key 缺少这项权限，或当前 IP 不在白名单"],
  ["404", "节点不存在，或地址写错"],
  ["429", "请求过于频繁，稍后再试"],
];

export function ApiDocs() {
  const [nodes, setNodes] = useState<Node[]>([]);
  const [chosen, setChosen] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    api.nodes().then(setNodes, (e) => setError(errorMessage(e)));
  }, []);
  const node = chosen || nodes[0]?.id || "";
  return (
    <div className="grid gap-5">
      <Section title="开始使用" description="先在“API Key”里创建一个 Key，再在终端中运行下面两行，把示例 Key 换成你自己的。后面的命令都会用到它们。">
        <Command text={`export BASE=${location.origin}\nexport KEY=nw_你的Key`} />
        <ErrorText>{error}</ErrorText>
        {nodes.length > 0 && (
          <Field label="示例使用的节点" hint="下面的命令会自动填入这个节点的 ID" className="sm:max-w-80">
            <NativeSelect value={node} onChange={(e) => setChosen(e.target.value)}>
              {nodes.map((n) => <NativeSelectOption key={n.id} value={n.id}>{n.name}</NativeSelectOption>)}
            </NativeSelect>
          </Field>
        )}
      </Section>

      <Card className="gap-0 divide-y py-0">
        {ENDPOINTS.map((e) => <EndpointDoc key={e.method + e.path} endpoint={e} node={node} />)}
      </Card>

      <Section title="出错时" description={<>响应为 {'{"error":"说明"}'}，可根据状态码判断原因。命令里加上 -i 可以看到状态码。</>}>
        <Definitions rows={ERRORS} />
        <p className="text-sm text-muted-foreground">
          通知、监测目标、状态页和账号等管理接口只接受网页登录，API Key 不能调用。完整列表见{" "}
          <a className="text-foreground underline underline-offset-4" href="https://github.com/JiaNode/NodeWatch#api" target="_blank" rel="noreferrer">项目说明</a>。
        </p>
      </Section>
    </div>
  );
}

function curl(e: Endpoint, path: string) {
  const parts = ["curl"];
  if (e.method !== "GET" && !(e.method === "POST" && e.body)) parts.push(`-X ${e.method}`);
  if (e.scope) parts.push('-H "Authorization: Bearer $KEY"');
  if (e.body) parts.push(`-H "Content-Type: application/json" -d '${e.body}'`);
  return [...parts, `"$BASE${path}${e.query ? `?${e.query}` : ""}"`].join(" ");
}

function EndpointDoc({ endpoint: e, node }: { endpoint: Endpoint; node: string }) {
  const [result, setResult] = useState<{ status: number; ms: number; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const path = e.path.replace("{id}", (!e.placeholder && node) || "NODE_ID");
  useEffect(() => setResult(null), [path]);
  const send = async () => {
    setBusy(true);
    setError("");
    try {
      const r = await tryRequest(path + (e.liveQuery ? `?${e.liveQuery()}` : ""));
      setResult({ ...r, text: pretty(r.text) });
    } catch {
      setError("无法连接面板，请检查网络");
    }
    setBusy(false);
  };
  return (
    <details className="group">
      <summary className="flex cursor-pointer list-none flex-wrap items-center gap-x-3 gap-y-1 rounded-md px-5 py-4 outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 [&::-webkit-details-marker]:hidden">
        <Badge variant="secondary" className="w-16 font-mono">{e.method}</Badge>
        <span className="font-medium">{e.title}</span>
        <code className="order-last w-full font-mono text-xs wrap-anywhere text-muted-foreground sm:order-none sm:w-auto sm:flex-1">{e.path}</code>
        <ChevronDownIcon className="ml-auto size-4 text-muted-foreground transition-transform group-open:rotate-180" aria-hidden="true" />
      </summary>
      <div className="grid min-w-0 gap-4 px-5 pb-5 text-sm">
        <p className="text-muted-foreground">
          {e.scope ? <>需要权限 <code className="font-mono text-foreground">{e.scope}</code>。</> : "无需登录或 API Key。"}
          {e.note}
        </p>
        {e.params && <Group title={e.body ? "请求内容" : "参数"}><Definitions rows={e.params} /></Group>}
        <Group title="测试命令"><Command text={curl(e, path)} /></Group>
        {e.fields && <Group title="返回内容"><Definitions rows={e.fields} /></Group>}
        {e.method === "GET" && (
          <div className="grid min-w-0 gap-3">
            <div className="flex flex-wrap items-center gap-3">
              <Button variant="outline" size="sm" onClick={send} disabled={busy || (e.path.includes("{id}") && !node)}>{busy ? "发送中…" : "在这里试一下"}</Button>
              <span role="status" className="text-muted-foreground tabular-nums">
                {result ? `HTTP ${result.status} · ${result.ms} 毫秒` : e.scope && "使用当前的登录状态发送，不需要 API Key"}
              </span>
            </div>
            <ErrorText>{error}</ErrorText>
            {result && (
              <pre tabIndex={0} aria-label="返回结果" className="max-h-96 overflow-auto rounded-md border bg-muted/50 p-3 font-mono text-xs leading-relaxed">{result.text}</pre>
            )}
          </div>
        )}
      </div>
    </details>
  );
}

function pretty(text: string) {
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="grid min-w-0 gap-2">
      <h3 className="font-medium">{title}</h3>
      {children}
    </div>
  );
}

function Definitions({ rows }: { rows: Rows }) {
  return (
    <dl className="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[minmax(0,14rem)_1fr] sm:gap-y-2">
      {rows.map(([name, text]) => (
        <div key={name} className="contents">
          <dt className="font-mono text-xs leading-5 wrap-anywhere">{name}</dt>
          <dd className="mb-2 text-muted-foreground sm:mb-0">{text}</dd>
        </div>
      ))}
    </dl>
  );
}
