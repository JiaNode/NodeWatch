import { ChartLineIcon, TableIcon } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Button } from "@/components/ui/button";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { load, store } from "@/lib/storage";
import type { HistorySource, Node } from "./api";
import { Segmented } from "./common";
import { Performance, RANGES } from "./History";
import { LatencyPanel, type LatencyMode } from "./Latency";
import { System } from "./NodeSystem";
import { TrafficPanel } from "./Traffic";

const LABELS = { performance: "性能", latency: "延迟", traffic: "流量", system: "系统", hardware: "硬件" };
export type NodeTab = keyof typeof LABELS;

/** 节点详情，后台和公开状态页共用；tabs 决定显示哪些标签页，hardware 是公开页的硬件详情。 */
export function NodeTabs({ node, tabs, source, hardware }: { node: Node; tabs: NodeTab[]; source: HistorySource; hardware?: ReactNode }) {
  const [chosen, setChosen] = useState<NodeTab | null>(null);
  const [range, setRange] = useState<number>(86400);
  const [table, setTable] = useState(false);
  const [mode, setMode] = useState<LatencyMode>(() => load("latency-mode", ["merged", "split"]));
  const tab = chosen && tabs.includes(chosen) ? chosen : tabs[0];
  if (!tab) return null;
  return (
    <Tabs value={tab} onValueChange={(v) => setChosen(v as NodeTab)} className="gap-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <TabsList>
          {tabs.map((t) => <TabsTrigger key={t} value={t} className="px-3">{LABELS[t]}</TabsTrigger>)}
        </TabsList>
        <div className="flex flex-wrap items-center gap-2">
          {tab === "latency" && !table && (
            <Segmented
              label="图表排列"
              value={mode}
              onChange={(v) => {
                setMode(v);
                store("latency-mode", v);
              }}
              options={[{ value: "merged", label: "合并" }, { value: "split", label: "分开" }]}
            />
          )}
          {(tab === "performance" || tab === "latency") && (
            <NativeSelect aria-label="时间范围" value={range} onChange={(e) => setRange(Number(e.target.value))}>
              {RANGES.map(([label, secs]) => <NativeSelectOption key={secs} value={secs}>最近 {label}</NativeSelectOption>)}
            </NativeSelect>
          )}
          {tab !== "system" && tab !== "hardware" && (
            <Button variant="outline" onClick={() => setTable(!table)}>
              {table ? <ChartLineIcon /> : <TableIcon />}
              {table ? "看图表" : "看表格"}
            </Button>
          )}
        </div>
      </div>
      <TabsContent value="performance" className="grid gap-4"><Performance node={node} range={range} table={table} source={source} /></TabsContent>
      <TabsContent value="latency" className="grid gap-4"><LatencyPanel node={node} range={range} table={table} mode={mode} source={source} /></TabsContent>
      <TabsContent value="traffic" className="grid gap-4 justify-items-start *:w-full *:[[role=group]]:w-fit"><TrafficPanel node={node} table={table} source={source} /></TabsContent>
      <TabsContent value="system"><System node={node} /></TabsContent>
      <TabsContent value="hardware">{hardware}</TabsContent>
    </Tabs>
  );
}
