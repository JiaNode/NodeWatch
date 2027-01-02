import { ActivityIcon, AppWindowIcon, BellIcon, ChevronsUpDownIcon, CircleArrowUpIcon, GlobeIcon, KeyRoundIcon, LogOutIcon, PlusIcon, ScrollTextIcon, SearchIcon, ServerIcon, ShieldIcon } from "lucide-react";
import { type ReactNode, useState } from "react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { AlertSettings } from "./AlertSettings";
import { ApiKeys } from "./ApiKeys";
import { ApiError, api, type Node } from "./api";
import { errorMessage, Logo, ThemeMenu } from "./common";
import { AddNode, DeleteNode, EditNode, Upgrade } from "./dialogs";
import { Logs } from "./Logs";
import { NodeDetail } from "./NodeDetail";
import { Nodes } from "./Nodes";
import { Probes } from "./Probes";
import { Security } from "./Security";
import { Sites } from "./Sites";
import { StatusSettings } from "./StatusPage";
import { useLive } from "./useLive";
import { type Page, useRoute } from "./useRoute";

const NAV: { label: string; items: { page: Page; title: string; icon: typeof ServerIcon }[] }[] = [
  {
    label: "监控",
    items: [
      { page: "nodes", title: "节点", icon: ServerIcon },
      { page: "probes", title: "延迟监测", icon: ActivityIcon },
      { page: "sites", title: "网站监测", icon: AppWindowIcon },
      { page: "alerts", title: "通知", icon: BellIcon },
      { page: "status", title: "状态页", icon: GlobeIcon },
    ],
  },
  {
    label: "设置",
    items: [
      { page: "keys", title: "API Key", icon: KeyRoundIcon },
      { page: "security", title: "安全", icon: ShieldIcon },
      { page: "logs", title: "日志", icon: ScrollTextIcon },
    ],
  },
];

export type NodeAction = (kind: "edit" | "delete", node: Node) => void;
type Open = { kind: "add" | "upgrade" } | { kind: "edit" | "delete"; node: Node } | null;

