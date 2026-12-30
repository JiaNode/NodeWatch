import { PencilIcon, PlusIcon, Trash2Icon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, type Node, type Probe } from "./api";
import { Empty, ErrorText, errorMessage } from "./common";
import { Actions, Confirm, Field, Modal, Toggle, useSubmit } from "./form";
import { SettingsPage } from "./SettingsPage";

const EMPTY: Probe = { id: 0, name: "", host: "", port: 443, all_nodes: true, node_ids: [] };

export function Probes({ nodes }: { nodes: Node[] }) {
  const [data, setData] = useState<{ probes: Probe[]; max: number } | null>(null);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<Probe | null>(null);
  const [deleting, setDeleting] = useState<Probe | null>(null);
  const load = useCallback(async () => {
    try {
      setData(await api.probes());
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);
  useEffect(() => void load(), [load]);

  const full = data !== null && data.probes.length >= data.max;
  const add = data && (
    <Button disabled={full} onClick={() => setEditing(EMPTY)}>
      {!full && <PlusIcon />}
      {full ? `最多 ${data.max} 个` : "添加目标"}
    </Button>
  );
  return (
    <SettingsPage
      description="节点每分钟连接一次这些地址，记录延迟和丢包。只建立 TCP 连接，不发送数据。结果在节点详情的“延迟”中查看。"
      action={data?.probes.length ? add : undefined}
    >
      <ErrorText>{error}</ErrorText>
      {data && !data.probes.length && (
        <Empty title="还没有监测目标">
          <p>添加一个域名或 IP，比较各节点到它的延迟。</p>
          <div className="mt-4">{add}</div>
        </Empty>
      )}
      {data && data.probes.length > 0 && (
        <Card className="gap-0 divide-y py-0">
          {data.probes.map((p) => (
            <div key={p.id} className="flex items-center gap-2 px-5 py-4">
              <div className="min-w-0 flex-1">
                <h2 className="font-medium wrap-anywhere">{p.name}</h2>
                <p className="text-sm wrap-anywhere text-muted-foreground">
                  {p.host.includes(":") ? `[${p.host}]` : p.host}:{p.port} ·{" "}
                  {p.all_nodes ? "所有节点" : nodes.filter((n) => p.node_ids.includes(n.id)).map((n) => n.name).join("、") || "没有节点"}
                </p>
              </div>
              <Button variant="ghost" size="icon" onClick={() => setEditing(p)} aria-label={`编辑 ${p.name}`}><PencilIcon /></Button>
              <Button variant="ghost" size="icon" onClick={() => setDeleting(p)} aria-label={`删除 ${p.name}`}><Trash2Icon /></Button>
            </div>
          ))}
        </Card>
      )}
      {editing && (
        <Edit
          probe={editing}
          nodes={nodes}
          onDone={() => {
            setEditing(null);
            load();
          }}
          onClose={() => setEditing(null)}
        />
      )}
      {deleting && (
        <Confirm
          title={`删除“${deleting.name}”？`}
          description="会同时删除它的全部历史数据。"
          action="删除"
          onConfirm={async () => {
            await api.deleteProbe(deleting.id);
            await load();
          }}
          onClose={() => setDeleting(null)}
        />
      )}
    </SettingsPage>
  );
}

function Edit({ probe, nodes, onDone, onClose }: { probe: Probe; nodes: Node[]; onDone: () => void; onClose: () => void }) {
  const [all, setAll] = useState(probe.all_nodes);
  const existing = probe.id > 0;
  const { busy, error, submit } = useSubmit(async (form) => {
    await api.saveProbe({
      id: probe.id,
      name: String(form.get("name")),
      host: existing ? probe.host : String(form.get("host")).trim(),
      port: existing ? probe.port : Number(form.get("port")),
      all_nodes: all,
      node_ids: all ? [] : form.getAll("node").map(String),
    });
    onDone();
  });
  return (
    <Modal
      title={existing ? "编辑监测目标" : "添加监测目标"}
      description={existing ? "地址不能修改，以免历史曲线混入两个目标。需要更换时请新建。" : undefined}
      onClose={onClose}
    >
      <form onSubmit={submit} className="grid gap-5">
        <Field label="名称">
          <Input name="name" defaultValue={probe.name} maxLength={64} required placeholder="例如：上海电信" />
        </Field>
        <div className="grid gap-4 sm:grid-cols-[1fr_7rem]">
          <Field label="域名或 IP">
            <Input name="host" defaultValue={probe.host} maxLength={253} required disabled={existing} placeholder="例如：example.com" />
          </Field>
          <Field label="端口">
            <Input name="port" type="number" min={1} max={65535} defaultValue={probe.port} required disabled={existing} />
          </Field>
        </div>
        <div className="grid gap-4 rounded-lg border p-4">
          <Toggle label="由所有节点检测" hint="包括以后添加的节点" checked={all} onChange={setAll} />
          {!all && (
            <fieldset className="grid max-h-52 gap-3 overflow-auto border-t pt-4 sm:grid-cols-2">
              <legend className="sr-only">由哪些节点检测</legend>
              {nodes.map((n) => (
                <Label key={n.id} className="min-w-0 font-normal">
                  <Checkbox name="node" value={n.id} defaultChecked={probe.node_ids.includes(n.id)} />
                  <span className="truncate">{n.name}</span>
                </Label>
              ))}
            </fieldset>
          )}
        </div>
        {error}
        <Actions>
          <Button type="button" variant="outline" onClick={onClose}>取消</Button>
          <Button disabled={busy}>保存</Button>
        </Actions>
      </form>
    </Modal>
  );
}
