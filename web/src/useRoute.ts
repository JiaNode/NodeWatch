import { useSyncExternalStore } from "react";

export const PAGES = ["nodes", "probes", "sites", "alerts", "status", "keys", "security", "logs"] as const;
export type Page = (typeof PAGES)[number];
export interface Route {
  page: Page;
  /** 只在节点详情页有值。 */
  nodeId?: string;
}

export const nodeHref = (id: string) => `#/nodes/${encodeURIComponent(id)}`;

/** 页面地址写在 # 之后，刷新和后退都有效，也不需要服务端路由。 */
export function useRoute(): Route {
  const hash = useSyncExternalStore(
    (notify) => {
      addEventListener("hashchange", notify);
      return () => removeEventListener("hashchange", notify);
    },
    () => location.hash,
  );
  const [, page, id] = hash.split("/");
  const known = PAGES.find((p) => p === page) ?? "nodes";
  return { page: known, nodeId: known === "nodes" && id ? safeDecode(id) : undefined };
}

function safeDecode(text: string) {
  try {
    return decodeURIComponent(text);
  } catch {
    return text;
  }
}
