import { ActivityIcon, InboxIcon, MonitorIcon, MoonIcon, SunIcon } from "lucide-react";
import type { ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { setTheme, type Theme, useTheme } from "@/lib/theme";
import { cn } from "@/lib/utils";

export function Logo({ className }: { className?: string }) {
  return (
    <span className={cn("grid size-8 shrink-0 place-items-center rounded-lg bg-primary text-primary-foreground", className)}>
      <ActivityIcon className="size-5" aria-hidden="true" />
    </span>
  );
}

export function ThemeMenu() {
  const theme = useTheme();
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <Button variant="ghost" size="icon" aria-label="切换外观">
          <SunIcon className="dark:hidden" />
          <MoonIcon className="hidden dark:block" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end">
        <DropdownMenuRadioGroup value={theme} onValueChange={(v) => setTheme(v as Theme)}>
          <DropdownMenuRadioItem value="light"><SunIcon />浅色</DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="dark"><MoonIcon />深色</DropdownMenuRadioItem>
          <DropdownMenuRadioItem value="system"><MonitorIcon />跟随系统</DropdownMenuRadioItem>
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** 单选的分段按钮，外观与 shadcn Tabs 一致，用于筛选而不是切换标签页内容。 */
export function Segmented<T extends string | number>(props: {
  label: string;
  value: T;
  options: { value: T; label: ReactNode; name?: string }[];
  onChange: (value: T) => void;
}) {
  return (
    <div role="group" aria-label={props.label} className="inline-flex h-9 max-w-full items-center overflow-x-auto rounded-lg bg-muted p-[3px]">
      {props.options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === props.value}
          aria-label={o.name}
          title={o.name}
          onClick={() => props.onChange(o.value)}
          className="inline-flex h-full shrink-0 items-center gap-1.5 rounded-md px-3 text-sm font-medium whitespace-nowrap text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:ring-inset aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm dark:aria-pressed:bg-input/50 [&_svg]:size-4"
        >
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function StatusDot({ online }: { online: boolean }) {
  // 离线用方形，不只靠颜色区分
  return <span aria-hidden="true" className={cn("size-2 shrink-0", online ? "rounded-full bg-success-mark" : "rounded-[2px] bg-destructive")} />;
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <Card className="items-center gap-2 border-dashed px-6 py-16 text-center shadow-none">
      <InboxIcon className="mb-2 size-6 text-muted-foreground" aria-hidden="true" />
      <h2 className="font-semibold">{title}</h2>
      <div className="max-w-md text-sm text-muted-foreground">{children}</div>
    </Card>
  );
}

export function ErrorText({ children }: { children: ReactNode }) {
  return children ? <p role="alert" className="text-sm text-destructive">{children}</p> : null;
}

export const errorMessage = (e: unknown) => (e instanceof Error ? e.message : "未知错误");
