import type { ReactNode } from "react";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";

/** 设置类页面的统一版式：说明在左，主要操作在右。 */
export function SettingsPage({ description, action, children }: { description: string; action?: ReactNode; children: ReactNode }) {
  return (
    <div className="grid w-full max-w-3xl gap-5">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <p className="min-w-0 flex-1 basis-64 text-sm text-muted-foreground">{description}</p>
        {action}
      </div>
      {children}
    </div>
  );
}

export function Section({ title, description, children }: { title: string; description?: ReactNode; children: ReactNode }) {
  return (
    <Card className="min-w-0 gap-5">
      <CardHeader>
        <CardTitle><h2>{title}</h2></CardTitle>
        {description && <CardDescription>{description}</CardDescription>}
      </CardHeader>
      <CardContent className="grid gap-5">{children}</CardContent>
    </Card>
  );
}
