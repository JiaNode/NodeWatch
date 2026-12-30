import { useCallback, useEffect, useState } from "react";
import { encode } from "uqr";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Password, Sessions } from "./Account";
import { api, type TotpSetup, type TotpStatus } from "./api";
import { ErrorText, errorMessage } from "./common";
import { Actions, Command, Field, Modal, useSubmit } from "./form";
import { Section, SettingsPage } from "./SettingsPage";

type Step =
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "off" }
  | { kind: "scan"; setup: TotpSetup }
  | { kind: "codes"; codes: string[] }
  | { kind: "on"; status: TotpStatus };

/** 修改密码、登录设备，以及两步验证的启用、恢复码和关闭。 */
export function Security() {
  const [step, setStep] = useState<Step>({ kind: "loading" });

  const load = useCallback(() => {
    api.totp().then(
      (status) => setStep(status.enabled ? { kind: "on", status } : { kind: "off" }),
      (e) => setStep({ kind: "error", message: errorMessage(e) }),
    );
  }, []);
  useEffect(load, [load]);

  // 密码修改后其他设备会被注销，借此让列表重新加载
  const [changes, setChanges] = useState(0);

  return (
    <SettingsPage description="管理密码、登录设备和两步验证。">
      <Password totp={step.kind === "on"} onChanged={() => setChanges((n) => n + 1)} />
      <Sessions key={changes} />
      {step.kind === "loading" && <p className="text-sm text-muted-foreground">加载中…</p>}
      {step.kind === "error" && <ErrorText>{step.message}</ErrorText>}
      {step.kind === "off" && <Start onSetup={(setup) => setStep({ kind: "scan", setup })} />}
      {step.kind === "scan" && <Scan setup={step.setup} onEnabled={(codes) => setStep({ kind: "codes", codes })} onCancel={load} />}
      {step.kind === "codes" && <Codes codes={step.codes} onDone={load} />}
      {step.kind === "on" && (
        <Manage status={step.status} onCodes={(codes) => setStep({ kind: "codes", codes })} onDisabled={() => setStep({ kind: "off" })} />
      )}
    </SettingsPage>
  );
}

function PasswordField() {
  return (
    <Field label="当前密码" className="sm:max-w-sm">
      <Input name="password" type="password" autoComplete="current-password" required />
    </Field>
  );
}

function CodeField({ label }: { label: string }) {
  return (
    <Field label={label} className="sm:max-w-sm">
      <Input name="code" autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} required />
    </Field>
  );
}

function Start({ onSetup }: { onSetup: (s: TotpSetup) => void }) {
  const { busy, error, submit } = useSubmit(async (form) => onSetup(await api.totpSetup(String(form.get("password")))));
  return (
    <Section title="两步验证未启用" description="启用后，登录时除密码外还需要手机验证器上的 6 位验证码。">
      <form onSubmit={submit} className="grid gap-5">
        <PasswordField />
        {error}
        <div><Button disabled={busy}>开始设置</Button></div>
      </form>
    </Section>
  );
}

function Scan({ setup, onEnabled, onCancel }: { setup: TotpSetup; onEnabled: (codes: string[]) => void; onCancel: () => void }) {
  const { busy, error, submit } = useSubmit(async (form) =>
    onEnabled((await api.totpEnable(String(form.get("code")))).recovery_codes),
  );
  return (
    <Section title="设置两步验证" description="用验证器应用扫描二维码，然后输入它显示的验证码。">
      <form onSubmit={submit} className="grid gap-5">
        <QrCode text={setup.uri} />
        <details className="text-sm">
          <summary className="cursor-pointer text-muted-foreground">无法扫码？手动输入密钥</summary>
          <div className="mt-2"><Command text={setup.secret} /></div>
        </details>
        <CodeField label="6 位验证码" />
        {error}
        <div className="flex gap-2">
          <Button disabled={busy}>启用</Button>
          <Button type="button" variant="outline" onClick={onCancel}>取消</Button>
        </div>
      </form>
    </Section>
  );
}

/** 在本地生成二维码，密钥不会发给任何第三方服务。 */
function QrCode({ text }: { text: string }) {
  const { data, size } = encode(text, { border: 4 });
  const path = data.flatMap((row, y) => row.map((on, x) => (on ? `M${x} ${y}h1v1h-1z` : ""))).join("");
  return (
    <svg className="w-full max-w-56 rounded-lg border" viewBox={`0 0 ${size} ${size}`} role="img" aria-label="两步验证二维码" shapeRendering="crispEdges">
      <rect width={size} height={size} fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}

function Codes({ codes, onDone }: { codes: string[]; onDone: () => void }) {
  return (
    <Section title="请立即保存这些恢复码" description="它们不会再次显示。手机丢失时，每个恢复码可以代替验证码登录一次。">
      <Command text={codes.join("\n")} />
      <div><Button onClick={onDone}>我已保存</Button></div>
    </Section>
  );
}

function Manage(props: { status: TotpStatus; onCodes: (codes: string[]) => void; onDisabled: () => void }) {
  const [action, setAction] = useState<"codes" | "disable" | null>(null);
  const { busy, error, submit } = useSubmit(async (form) => {
    const password = String(form.get("password"));
    const code = String(form.get("code"));
    if (action === "disable") {
      await api.totpDisable(password, code);
      props.onDisabled();
    } else {
      props.onCodes((await api.totpRecoveryCodes(password, code)).recovery_codes);
    }
  });
  const disable = action === "disable";
  return (
    <Section title="两步验证已启用" description={`还剩 ${props.status.recovery_left} 个恢复码。`}>
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" onClick={() => setAction("codes")}>重新生成恢复码</Button>
        <Button variant="outline" className="text-destructive hover:text-destructive" onClick={() => setAction("disable")}>关闭两步验证</Button>
      </div>
      {action && (
        <Modal
          title={disable ? "关闭两步验证？" : "重新生成恢复码？"}
          description={disable ? "关闭后，只凭密码就能登录。" : "生成新的恢复码后，旧的会全部失效。"}
          onClose={() => setAction(null)}
        >
          <form onSubmit={submit} className="grid gap-5">
            <PasswordField />
            <CodeField label="验证码或恢复码" />
            {error}
            <Actions>
              <Button type="button" variant="outline" onClick={() => setAction(null)}>取消</Button>
              <Button variant={disable ? "destructive" : "default"} disabled={busy}>{disable ? "关闭两步验证" : "重新生成"}</Button>
            </Actions>
          </form>
        </Modal>
      )}
    </Section>
  );
}
