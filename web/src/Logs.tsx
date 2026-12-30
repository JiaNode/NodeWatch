import { CircleAlertIcon, InfoIcon, RefreshCwIcon, TriangleAlertIcon } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";
import { api, type LogCategory, type LogEntry } from "./api";
import { Empty, ErrorText, errorMessage, Segmented } from "./common";
import { dateTime } from "./format";
import { SettingsPage } from "./SettingsPage";

const CATEGORIES: { value: LogCategory | ""; label: string }[] = [
  { value: "", label: "全部" },
  { value: "auth", label: "登录与安全" },
  { value: "action", label: "操作" },
  { value: "node", label: "节点" },
  { value: "system", label: "系统" },
];
const LEVELS = {
  info: { icon: InfoIcon, label: "信息", className: "text-muted-foreground" },
  warn: { icon: TriangleAlertIcon, label: "警告", className: "text-warning" },
  error: { icon: CircleAlertIcon, label: "错误", className: "text-destructive" },
};

export function Logs() {
  const [category, setCategory] = useState<LogCategory | "">("");
  const [problems, setProblems] = useState(false);
  const [input, setInput] = useState("");
  const [query, setQuery] = useState("");
  const [data, setData] = useState<{ logs: LogEntry[]; more: boolean } | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const latest = useRef(0); // 只采用最后一次请求的结果，避免快速切换筛选时错乱

  const load = useCallback(
    async (before?: number) => {
      const request = ++latest.current;
      setBusy(true);
      try {
        const page = await api.logs({ category, problems, query, before });
        if (request !== latest.current) return;
        setData((old) => (before && old ? { logs: [...old.logs, ...page.logs], more: page.more } : page));
        setError("");
      } catch (e) {
        if (request !== latest.current) return;
        setError(errorMessage(e));
      }
      setBusy(false);
    },
    [category, problems, query],
  );
  useEffect(() => void load(), [load]);
  useEffect(() => {
    const timer = setTimeout(() => setQuery(input.trim()), 300);
    return () => clearTimeout(timer);
  }, [input]);

  const filtered = category !== "" || problems || query !== "";
  return (
    <SettingsPage
      description="登录、管理操作、节点上下线和系统错误。保留 90 天，每类有数量上限。"
      action={
        <Button variant="outline" onClick={() => load()} disabled={busy}>
          <RefreshCwIcon />
          刷新
        </Button>
      }
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <Segmented label="日志类别" value={category} options={CATEGORIES} onChange={setCategory} />
        <Label className="font-normal">
          <Checkbox checked={problems} onCheckedChange={(v) => setProblems(v === true)} />
          只看警告和错误
        </Label>
        <Input type="search" aria-label="搜索日志" placeholder="搜索内容、用户或 IP" maxLength={100} className="sm:ml-auto sm:w-52" value={input} onChange={(e) => setInput(e.target.value)} />
      </div>
      <ErrorText>{error}</ErrorText>
      {!data && !error && <p className="text-sm text-muted-foreground">加载中…</p>}
      {data && !data.logs.length && (
        <Empty title={filtered ? "没有符合条件的日志" : "还没有日志"}>
          <p>{filtered ? "换个类别或关键词试试。" : "之后的登录和操作会显示在这里。"}</p>
        </Empty>
      )}
      {data && data.logs.length > 0 && (
        <Card className="gap-0 py-0">
          <ul className="divide-y text-sm" aria-busy={busy}>
            {data.logs.map((l) => <Entry key={l.id} log={l} />)}
          </ul>
        </Card>
      )}
      {data?.more && (
        <Button variant="outline" className="justify-self-center" disabled={busy} onClick={() => load(data.logs.at(-1)?.id)}>
          {busy ? "加载中…" : "加载更早的日志"}
        </Button>
      )}
    </SettingsPage>
  );
}

function Entry({ log }: { log: LogEntry }) {
  const level = LEVELS[log.level];
  const details = [dateTime(log.ts), log.actor, log.ip, log.count > 1 && `重复 ${log.count} 次，始于 ${dateTime(log.first_at)}`];
  return (
    <li className="flex gap-3 px-4 py-3">
      <level.icon className={cn("mt-0.5 size-4 shrink-0", level.className)} role="img" aria-label={level.label} />
      <div className="grid min-w-0 flex-1 gap-1">
        <p className="wrap-anywhere">{log.message}</p>
        <p className="text-xs wrap-anywhere text-muted-foreground tabular-nums">{details.filter(Boolean).join(" · ")}</p>
      </div>
    </li>
  );
}
