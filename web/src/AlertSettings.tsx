import { useCallback, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { type AlertEvent, type AlertRule, type Alerts, type AlertsUpdate, api, type Channel, type EmailSettings, type RuleKind } from "./api";
import { ErrorText, errorMessage } from "./common";
import { Actions, Field, SecretInput, Toggle, useSubmit } from "./form";
import { dateTime, duration } from "./format";
import { Section, SettingsPage } from "./SettingsPage";

const GRACE = [60, 180, 300, 600, 1800];
const MINUTES = [1, 3, 5, 10, 15, 30, 60];
const RULES: { kind: RuleKind; label: string; unit: string; max: number; hint: string }[] = [
  { kind: "cpu", label: "CPU", unit: "%", max: 100, hint: "使用率持续过高" },
  { kind: "mem", label: "内存", unit: "%", max: 100, hint: "使用率持续过高" },
  { kind: "disk", label: "磁盘", unit: "%", max: 100, hint: "使用率持续过高" },
  { kind: "latency", label: "延迟", unit: "ms", max: 60000, hint: "到任一监测目标的延迟持续过高" },
  { kind: "loss", label: "丢包", unit: "%", max: 100, hint: "到任一监测目标的平均丢包率过高" },
  { kind: "conn", label: "连接数", unit: "个", max: 10000000, hint: "TCP 和 UDP 连接总数持续过高，可能是被攻击或程序没有释放连接" },
  { kind: "rx", label: "下行网速", unit: "Mbps", max: 1000000, hint: "持续过高；8 Mbps 约等于每秒 1 MB" },
  { kind: "tx", label: "上行网速", unit: "Mbps", max: 1000000, hint: "持续过高，可以发现异常跑流量" },
];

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
    <SettingsPage description="节点离线、资源或延迟异常、网站打不开、即将到期或流量不足时，通过 Telegram、Bark、邮件或 Webhook 通知你。">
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
  const [bark, setBark] = useState(data.bark.enabled);
  const [email, setEmail] = useState(data.email.enabled);
  const [totp, setTotp] = useState(false);
  const [user, setUser] = useState("");
  useEffect(() => {
    api.totp().then((s) => setTotp(s.enabled), () => {});
    api.session().then((s) => setUser(s.username), () => {});
  }, []);
  const { busy, error, submit } = useSubmit(async (form) => {
    const text = (name: string) => String(form.get(name) ?? "").trim();
    const { has_password: _, ...savedEmail } = data.email; // 接口不接受只读字段
    const update: AlertsUpdate = {
      password: text("password"),
      code: text("code"),
      enabled: form.has("enabled"),
      grace_sec: Number(form.get("grace")),
      expiry: form.has("expiry"),
      traffic: form.has("traffic"),
      sites: form.has("sites"),
      rules: Object.fromEntries(
        RULES.map(({ kind }) => {
          const on = form.has(kind);
          const old = data.rules[kind];
          return [kind, { enabled: on, threshold: on ? Number(form.get(`${kind}_threshold`)) : old.threshold, minutes: on ? Number(form.get(`${kind}_minutes`)) : old.minutes }];
        }),
      ) as Record<RuleKind, AlertRule>,
      telegram: { enabled: telegram, chat_id: telegram ? text("chat_id") : data.telegram.chat_id },
      webhook: { enabled: webhook },
      bark: { enabled: bark, server: bark ? text("bark_server") : data.bark.server },
      email: email
        ? {
            enabled: true,
            host: text("smtp_host"),
            port: Number(form.get("smtp_port")),
            security: text("smtp_security") as EmailSettings["security"],
            username: text("smtp_username"),
            from: text("smtp_from"),
            to: text("smtp_to").split(/[\s,;，；、]+/).filter(Boolean),
          }
        : { ...savedEmail, enabled: false },
    };
    if (text("bark_key")) update.bark.key = text("bark_key");
    if (form.get("smtp_password")) update.email.password = String(form.get("smtp_password"));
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
        <Toggle name="enabled" label="启用通知" hint="节点离线和恢复时发送；关闭后所有提醒都不发送" defaultChecked={data.enabled} />
        <Field label="离线多久后告警" className="sm:max-w-60">
          <NativeSelect name="grace" defaultValue={data.grace_sec}>
            {grace.map((s) => (
              <NativeSelectOption key={s} value={s}>{s < 60 ? `${s} 秒` : duration(s)}</NativeSelectOption>
            ))}
          </NativeSelect>
        </Field>
        <Toggle name="expiry" label="到期提醒" hint="到期前 7 天和前 1 天" defaultChecked={data.expiry} />
        <Toggle name="traffic" label="流量提醒" hint="月流量达到 80% 和 100% 时" defaultChecked={data.traffic} />
        <Toggle name="sites" label="网站提醒" hint="网站打不开或恢复时，以及证书到期前 14 天和前 3 天" defaultChecked={data.sites} />
      </Section>

      <Section title="资源、网络和延迟告警" description="达到阈值并持续设定的时间后通知一次，恢复正常同样长的时间后再通知一次。对所有节点生效。">
        {RULES.map((r) => (
          <RuleFields key={r.kind} {...r} rule={data.rules[r.kind]} />
        ))}
      </Section>

      <Section title="发送方式">
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="Telegram" checked={telegram} onChange={setTelegram} />
          {telegram && (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="Bot Token">
                <SecretInput name="token" saved={data.telegram.has_token} required={!data.telegram.has_token} placeholder="从 @BotFather 获取" />
              </Field>
              <Field label="Chat ID">
                <Input name="chat_id" defaultValue={data.telegram.chat_id} autoComplete="off" required placeholder="例如 123456789 或 @频道名" />
              </Field>
            </div>
          )}
          <ChannelStatus channel="telegram" data={data} />
        </div>
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="Bark" hint="推送到 iPhone 或 iPad" checked={bark} onChange={setBark} />
          {bark && (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label="设备 Key" hint="也可以粘贴 Bark App 里复制的整个链接">
                <SecretInput name="bark_key" saved={data.bark.has_key} required={!data.bark.has_key} />
              </Field>
              <Field label="服务器" hint="自己搭建了 Bark 服务器时才需要改">
                <Input name="bark_server" type="url" defaultValue={data.bark.server} autoComplete="off" required />
              </Field>
            </div>
          )}
          <ChannelStatus channel="bark" data={data} />
        </div>
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="邮件" checked={email} onChange={setEmail} />
          {email && <EmailFields data={data.email} />}
          <ChannelStatus channel="email" data={data} />
        </div>
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="Webhook" checked={webhook} onChange={setWebhook} />
          {webhook && (
            <>
              <Field label="地址" hint={data.webhook.url_hint ? "留空则不修改" : undefined}>
                <Input name="url" type="url" autoComplete="off" required={!data.webhook.url_hint} placeholder={data.webhook.url_hint || "https://example.com/hook"} />
              </Field>
              <Field label="签名密钥（可选）" hint="用于验证通知确实来自本面板">
                <SecretInput name="secret" saved={data.webhook.has_secret} />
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
        {/* 给浏览器一个明确的用户名，避免它把用户名填进上面的设置 */}
        <input type="text" name="username" autoComplete="username" value={user} readOnly hidden />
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

function RuleFields({ kind, label, unit, max, hint, rule }: (typeof RULES)[number] & { rule: AlertRule }) {
  const [on, setOn] = useState(rule.enabled);
  const minutes = [...new Set([...MINUTES, rule.minutes])].sort((a, b) => a - b);
  return (
    <div className="grid gap-4">
      <Toggle name={kind} label={label} hint={hint} checked={on} onChange={setOn} />
      {on && (
        <div className="grid grid-cols-2 gap-4 sm:max-w-md">
          <Field label={`${label}阈值（${unit}）`}>
            <Input name={`${kind}_threshold`} type="number" inputMode="decimal" min={1} max={max} step="any" required defaultValue={rule.threshold} />
          </Field>
          <Field label={`${label}持续时间`}>
            <NativeSelect name={`${kind}_minutes`} defaultValue={rule.minutes}>
              {minutes.map((m) => (
                <NativeSelectOption key={m} value={m}>{m === 60 ? "1 小时" : `${m} 分钟`}</NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
        </div>
      )}
    </div>
  );
}

function EmailFields({ data }: { data: Alerts["email"] }) {
  const [port, setPort] = useState(String(data.port));
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <Field label="SMTP 服务器">
        <Input name="smtp_host" defaultValue={data.host} autoComplete="off" required placeholder="例如 smtp.qq.com" />
      </Field>
      <div className="grid grid-cols-[1fr_6rem] gap-4">
        <Field label="加密方式">
          <NativeSelect
            name="smtp_security"
            defaultValue={data.security}
            onChange={(e) => {
              // 只在端口还是常用值时跟着改，不覆盖自定义端口
              if (port === "465" || port === "587") setPort(e.target.value === "tls" ? "465" : "587");
            }}
          >
            <NativeSelectOption value="tls">SSL/TLS</NativeSelectOption>
            <NativeSelectOption value="starttls">STARTTLS</NativeSelectOption>
          </NativeSelect>
        </Field>
        <Field label="端口">
          <Input name="smtp_port" type="number" inputMode="numeric" min={1} max={65535} required value={port} onChange={(e) => setPort(e.target.value)} />
        </Field>
      </div>
      <Field label="账号">
        <Input name="smtp_username" defaultValue={data.username} autoComplete="off" placeholder="例如 name@qq.com" />
      </Field>
      <Field label="密码或授权码" hint="QQ、163、Gmail 等要填授权码或应用专用密码，不是登录密码">
        <SecretInput name="smtp_password" saved={data.has_password} />
      </Field>
      <Field label="收件人" hint="最多 10 个，用逗号分隔">
        <Input name="smtp_to" defaultValue={data.to.join(", ")} autoComplete="off" required placeholder="name@example.com" />
      </Field>
      <Field label="发件人（可选）" hint="留空时使用账号">
        <Input name="smtp_from" defaultValue={data.from} autoComplete="off" />
      </Field>
    </div>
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

function eventLabel(e: AlertEvent) {
  const rule = RULES.find((r) => r.kind === e.kind);
  if (e.kind === "site") return `网站异常：${e.target_name}`;
  if (!rule) return "离线";
  const short = Math.floor(e.value * 10) / 10;
  const value = { ms: `${Math.round(e.value)} ms`, 个: `${Math.floor(e.value)}`, Mbps: `${short} Mbps` }[rule.unit] ?? `${short}%`;
  return `${e.target_name ? `${e.target_name} ` : ""}${rule.label} ${value}`;
}

function Events({ data }: { data: Alerts }) {
  return (
    <Section title="最近的告警记录">
      {!data.events.length ? (
        <p className="text-sm text-muted-foreground">还没有记录。</p>
      ) : (
        <ul className="max-h-80 divide-y overflow-auto text-sm">
          {data.events.map((e) => (
            <li key={e.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2.5">
              <Badge variant="outline" className={e.resolved_at ? undefined : "border-destructive/40 bg-destructive/10 text-destructive"}>
                {e.resolved_at ? "已恢复" : e.kind === "offline" ? "离线中" : e.kind === "site" ? "异常中" : "超限中"}
              </Badge>
              <span className="min-w-0 flex-1 truncate">
                <span className="font-medium">{e.node_name}</span>
                <span className="text-muted-foreground"> · {eventLabel(e)}</span>
              </span>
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
