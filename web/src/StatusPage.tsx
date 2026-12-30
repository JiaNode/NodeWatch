import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ApiError, api, type PublicStatus, type StatusPageSettings } from "./api";
import { ErrorText, errorMessage, StatusDot, ThemeMenu } from "./common";
import { Actions, Command, Field, Toggle, useSubmit } from "./form";
import { bytes, grouped, shortDuration } from "./format";
import { Meter } from "./Meter";
import { Section, SettingsPage } from "./SettingsPage";

/** 无需登录的公开状态页。 */
export function StatusPage() {
  const [data, setData] = useState<PublicStatus | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let stopped = false;
    let timer: number | undefined;
    const load = async () => {
      try {
        const next = await api.publicStatus();
        if (stopped) return;
        setData(next);
        setError("");
        document.title = next.title;
      } catch (e) {
        if (stopped) return;
        if (e instanceof ApiError && e.status === 404) setData(null);
        setError(errorMessage(e));
      }
      timer = window.setTimeout(load, 5000); // 上一次完成后再计时，避免慢网络下请求堆积
    };
    load();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
  }, []);

  if (!data)
    return <p className="grid min-h-svh place-items-center p-6 text-sm text-muted-foreground">{error || "加载中…"}</p>;
  const online = data.nodes.filter((n) => n.online).length;
  const all = online === data.nodes.length;
  return (
    <main className="mx-auto grid max-w-6xl gap-6 p-4 py-8 md:p-8">
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-2xl font-semibold tracking-tight wrap-anywhere">{data.title}</h1>
          <p className="mt-1.5 flex flex-wrap items-center gap-x-2 text-sm text-muted-foreground" role="status">
            <StatusDot online={all} />
            {all ? `${online} 个节点全部在线` : `${online} / ${data.nodes.length} 个节点在线`}
            {error && <span className="text-destructive">更新失败，正在重试</span>}
          </p>
        </div>
        <ThemeMenu />
      </div>
      {grouped(data.nodes, (n) => n.group).map(([group, nodes]) => (
        <section key={group} className="grid gap-3">
          {group && <h2 className="text-sm font-medium text-muted-foreground">{group}</h2>}
          <ul className="grid grid-cols-[repeat(auto-fill,minmax(min(17rem,100%),1fr))] gap-4">
            {nodes.map((n, i) => (
              <li key={i} className="flex min-w-0">
                <Card className="w-full min-w-0 gap-4 p-5">
                  <div>
                    <div className="flex items-center gap-2">
                      <StatusDot online={n.online} />
                      <h3 className="min-w-0 flex-1 truncate font-semibold" title={n.name}>{n.name}</h3>
                      <span className={n.online ? "text-xs text-success" : "text-xs font-medium text-destructive"}>{n.online ? "在线" : "离线"}</span>
                    </div>
                    {n.note && <p className="mt-1 text-sm wrap-anywhere whitespace-pre-wrap text-muted-foreground">{n.note}</p>}
                  </div>
                  {n.online && (
                    <>
                      <div className="grid gap-2.5">
                        <Meter label="CPU" percent={n.cpu} detail="" />
                        <Meter label="内存" percent={n.mem} detail="" />
                        <Meter label="磁盘" percent={n.disk} detail="" />
                      </div>
                      <p className="mt-auto text-xs text-muted-foreground tabular-nums">
                        ↓ {bytes(n.rx_rate)}/s · ↑ {bytes(n.tx_rate)}/s
                        {n.uptime > 0 && ` · 已运行 ${shortDuration(n.uptime)}`}
                      </p>
                    </>
                  )}
                </Card>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </main>
  );
}

export function StatusSettings({ publicCount }: { publicCount: number }) {
  const [settings, setSettings] = useState<StatusPageSettings | null>(null);
  const [loadError, setLoadError] = useState("");
  const [saved, setSaved] = useState(false);
  useEffect(() => {
    api.statusPage().then(setSettings, (e) => setLoadError(errorMessage(e)));
  }, []);
  const { busy, error, submit } = useSubmit(async (form) => {
    const next = { enabled: form.has("enabled"), title: String(form.get("title")) };
    await api.saveStatusPage(next);
    setSettings(next);
    setSaved(true);
  });
  return (
    <SettingsPage description="任何人无需登录即可查看。只显示名称、分组、在线状态、资源占用、网速、运行时间和公开备注，不包含主机名、私有备注和价格。">
      <ErrorText>{loadError}</ErrorText>
      {settings && (
        <Section
          title="公开状态页"
          description={
            <span className={publicCount ? undefined : "text-warning"}>
              {publicCount ? `已选择公开 ${publicCount} 个节点。` : "还没有公开任何节点。"}在节点的“编辑”里可以更改。
            </span>
          }
        >
          <form onSubmit={submit} onChange={() => setSaved(false)} className="grid gap-5">
            <Toggle name="enabled" label="开启公开状态页" defaultChecked={settings.enabled} />
            <Field label="标题">
              <Input name="title" defaultValue={settings.title} maxLength={64} required />
            </Field>
            {settings.enabled && <Command text={`${location.origin}/status`} />}
            {error}
            <Actions>
              {saved && <span role="status" className="mr-2 text-sm text-success">已保存</span>}
              {settings.enabled && <Button asChild variant="outline"><a href="/status" target="_blank" rel="noreferrer">打开状态页</a></Button>}
              <Button disabled={busy}>保存</Button>
            </Actions>
          </form>
        </Section>
      )}
    </SettingsPage>
  );
}
