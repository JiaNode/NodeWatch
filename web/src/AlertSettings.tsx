import { useCallback, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { type Alerts, type AlertsUpdate, api, type Channel } from "./api";
import { ErrorText, errorMessage } from "./common";
import { Actions, Field, Toggle, useSubmit } from "./form";
import { dateTime, duration } from "./format";
import { Section, SettingsPage } from "./SettingsPage";

const GRACE = [60, 180, 300, 600, 1800];

export function AlertSettings() {
  const [data, setData] = useState<Alerts | null>(null);
  const [version, setVersion] = useState(0);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      setData(await api.alerts());
      setVersion((v) => v + 1);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);
  useEffect(() => void load(), [load]);
  const [saved, setSaved] = useState(false);

  return (
    <SettingsPage description="节点离线、即将到期或流量不足时，通过 Telegram 或 Webhook 通知你。">
      <ErrorText>{error}</ErrorText>
      {!data && !error && <p className="text-sm text-muted-foreground">加载中…</p>}
      {/* key 变化时重建表单，让密钥输入框在保存后清空 */}
      {data && (
        <SettingsForm
          key={version}
          data={data}
          saved={saved}
          onEdit={() => setSaved(false)}
          onSaved={async () => {
            await load();
            setSaved(true);
          }}
        />
      )}
      {data && <Events data={data} />}
    </SettingsPage>
  );
}

