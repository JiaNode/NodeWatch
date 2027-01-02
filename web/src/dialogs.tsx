import { type FormEvent, useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { api, type EnrollCode, type Node, type NodeMeta } from "./api";
import { Actions, Command, Confirm, Field, Modal, Toggle, useSubmit } from "./form";
import { dateTime } from "./format";

const RELEASE = "https://github.com/JiaNode/NodeWatch/releases/latest";

/** 在线安装脚本的命令；mirror 是可选的 GitHub 下载代理。 */
function installCommand(args: string, mirror: string) {
  const prefix = mirror && `${mirror}/`;
  return `curl -fsSL ${prefix}${RELEASE}/download/install.sh | sudo sh -s -- ${args}${mirror && ` --mirror ${mirror}`}`;
}

// 内容会拼进命令，只接受简单的网址
const MIRROR = /^https:\/\/[A-Za-z0-9.-]+(:\d+)?(\/[A-Za-z0-9._-]+)*\/?$/;

/** 国内服务器下载 GitHub 较慢时使用；正确时才回传。 */
function MirrorField({ onChange }: { onChange: (mirror: string) => void }) {
  const [bad, setBad] = useState(false);
  return (
    <details>
      <summary className="cursor-pointer text-muted-foreground">服务器下载 GitHub 很慢？</summary>
      <div className="mt-2">
        <Field label="下载代理" hint={bad ? "请填写 https:// 开头的网址" : "安装脚本也会经由它下载，只填你信任的代理"}>
          <Input
            type="url"
            autoComplete="off"
            placeholder="https://代理地址"
            aria-invalid={bad}
            onChange={(e) => {
              const v = e.target.value.trim();
              const ok = MIRROR.test(v);
              setBad(v !== "" && !ok);
              onChange(ok ? v.replace(/\/$/, "") : "");
            }}
          />
        </Field>
      </div>
    </details>
  );
}

/** 面板和节点的升级命令。 */
export function Upgrade({ nodes, onClose }: { nodes: Node[]; onClose: () => void }) {
  const [version, setVersion] = useState("");
  const [mirror, setMirror] = useState("");
  useEffect(() => {
    api.session().then((s) => setVersion(s.version), () => {});
  }, []);
  const agents = [...new Set(nodes.map((n) => n.host.agent_version).filter(Boolean))].sort();
  return (
    <Modal title="升级" description="用 systemd 安装的面板和节点可以这样升级，数据和配置会保留。新版本启动失败时会自动换回原版本。" className="sm:max-w-xl" onClose={onClose}>
      <div className="grid gap-4 text-sm *:min-w-0">
        <div className="grid gap-2">
          <p>面板{version && <span className="text-muted-foreground">（当前版本 {version}）</span>}</p>
          <Command text={installCommand("server", mirror)} />
        </div>
        <div className="grid gap-2">
          <p>节点{agents.length > 0 && <span className="text-muted-foreground">（现有版本 {agents.join("、")}）</span>}，在每台服务器上运行</p>
          <Command text={installCommand("agent", mirror)} />
        </div>
        <MirrorField onChange={setMirror} />
        <p className="text-muted-foreground">
          升级面板前建议先备份数据目录。更新内容见{" "}
          <a href={RELEASE} target="_blank" rel="noreferrer" className="underline underline-offset-4">GitHub 发布页</a>。
        </p>
      </div>
      <Actions>
        <Button onClick={onClose}>完成</Button>
      </Actions>
    </Modal>
  );
}

export function AddNode({ nodes, onClose }: { nodes: Node[]; onClose: () => void }) {
  const [code, setCode] = useState<EnrollCode | null>(null);
  const [mirror, setMirror] = useState("");
  const [known, setKnown] = useState<Set<string>>(new Set());
  const { busy, error, submit } = useSubmit(async (form) => {
    const created = await api.createEnrollCode(String(form.get("name")));
    setKnown(new Set(nodes.map((n) => n.id)));
    setCode(created);
  });

  if (!code) {
    return (
      <Modal title="添加节点" description="先起个名字，然后在目标服务器上运行生成的命令。" onClose={onClose}>
        <form onSubmit={submit} className="grid gap-5">
          <Field label="节点名称">
            <Input name="name" maxLength={64} placeholder="例如：东京-1" required autoFocus />
          </Field>
          {error}
          <Actions>
            <Button type="button" variant="outline" onClick={onClose}>取消</Button>
            <Button disabled={busy}>生成安装命令</Button>
          </Actions>
        </form>
      </Modal>
    );
  }

  const insecure = code.server.startsWith("http://") && !/^http:\/\/(localhost|127\.|\[::1\])/.test(code.server);
  const enroll = `./nodewatch-agent enroll -server ${code.server} -code ${code.code}${insecure ? " -allow-http" : ""}`;
  const joined = nodes.find((n) => !known.has(n.id));
  return (
    <Modal title="在目标服务器上运行" description={`注册码只能使用一次，${dateTime(code.expires_at)} 前有效。`} className="sm:max-w-xl" onClose={onClose}>
      <div className="grid gap-4 text-sm *:min-w-0">
        <Tabs defaultValue="linux">
          <TabsList>
            <TabsTrigger value="linux">Linux 一键安装</TabsTrigger>
            <TabsTrigger value="manual">手动运行</TabsTrigger>
          </TabsList>
          <TabsContent value="linux" className="grid gap-3 pt-2 *:min-w-0">
            <Command text={installCommand(`agent --server ${code.server} --code ${code.code}${insecure ? " --allow-http" : ""}`, mirror)} />
            <p className="text-muted-foreground">会安装为 systemd 服务并开机启动，以单独的非 root 用户运行。没有 sudo 时，用 root 登录并去掉命令里的 sudo。</p>
            <MirrorField onChange={setMirror} />
          </TabsContent>
          <TabsContent value="manual" className="grid gap-3 pt-2 *:min-w-0">
            <p>
              适合 Windows、macOS 和没有 systemd 的系统。先从{" "}
              <a href={RELEASE} target="_blank" rel="noreferrer" className="underline underline-offset-4">GitHub 发布页</a>{" "}
              下载对应的程序并解压，再依次运行：
            </p>
            <Command text={enroll} />
            <Command text="./nodewatch-agent run" />
          </TabsContent>
        </Tabs>
        <p role="status" className={joined ? "font-medium text-success" : "text-muted-foreground"}>
          {joined ? `“${joined.name}”已注册${joined.online ? "并上线" : "，等待 agent 连接"}。` : "等待节点注册…"}
        </p>
      </div>
      <Actions>
        <Button onClick={onClose}>完成</Button>
      </Actions>
    </Modal>
  );
}

const GB = 1024 ** 3;

export function EditNode({ node, groups, onClose }: { node: Node; groups: string[]; onClose: () => void }) {
  const { meta } = node;
  const [tab, setTab] = useState("basic");
  const jumped = useRef(false);
  // 旧版的价格是手写文字，保留到用户填写金额为止
  const legacyPrice = meta.price !== "" && meta.price_amount === 0;
  const { busy, error, submit } = useSubmit(async (form) => {
    const text = (name: string) => String(form.get(name) ?? "").trim();
    await api.update(node.id, text("name"), {
      group: text("group"),
      note: text("note"),
      public_note: text("public_note"),
      region: text("region").toUpperCase(),
      tags: text("tags").split(/[,，]/),
      price: legacyPrice ? text("price") : "",
      price_amount: Number(text("price_amount")),
      currency: text("currency"),
      cycle_days: Number(text("cycle_days")),
      auto_renewal: form.has("auto_renewal"),
      expires_on: text("expires_on"),
      sort: Number(text("sort")),
      public: form.has("public"),
      traffic_limit: Math.round(Number(text("limit")) * GB),
      traffic_mode: text("mode") as NodeMeta["traffic_mode"],
      reset_day: Number(text("reset_day")),
    });
    onClose();
  });
  // 浏览器无法提示隐藏标签页里的输入框，所以先切到第一个有错的标签页
  const onInvalid = (event: FormEvent<HTMLFormElement>) => {
    if (jumped.current) return;
    jumped.current = true;
    setTimeout(() => (jumped.current = false));
    const owner = (event.target as HTMLElement).closest<HTMLElement>("[data-tab]")?.dataset.tab;
    if (owner) flushSync(() => setTab(owner));
  };
  // 三个标签页始终保留在表单里，切换时不会丢失已填内容
  const panel = "grid gap-4 sm:grid-cols-2 data-[state=inactive]:hidden";
  return (
    <Modal title="编辑节点" description="修改后立即生效，不影响数据上报。" className="sm:max-w-xl" onClose={onClose}>
      <form onSubmit={submit} onInvalidCapture={onInvalid} className="grid gap-5">
        <Tabs value={tab} onValueChange={setTab} className="gap-5">
          <TabsList className="w-full">
            <TabsTrigger value="basic">基本信息</TabsTrigger>
            <TabsTrigger value="billing">账单</TabsTrigger>
            <TabsTrigger value="traffic">流量</TabsTrigger>
          </TabsList>
          <TabsContent forceMount value="basic" data-tab="basic" className={panel}>
            <Field label="名称">
              <Input name="name" defaultValue={node.name} maxLength={64} required />
            </Field>
            <Field label="分组">
              <Input name="group" defaultValue={meta.group} maxLength={32} list="groups" placeholder="例如：亚洲" />
            </Field>
            <Field label="地区" hint="两位代码，留空则自动识别">
              <Input name="region" defaultValue={meta.region} maxLength={2} pattern="[A-Za-z]{2}" title="两位字母，例如 JP" placeholder={node.region_source !== "manual" && node.region ? `已识别为 ${node.region}` : "例如：JP"} />
            </Field>
            <Field label="排序" hint="数字小的在前">
              <Input name="sort" type="number" min={-10000} max={10000} required defaultValue={meta.sort} />
            </Field>
            <Field label="标签" hint="用逗号分隔" className="sm:col-span-2">
              <Input name="tags" defaultValue={meta.tags.join("，")} placeholder="例如：主力，CN2" />
            </Field>
            <Field label="备注" hint="仅自己可见" className="sm:col-span-2">
              <Textarea name="note" defaultValue={meta.note} maxLength={500} rows={2} />
            </Field>
            <Field label="公开备注" hint="显示在公开状态页" className="sm:col-span-2">
              <Input name="public_note" defaultValue={meta.public_note} maxLength={200} />
            </Field>
            <div className="rounded-lg border p-4 sm:col-span-2">
              <Toggle name="public" label="显示在公开状态页" hint="任何人无需登录即可查看，公开哪些内容在“状态页”中设置" defaultChecked={meta.public} />
            </div>
          </TabsContent>
          <TabsContent forceMount value="billing" data-tab="billing" className={panel}>
            <Field label="到期日">
              <Input name="expires_on" type="date" defaultValue={meta.expires_on} />
            </Field>
            <Field label="计费周期（天）" hint="0 为不设置">
              <Input name="cycle_days" type="number" min={0} max={3660} required defaultValue={meta.cycle_days} list="cycles" />
            </Field>
            <Field label="价格">
              <Input name="price_amount" type="number" min={0} step="any" required defaultValue={meta.price_amount} />
            </Field>
            <Field label="币种">
              <Input name="currency" defaultValue={meta.currency || "$"} maxLength={8} list="currencies" />
            </Field>
            {legacyPrice && (
              <Field label="价格说明" hint="填写金额后自动替换" className="sm:col-span-2">
                <Input name="price" defaultValue={meta.price} maxLength={32} />
              </Field>
            )}
            <div className="rounded-lg border p-4 sm:col-span-2">
              <Toggle name="auto_renewal" label="自动续费" hint="仅作记录，续费后请自行更新到期日" defaultChecked={meta.auto_renewal} />
            </div>
          </TabsContent>
          <TabsContent forceMount value="traffic" data-tab="traffic" className={panel}>
            <Field label="月流量上限（GB）" hint="0 为不限">
              <Input name="limit" type="number" min={0} step="any" required defaultValue={+(meta.traffic_limit / GB).toFixed(3)} />
            </Field>
            <Field label="每月重置日">
              <Input name="reset_day" type="number" min={1} max={31} required defaultValue={meta.reset_day} />
            </Field>
            <Field label="计费方式" className="sm:col-span-2">
              <NativeSelect name="mode" defaultValue={meta.traffic_mode}>
                <NativeSelectOption value="sum">上行 + 下行</NativeSelectOption>
                <NativeSelectOption value="out">仅上行</NativeSelectOption>
                <NativeSelectOption value="max">取较大的一项</NativeSelectOption>
              </NativeSelect>
            </Field>
          </TabsContent>
        </Tabs>
        <datalist id="groups">{groups.map((g) => <option key={g} value={g} />)}</datalist>
        <datalist id="currencies">{["$", "¥", "€", "£", "HK$"].map((c) => <option key={c} value={c} />)}</datalist>
        <datalist id="cycles">
          <option value="30">月</option>
          <option value="90">季</option>
          <option value="365">年</option>
        </datalist>
        {error}
        <Actions>
          <Button type="button" variant="outline" onClick={onClose}>取消</Button>
          <Button disabled={busy}>保存</Button>
        </Actions>
      </form>
    </Modal>
  );
}

export function DeleteNode({ node, onClose }: { node: Node; onClose: () => void }) {
  return (
    <Confirm
      title={`删除“${node.name}”？`}
      description="该节点的凭证会立即失效，agent 将无法继续上报。要重新接入，需要再次注册。"
      action="删除节点"
      onConfirm={() => api.remove(node.id)}
      onClose={onClose}
    />
  );
}
