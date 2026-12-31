import { PencilIcon, TriangleAlertIcon } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { api, type Node } from "./api";
import { ChartSkeleton } from "./ChartCard";
import { Empty, StatusDot } from "./common";
import type { NodeAction } from "./Dashboard";
import { daysUntil, expiryText, issues, shortDuration, systemText } from "./format";
import { GeoCredit, NodeMenu, OfflineBadge } from "./Nodes";
import { NodeTabs } from "./NodeTabs";

export function NodeDetail({ node, loading, onAction }: { node: Node | undefined; loading: boolean; onAction: NodeAction }) {
  if (!node)
    return loading ? (
      <ChartSkeleton />
    ) : (
      <Empty title="没有找到这个节点">
        它可能已被删除。
        <Button asChild variant="outline" className="mt-4 flex"><a href="#/nodes">返回节点列表</a></Button>
      </Empty>
    );
  const { meta, metrics: m } = node;
  const facts = [
    systemText(node.host),
    node.online && m && m.uptime > 0 && `已运行 ${shortDuration(m.uptime)}`,
    meta.expires_on && expiryText(daysUntil(meta.expires_on)).replace(/后$/, "后到期"),
    meta.price,
    meta.auto_renewal && "自动续费",
  ].filter(Boolean);
  return (
    <>
      <div className="flex items-start gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="mr-1 text-2xl font-semibold tracking-tight wrap-anywhere">{node.name}</h1>
            {node.online ? <Badge variant="outline"><StatusDot online />在线</Badge> : <OfflineBadge node={node} />}
            {node.region && <Badge variant="outline">{node.region}</Badge>}
            {meta.tags.map((t) => <Badge key={t} variant="secondary">{t}</Badge>)}
          </div>
          <p className="mt-1 text-sm text-muted-foreground">{facts.join(" · ")}</p>
          {meta.note && <p className="mt-1 text-sm wrap-anywhere whitespace-pre-wrap text-muted-foreground">{meta.note}</p>}
        </div>
        <Button variant="outline" onClick={() => onAction("edit", node)}><PencilIcon />编辑</Button>
        <NodeMenu node={node} onAction={onAction} />
      </div>
      {issues(node).map((i) => (
        <Alert key={i.kind} variant={i.severe ? "destructive" : "default"} role="status">
          <TriangleAlertIcon />
          <AlertTitle>{i.title}</AlertTitle>
          <AlertDescription>{i.detail}</AlertDescription>
        </Alert>
      ))}
      <NodeTabs node={node} tabs={["performance", "latency", "traffic", "system"]} source={api} />
      <GeoCredit nodes={[node]} />
    </>
  );
}
