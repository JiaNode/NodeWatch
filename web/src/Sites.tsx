import { ExternalLinkIcon, PencilIcon, PlusIcon, Trash2Icon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import { api, type Site } from "./api";
import { Empty, ErrorText, errorMessage } from "./common";
import { Actions, Confirm, Field, Modal, useSubmit } from "./form";
import { dateTime, milliseconds } from "./format";
import { SettingsPage } from "./SettingsPage";

type Draft = Pick<Site, "id" | "name" | "url" | "expect_status">;
const EMPTY: Draft = { id: 0, name: "", url: "", expect_status: 0 };

export function Sites() {
  const [data, setData] = useState<{ sites: Site[]; max: number } | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<Draft | null>(null);
  const [deleting, setDeleting] = useState<Site | null>(null);
  const load = useCallback(async () => {
    try {
      setData(await api.sites());
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);
  useEffect(() => void load(), [load]);
  // 刚添加的网站几秒内就有结果，所以等待时刷新得更勤
  const waiting = data?.sites.some((s) => !s.checked_at) ?? false;
  useEffect(() => {
    const timer = setInterval(() => document.hidden || void load(), waiting ? 3000 : 30000);
    return () => clearInterval(timer);
  }, [load, waiting]);

  const full = data !== null && data.sites.length >= data.max;
  const add = data && (
    <Button disabled={full} onClick={() => setEditing(EMPTY)}>
      {!full && <PlusIcon />}
      {full ? `最多 ${data.max} 个` : "添加网站"}
    </Button>
  );
  return (
    <SettingsPage description="由面板每分钟访问一次，检查网站能否打开、HTTPS 证书何时到期。" action={data?.sites.length ? add : undefined}>
      <ErrorText>{error}</ErrorText>
      {!data && !error && <p className="text-sm text-muted-foreground">加载中…</p>}
      {data && !data.sites.length && (
        <Empty title="还没有监测的网站">
          <p>添加一个网址，在打不开或证书快到期时收到通知。</p>
          <div className="mt-4">{add}</div>
        </Empty>
      )}
      {data && data.sites.length > 0 && (
        <Card className="gap-0 divide-y py-0">
          {data.sites.map((s) => (
            <Row key={s.id} site={s} onEdit={() => setEditing(s)} onDelete={() => setDeleting(s)} />
          ))}
        </Card>
      )}
      {editing && (
        <Edit
          site={editing}
          onDone={() => {
            setEditing(null);
            void load();
          }}
          onClose={() => setEditing(null)}
        />
      )}
      {deleting && (
        <Confirm
          title={`删除“${deleting.name}”？`}
          description="会同时删除它的全部检测记录。"
          action="删除"
          onConfirm={async () => {
            await api.deleteSite(deleting.id);
            await load();
          }}
          onClose={() => setDeleting(null)}
        />
      )}
    </SettingsPage>
  );
}

function Row({ site: s, onEdit, onDelete }: { site: Site; onEdit: () => void; onDelete: () => void }) {
  return (
    <div className="grid grid-cols-1 gap-3 px-5 py-4">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h2 className="font-medium wrap-anywhere">{s.name}</h2>
            <Badge variant="outline" className={cn(s.checked_at > 0 && (s.ok ? "text-success" : "border-destructive/40 bg-destructive/10 text-destructive"))}>
              {!s.checked_at ? "等待检测" : s.ok ? "正常" : "异常"}
            </Badge>
          </div>
          <a href={s.url} target="_blank" rel="noreferrer noopener" className="mt-1 inline-flex max-w-full items-center gap-1 text-sm text-muted-foreground hover:text-foreground">
            <span className="truncate">{s.url}</span>
            <ExternalLinkIcon className="size-3.5 shrink-0" aria-label="在新标签页打开" />
          </a>
        </div>
        <Button variant="ghost" size="icon" onClick={onEdit} aria-label={`编辑 ${s.name}`}><PencilIcon /></Button>
        <Button variant="ghost" size="icon" onClick={onDelete} aria-label={`删除 ${s.name}`}><Trash2Icon /></Button>
      </div>
      {s.checked_at > 0 && !s.ok && (
        <p className="text-sm wrap-anywhere text-destructive">
          {s.error}，始于 {dateTime(s.fail_since)}
        </p>
      )}
      <dl className="grid grid-cols-2 gap-x-6 gap-y-3 text-sm sm:grid-cols-4">
        <Item label={s.avg_ms_24h === null ? "响应时间" : `响应时间（平均 ${milliseconds(s.avg_ms_24h)}）`} value={s.checked_at && s.ok ? milliseconds(s.ms) : "—"} />
        <Item label="24 小时可用率" value={percent(s.uptime_24h)} />
        <Item label="30 天可用率" value={percent(s.uptime_30d)} />
        <Certificate site={s} />
      </dl>
      <Hours hours={s.hours} />
    </div>
  );
}

function Item({ label, value, className }: { label: string; value: string; className?: string }) {
  return (
    <div>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className={cn("tabular-nums", className)}>{value}</dd>
    </div>
  );
}

function Certificate({ site: s }: { site: Site }) {
  if (!s.cert_expires_at) return <Item label="证书" value="—" />;
  const days = Math.floor((s.cert_expires_at - Date.now() / 1000) / 86400);
  return (
    <Item
      label={`证书到期 ${new Date(s.cert_expires_at * 1000).toLocaleDateString("zh-CN")}`}
      value={days < 0 ? "已过期" : `还剩 ${days} 天`}
      className={days <= 3 ? "text-destructive" : days <= 14 ? "text-warning" : undefined}
    />
  );
}

/** 向下取整，避免有过故障却显示 100%。 */
const percent = (v: number | null) => (v === null ? "—" : `${v === 100 ? 100 : (Math.floor(v * 100) / 100).toFixed(2)}%`);

function Hours({ hours }: { hours: Site["hours"] }) {
  const failed = hours.filter((h) => h.ok < h.total).length;
  return (
    <div>
      <div className="flex h-6 gap-0.5" role="img" aria-label={`最近 24 小时，${failed ? `其中 ${failed} 个小时有异常` : "没有异常"}`}>
        {hours.map((h) => (
          <span
            key={h.hour}
            className={cn("flex-1 rounded-sm", !h.total ? "bg-muted" : h.ok === h.total ? "bg-success-mark" : h.ok ? "bg-warning-mark" : "bg-destructive")}
            title={`${new Date(h.hour * 1000).toLocaleString("zh-CN", { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })} 起 1 小时：${h.total ? `${h.total} 次检测，失败 ${h.total - h.ok} 次` : "没有数据"}`}
          />
        ))}
      </div>
      <div className="mt-1 flex justify-between text-xs text-muted-foreground" aria-hidden="true">
        <span>24 小时前</span>
        <span>现在</span>
      </div>
    </div>
  );
}

function Edit({ site, onDone, onClose }: { site: Draft; onDone: () => void; onClose: () => void }) {
  const { busy, error, submit } = useSubmit(async (form) => {
    await api.saveSite({
      id: site.id,
      name: String(form.get("name")),
      url: String(form.get("url")).trim(),
      expect_status: Number(form.get("expect_status") || 0),
    });
    onDone();
  });
  return (
    <Modal
      title={site.id ? "编辑网站" : "添加网站"}
      description={site.id ? "修改网址后，旧网址的可用率记录会清除。" : undefined}
      onClose={onClose}
    >
      <form onSubmit={submit} className="grid gap-5">
        <Field label="名称">
          <Input name="name" defaultValue={site.name} maxLength={64} required placeholder="例如：官网" />
        </Field>
        <Field label="网址">
          <Input name="url" type="url" defaultValue={site.url} maxLength={2000} required placeholder="https://example.com" />
        </Field>
        <Field label="期望的状态码（可选）" hint="留空表示 200–299 都算正常；填 3xx 时不跟随跳转">
          <Input name="expect_status" type="number" min={200} max={599} defaultValue={site.expect_status || ""} />
        </Field>
        {error}
        <Actions>
          <Button type="button" variant="outline" onClick={onClose}>取消</Button>
          <Button disabled={busy}>保存</Button>
        </Actions>
      </form>
    </Modal>
  );
}
