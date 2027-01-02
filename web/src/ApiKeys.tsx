import { PlusIcon, Trash2Icon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { type ApiKey, api } from "./api";
import { Empty, ErrorText, errorMessage } from "./common";
import { ApiDocs } from "./ApiDocs";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Actions, Command, Confirm, Field, Modal, useSubmit } from "./form";
import { dateTime } from "./format";
import { SettingsPage } from "./SettingsPage";

const SCOPES = [
  ["nodes:read", "查看节点和实时指标"],
  ["metrics:read", "查看历史数据"],
  ["nodes:write", "添加、编辑和删除节点，可设为在状态页公开"],
] as const;

type Open = { kind: "create" } | { kind: "created"; key: string } | { kind: "delete"; item: ApiKey } | null;

export function ApiKeys() {
  const [keys, setKeys] = useState<ApiKey[] | null>(null);
  const [error, setError] = useState("");
  const [open, setOpen] = useState<Open>(null);
  const close = () => setOpen(null);

  const load = useCallback(async () => {
    try {
      setKeys(await api.apiKeys());
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);
  useEffect(() => void load(), [load]);

  const add = <Button onClick={() => setOpen({ kind: "create" })}><PlusIcon />新建 API Key</Button>;
  return (
    <SettingsPage description="让脚本或其他工具读取监控数据。每个 Key 可以单独限制权限、有效期和来源 IP。" action={keys?.length ? add : undefined}>
      <ErrorText>{error}</ErrorText>
      <Tabs defaultValue="keys" className="gap-5">
        <TabsList>
          <TabsTrigger value="keys" className="px-3">API Key</TabsTrigger>
          <TabsTrigger value="docs" className="px-3">接口文档</TabsTrigger>
        </TabsList>
        <TabsContent value="docs"><ApiDocs /></TabsContent>
        <TabsContent value="keys">
      {keys && !keys.length && (
        <Empty title="还没有 API Key">
          <p>需要用脚本读取数据时，在这里创建一个。</p>
          <div className="mt-4">{add}</div>
        </Empty>
      )}
      {keys && keys.length > 0 && (
        <Card className="gap-0 divide-y py-0">
          {keys.map((k) => (
            <div key={k.id} className="flex items-center gap-3 px-5 py-4">
              <div className="grid min-w-0 flex-1 gap-1.5">
                <div className="flex flex-wrap items-center gap-1.5">
                  <h2 className="mr-1 font-medium wrap-anywhere">{k.name}</h2>
                  {k.expires_at > 0 && k.expires_at * 1000 <= Date.now() && (
                    <Badge variant="outline" className="border-destructive/40 bg-destructive/10 text-destructive">已过期</Badge>
                  )}
                  {k.scopes.map((s) => <Badge key={s} variant="secondary" title={SCOPES.find(([id]) => id === s)?.[1]}>{s}</Badge>)}
                </div>
                <p className="text-sm wrap-anywhere text-muted-foreground">
                  {k.expires_at ? `${dateTime(k.expires_at)} 到期` : "永不过期"} ·{" "}
                  {k.last_used_at ? `最近使用 ${dateTime(k.last_used_at)}（${k.last_used_ip}）` : "从未使用"}
                  {k.allowed_ips.length > 0 && ` · 仅限 ${k.allowed_ips.join("、")}`}
                </p>
              </div>
              <Button variant="ghost" size="icon" onClick={() => setOpen({ kind: "delete", item: k })} aria-label={`删除 ${k.name}`}><Trash2Icon /></Button>
            </div>
          ))}
        </Card>
      )}
        </TabsContent>
      </Tabs>
      {open?.kind === "create" && (
        <Create
          onCreated={(key) => {
            setOpen({ kind: "created", key });
            load();
          }}
          onClose={close}
        />
      )}
      {open?.kind === "created" && (
        <Modal title="请立即保存，它不会再次显示" className="sm:max-w-xl" onClose={close}>
          <Command text={open.key} />
          <p className="text-sm">调用示例：</p>
          <Command text={`curl -H "Authorization: Bearer ${open.key}" ${location.origin}/api/v1/nodes`} />
          <Actions><Button onClick={close}>我已保存</Button></Actions>
        </Modal>
      )}
      {open?.kind === "delete" && (
        <Confirm
          title={`删除“${open.item.name}”？`}
          description="正在使用它的脚本会立即失去访问权限。"
          action="删除"
          onConfirm={async () => {
            await api.deleteApiKey(open.item.id);
            await load();
          }}
          onClose={close}
        />
      )}
    </SettingsPage>
  );
}

function Create({ onCreated, onClose }: { onCreated: (key: string) => void; onClose: () => void }) {
  const [totp, setTotp] = useState(false);
  useEffect(() => {
    api.totp().then((s) => setTotp(s.enabled), () => {});
  }, []);
  const { busy, error, submit } = useSubmit(async (form) => {
    onCreated(
      await api.createApiKey({
        name: String(form.get("name")),
        scopes: form.getAll("scope").map(String),
        allowed_ips: String(form.get("ips")).split(/[\s,，]+/).filter(Boolean),
        days: Number(form.get("days")),
        password: String(form.get("password")),
        code: String(form.get("code") ?? ""),
      }),
    );
  });
  return (
    <Modal title="新建 API Key" onClose={onClose}>
      <form onSubmit={submit} className="grid gap-5">
        <Field label="名称">
          <Input name="name" maxLength={64} required placeholder="例如：家庭看板" />
        </Field>
        <fieldset className="grid gap-3 rounded-lg border p-4">
          <legend className="px-1 text-sm font-medium">权限</legend>
          {SCOPES.map(([scope, label]) => (
            <Label key={scope} className="font-normal">
              <Checkbox name="scope" value={scope} defaultChecked={scope === "nodes:read"} />
              {label}
            </Label>
          ))}
        </fieldset>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label="有效期">
            <NativeSelect name="days" defaultValue="90">
              <NativeSelectOption value="30">30 天</NativeSelectOption>
              <NativeSelectOption value="90">90 天</NativeSelectOption>
              <NativeSelectOption value="365">1 年</NativeSelectOption>
              <NativeSelectOption value="0">永不过期</NativeSelectOption>
            </NativeSelect>
          </Field>
          <Field label="IP 白名单（可选）">
            <Input name="ips" placeholder="203.0.113.7, 10.0.0.0/8" />
          </Field>
          <Field label="当前密码">
            <Input name="password" type="password" autoComplete="current-password" required />
          </Field>
          {totp && (
            <Field label="验证码或恢复码">
              <Input name="code" autoComplete="one-time-code" required />
            </Field>
          )}
        </div>
        {error}
        <Actions>
          <Button type="button" variant="outline" onClick={onClose}>取消</Button>
          <Button disabled={busy}>创建</Button>
        </Actions>
      </form>
    </Modal>
  );
}