export function Dashboard({ username, onSignedOut }: { username: string; onSignedOut: () => void }) {
  const { nodes, connected } = useLive(onSignedOut);
  const route = useRoute();
  const [open, setOpen] = useState<Open>(null);
  const [error, setError] = useState("");
  const [query, setQuery] = useState("");
  const close = () => setOpen(null);
  const act: NodeAction = (kind, node) => setOpen({ kind, node });

  const logout = async () => {
    try {
      await api.logout();
      onSignedOut();
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) onSignedOut();
      else setError(`退出失败：${errorMessage(e)}`);
    }
  };

  const list = nodes ?? [];
  const title = NAV.flatMap((g) => g.items).find((i) => i.page === route.page)!.title;
  const detail = route.nodeId === undefined ? undefined : list.find((n) => n.id === route.nodeId);
  const overview = route.page === "nodes" && route.nodeId === undefined;

  let content: ReactNode;
  switch (route.page) {
    case "nodes":
      content = overview ? (
        <>
          <Input type="search" aria-label="搜索节点" placeholder="搜索节点" className="sm:hidden" value={query} onChange={(e) => setQuery(e.target.value)} />
          <Nodes nodes={nodes} query={query} onAction={act} onAdd={() => setOpen({ kind: "add" })} />
        </>
      ) : (
        <NodeDetail key={route.nodeId} node={detail} loading={nodes === null} onAction={act} />
      );
      break;
    case "probes":
      content = <Probes nodes={list} />;
      break;
    case "sites":
      content = <Sites />;
      break;
    case "alerts":
      content = <AlertSettings />;
      break;
    case "status":
      content = <StatusSettings publicCount={list.filter((n) => n.meta.public).length} />;
      break;
    case "keys":
      content = <ApiKeys />;
      break;
    case "security":
      content = <Security />;
      break;
    case "logs":
      content = <Logs />;
  }

  return (
    // 桌面端侧栏固定展开，手机上变成抽屉
    <SidebarProvider open onOpenChange={() => {}}>
      <Nav page={route.page} nodes={nodes} username={username} onUpgrade={() => setOpen({ kind: "upgrade" })} onLogout={logout} />
      <SidebarInset className="min-w-0">
        <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center gap-2 border-b bg-background px-4 md:px-6">
          <SidebarTrigger className="-ml-1.5 md:hidden" />
          {overview || route.page !== "nodes" ? (
            <h1 className="font-semibold">{title}</h1>
          ) : (
            <nav aria-label="位置" className="flex min-w-0 items-center gap-2 text-sm">
              <a href="#/nodes" className="text-muted-foreground hover:text-foreground">节点</a>
              <span className="text-muted-foreground" aria-hidden="true">/</span>
              <span className="truncate" aria-current="page">{detail?.name ?? "节点详情"}</span>
            </nav>
          )}
          <div className="ml-auto flex items-center gap-2">
            {overview && (
              <div className="relative hidden sm:block">
                <SearchIcon className="pointer-events-none absolute top-2.5 left-3 size-4 text-muted-foreground" aria-hidden="true" />
                <Input type="search" aria-label="搜索节点" placeholder="搜索节点" className="w-48 pl-9 lg:w-64" value={query} onChange={(e) => setQuery(e.target.value)} />
              </div>
            )}
            <ThemeMenu />
            {overview && (
              <Button onClick={() => setOpen({ kind: "add" })}>
                <PlusIcon />
                添加节点
              </Button>
            )}
          </div>
        </header>
        <div className="flex flex-1 flex-col gap-5 p-4 md:p-6">
          {!connected && (
            <Alert role="status">
              <AlertDescription className="text-warning">与面板的实时连接已中断，正在重连。下面显示的是断开前的数据。</AlertDescription>
            </Alert>
          )}
          {error && (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          {content}
        </div>
      </SidebarInset>
      {open?.kind === "upgrade" && <Upgrade nodes={list} onClose={close} />}
      {open?.kind === "add" && <AddNode nodes={list} onClose={close} />}
      {open?.kind === "edit" && (
        <EditNode node={open.node} groups={[...new Set(list.map((n) => n.meta.group).filter(Boolean))]} onClose={close} />
      )}
      {open?.kind === "delete" && <DeleteNode node={open.node} onClose={close} />}
    </SidebarProvider>
  );
}

function Nav({ page, nodes, username, onUpgrade, onLogout }: { page: Page; nodes: Node[] | null; username: string; onUpgrade: () => void; onLogout: () => void }) {
  const { setOpenMobile } = useSidebar();
  return (
    <Sidebar>
      <SidebarHeader className="flex-row items-center gap-2.5 px-4 pt-3.5">
        <Logo />
        <div className="grid leading-tight">
          <span className="text-sm font-semibold">NodeWatch</span>
          <span className="text-xs text-muted-foreground">{nodes ? `${nodes.filter((n) => n.online).length} 个节点在线` : "连接中…"}</span>
        </div>
      </SidebarHeader>
      <SidebarContent>
        {NAV.map((group) => (
          <SidebarGroup key={group.label}>
            <SidebarGroupLabel>{group.label}</SidebarGroupLabel>
            <SidebarGroupContent>
              <SidebarMenu>
                {group.items.map((item) => (
                  <SidebarMenuItem key={item.page}>
                    <SidebarMenuButton asChild isActive={page === item.page}>
                      <a href={`#/${item.page}`} aria-current={page === item.page ? "page" : undefined} onClick={() => setOpenMobile(false)}>
                        <item.icon />
                        <span>{item.title}</span>
                      </a>
                    </SidebarMenuButton>
                    {item.page === "nodes" && nodes && <SidebarMenuBadge>{nodes.length}</SidebarMenuBadge>}
                  </SidebarMenuItem>
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarFooter>
        <SidebarMenu>
          <SidebarMenuItem>
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger asChild>
                <SidebarMenuButton size="lg" aria-label={`账户 ${username}`}>
                  <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-muted text-sm font-medium uppercase">{username.slice(0, 1)}</span>
                  <span className="truncate">{username}</span>
                  <ChevronsUpDownIcon className="ml-auto" />
                </SidebarMenuButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent side="top" align="start" className="w-52">
                <DropdownMenuItem onSelect={onUpgrade}>
                  <CircleArrowUpIcon />
                  升级
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={onLogout}>
                  <LogOutIcon />
                  退出登录
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarFooter>
    </Sidebar>
  );
}
