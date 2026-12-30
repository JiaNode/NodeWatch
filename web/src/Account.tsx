import { useCallback, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type LoginSession } from "./api";
import { ErrorText, errorMessage } from "./common";
import { Confirm, Field, useSubmit } from "./form";
import { dateTime, deviceName } from "./format";
import { Section } from "./SettingsPage";

export function Password({ totp, onChanged }: { totp: boolean; onChanged: () => void }) {
  const [version, setVersion] = useState(0); // 改变时重建表单，清空输入框
  const [done, setDone] = useState(false);
  return (
    <Section title="修改密码" description="修改后，其他设备需要重新登录。">
      <PasswordForm
        key={version}
        totp={totp}
        done={done}
        onEdit={() => setDone(false)}
        onDone={() => {
          setVersion((v) => v + 1);
          setDone(true);
          onChanged();
        }}
      />
    </Section>
  );
}

function PasswordForm({ totp, done, onEdit, onDone }: { totp: boolean; done: boolean; onEdit: () => void; onDone: () => void }) {
  const { busy, error, submit } = useSubmit(async (form) => {
    const next = String(form.get("new_password"));
    if (next !== String(form.get("repeat"))) throw new Error("两次输入的新密码不一致");
    await api.changePassword({
      password: String(form.get("password")),
      code: String(form.get("code") ?? ""),
      new_password: next,
      revoke_api_keys: form.has("revoke_api_keys"),
    });
    onDone();
  });
  return (
    <form onSubmit={submit} onInput={onEdit} className="grid gap-5">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field label="新密码" hint="至少 12 个字符">
          <Input name="new_password" type="password" autoComplete="new-password" minLength={12} required />
        </Field>
        <Field label="再输一次新密码">
          <Input name="repeat" type="password" autoComplete="new-password" required />
        </Field>
        <Field label="当前密码">
          <Input name="password" type="password" autoComplete="current-password" required />
        </Field>
        {totp && (
          <Field label="验证码或恢复码">
            <Input name="code" autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} required />
          </Field>
        )}
      </div>
      <Label className="font-normal">
        <Checkbox name="revoke_api_keys" />
        同时吊销所有 API Key（怀疑密码泄露时请勾选）
      </Label>
      {error}
      <div className="flex items-center gap-3">
        <Button disabled={busy}>{busy ? "修改中…" : "修改密码"}</Button>
        {done && <span role="status" className="text-sm text-success">密码已修改，其他设备已注销</span>}
      </div>
    </form>
  );
}

export function Sessions() {
  const [list, setList] = useState<LoginSession[] | null>(null);
  const [error, setError] = useState("");
  const [target, setTarget] = useState<LoginSession | "others" | null>(null);
  const load = useCallback(async () => {
    try {
      setList(await api.sessions());
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);
  useEffect(() => void load(), [load]);

  return (
    <Section title="登录设备" description="发现不认识的设备时，请先注销它，再修改密码。">
      <ErrorText>{error}</ErrorText>
      {!list && !error && <p className="text-sm text-muted-foreground">加载中…</p>}
      {list && (
        <ul className="divide-y text-sm">
          {list.map((s) => (
            <li key={s.id} className="flex items-center gap-3 py-3 first:pt-0 last:pb-0">
              <div className="grid min-w-0 flex-1 gap-1">
                <p className="flex flex-wrap items-center gap-2 font-medium" title={s.user_agent}>
                  {deviceName(s.user_agent)}
                  {s.current && <Badge variant="secondary">当前设备</Badge>}
                </p>
                <p className="text-xs wrap-anywhere text-muted-foreground tabular-nums">
                  {[s.ip, s.last_seen > 0 && `最近使用 ${dateTime(s.last_seen)}`, s.created_at > 0 && `登录于 ${dateTime(s.created_at)}`].filter(Boolean).join(" · ") || "升级前登录，没有详细信息"}
                </p>
              </div>
              {!s.current && <Button variant="outline" size="sm" onClick={() => setTarget(s)}>注销</Button>}
            </li>
          ))}
        </ul>
      )}
      {list && list.length > 1 && (
        <div>
          <Button variant="outline" className="text-destructive hover:text-destructive" onClick={() => setTarget("others")}>注销其他全部设备</Button>
        </div>
      )}
      {target && (
        <Confirm
          title={target === "others" ? "注销其他全部设备？" : `注销“${deviceName(target.user_agent)}”？`}
          description="对方需要重新登录才能继续使用。"
          action="注销"
          onConfirm={async () => {
            await (target === "others" ? api.revokeOtherSessions() : api.revokeSession(target.id));
            await load();
          }}
          onClose={() => setTarget(null)}
        />
      )}
    </Section>
  );
}