function SettingsForm({ data, saved, onEdit, onSaved }: { data: Alerts; saved: boolean; onEdit: () => void; onSaved: () => Promise<void> }) {
  const [telegram, setTelegram] = useState(data.telegram.enabled);
  const [webhook, setWebhook] = useState(data.webhook.enabled);
  const [totp, setTotp] = useState(false);
  useEffect(() => {
    api.totp().then((s) => setTotp(s.enabled), () => {});
  }, []);
  const { busy, error, submit } = useSubmit(async (form) => {
    const text = (name: string) => String(form.get(name) ?? "").trim();
    const update: AlertsUpdate = {
      password: text("password"),
      code: text("code"),
      enabled: form.has("enabled"),
      grace_sec: Number(form.get("grace")),
      expiry: form.has("expiry"),
      traffic: form.has("traffic"),
      telegram: { enabled: telegram, chat_id: telegram ? text("chat_id") : data.telegram.chat_id },
      webhook: { enabled: webhook },
    };
    if (text("token")) update.telegram.token = text("token");
    if (text("url")) update.webhook.url = text("url");
    if (text("secret")) update.webhook.secret = text("secret");
    else if (form.has("clear_secret")) update.webhook.secret = "";
    await api.saveAlerts(update);
    await onSaved();
  });
  const grace = [...new Set([...GRACE, data.grace_sec])].sort((a, b) => a - b);

  return (
    <form onSubmit={submit} onInput={onEdit} onClick={(e) => (e.target as HTMLElement).closest("[role=switch], [role=checkbox]") && onEdit()} className="grid gap-5">
      <Section title="提醒内容">
        <Toggle name="enabled" label="启用通知" hint="节点离线和恢复时发送" defaultChecked={data.enabled} />
        <Field label="离线多久后告警" className="sm:max-w-60">
          <NativeSelect name="grace" defaultValue={data.grace_sec}>
            {grace.map((s) => (
              <NativeSelectOption key={s} value={s}>{s < 60 ? `${s} 秒` : duration(s)}</NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Toggle name="expiry" label="到期提醒" hint="到期前 7 天和前 1 天" defaultChecked={data.expiry} />
        <Toggle name="traffic" label="流量提醒" hint="月流量达到 80% 和 100% 时" defaultChecked={data.traffic} />
      </Section>

      <Section title="发送方式">
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="Telegram" checked={telegram} onChange={setTelegram} />
          {telegram && (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Bot Token">
                <Input name="token" type="password" autoComplete="off" required={!data.telegram.has_token} placeholder={data.telegram.has_token ? "已设置，留空则不修改" : "从 @BotFather 获取"} />
              </Field>
              <Field label="Chat ID">
                <Input name="chat_id" defaultValue={data.telegram.chat_id} autoComplete="off" required placeholder="例如 123456789 或 @频道名" />
              </Field>
            </div>
          )}
          <ChannelStatus channel="telegram" data={data} />
        </div>
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="Webhook" checked={webhook} onChange={setWebhook} />
          {webhook && (
            <>
              <Field label="地址" hint={data.webhook.url_hint ? "留空则不修改" : undefined}>
                <Input name="url" type="url" autoComplete="off" required={!data.webhook.url_hint} placeholder={data.webhook.url_hint || "https://example.com/hook"} />
              </Field>
              <Field label="签名密钥（可选）" hint="用于验证通知确实来自本面板">
                <Input name="secret" type="password" autoComplete="off" placeholder={data.webhook.has_secret ? "已设置，留空则不修改" : ""} />
              </Field>
              {data.webhook.has_secret && (
                <Label className="font-normal">
                  <Checkbox name="clear_secret" />
                  清除已保存的签名密钥
                </Label>
              )}
            </>
          )}
          <ChannelStatus channel="webhook" data={data} />
        </div>
      </Section>

      <Section title="确认身份" description="改动通知渠道需要重新验证密码，防止会话被盗后被用来转移告警。">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="当前密码">
            <Input name="password" type="password" autoComplete="current-password" required />
          </Field>
          {totp && (
            <Field label="验证码或恢复码">
              <Input name="code" autoComplete="one-time-code" required />
            </Field>
          )}
        </div>
      </Section>
      {error}
      <Actions>
        {saved && <span role="status" className="mr-2 text-sm text-success">已保存</span>}
        <Button disabled={busy}>{busy ? "保存中…" : "保存"}</Button>
      </Actions>
    </form>
  );
}

/** 显示投递失败，并可用已保存的设置发送测试通知。 */
function ChannelStatus({ channel, data }: { channel: Channel; data: Alerts }) {
  const [state, setState] = useState<{ kind: "idle" | "busy" | "ok" } | { kind: "error"; message: string }>({ kind: "idle" });
  if (!data[channel].enabled) return null;
  const backlog = data.backlog[channel];
  const test = async () => {
    setState({ kind: "busy" });
    try {
      await api.testAlert(channel);
      setState({ kind: "ok" });
    } catch (e) {
      setState({ kind: "error", message: errorMessage(e) });
    }
  };
  return (
    <>
      {backlog.pending > 0 && (
        <p className="text-sm text-destructive">
          有 {backlog.pending} 条通知发送失败，正在重试。最近的错误：{backlog.last_error}
        </p>
      )}
      <div className="flex flex-wrap items-center gap-3">
        <Button type="button" variant="outline" size="sm" onClick={test} disabled={state.kind === "busy"}>
          {state.kind === "busy" ? "发送中…" : "发送测试通知"}
        </Button>
        <span role="status" className={state.kind === "error" ? "text-sm text-destructive" : "text-sm text-success"}>
          {state.kind === "ok" && "已发送，请检查是否收到"}
          {state.kind === "error" && state.message}
        </span>
      </div>
    </>
  );
}

function Events({ data }: { data: Alerts }) {
  return (
    <Section title="最近的离线记录">
      {!data.events.length ? (
        <p className="text-sm text-muted-foreground">还没有记录。</p>
      ) : (
        <ul className="max-h-80 divide-y overflow-auto text-sm">
          {data.events.map((e) => (
            <li key={e.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5">
              <Badge variant="outline" className={e.resolved_at ? undefined : "border-destructive/40 bg-destructive/10 text-destructive"}>
                {e.resolved_at ? "已恢复" : "离线中"}
              </Badge>
              <span className="min-w-0 flex-1 truncate font-medium">{e.node_name}</span>
              <span className="text-muted-foreground tabular-nums">
                {dateTime(e.offline_since)}
                {e.resolved_at && ` · 约 ${duration(e.resolved_at - e.offline_since)}`}
              </span>
            </li>
          ))}
        </ul>
      )}
    </Section>
  );
}
