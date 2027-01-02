import { CheckIcon, CopyIcon, EyeIcon, EyeOffIcon } from "lucide-react";
import { cloneElement, type ComponentProps, type FormEvent, type ReactElement, type ReactNode, useId, useState } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { cn } from "@/lib/utils";
import { ErrorText, errorMessage } from "./common";

export function Modal(props: { title: string; description?: ReactNode; className?: string; onClose: () => void; children: ReactNode }) {
  return (
    <Dialog open onOpenChange={(open) => !open && props.onClose()}>
      <DialogContent className={props.className} {...(props.description ? {} : { "aria-describedby": undefined })}>
        <DialogHeader>
          <DialogTitle>{props.title}</DialogTitle>
          {props.description && <DialogDescription>{props.description}</DialogDescription>}
        </DialogHeader>
        {props.children}
      </DialogContent>
    </Dialog>
  );
}

/** 删除前的确认；失败时保持打开并显示原因。 */
export function Confirm(props: { title: string; description: string; action: string; onConfirm: () => Promise<void>; onClose: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const confirm = async () => {
    setBusy(true);
    setError("");
    try {
      await props.onConfirm();
      props.onClose();
    } catch (e) {
      setError(errorMessage(e));
      setBusy(false);
    }
  };
  return (
    <AlertDialog open onOpenChange={(open) => !open && props.onClose()}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{props.title}</AlertDialogTitle>
          <AlertDialogDescription>{props.description}</AlertDialogDescription>
        </AlertDialogHeader>
        <ErrorText>{error}</ErrorText>
        <AlertDialogFooter>
          <AlertDialogCancel>取消</AlertDialogCancel>
          <Button variant="destructive" disabled={busy} onClick={confirm}>{props.action}</Button>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** 提交表单并统一处理进行中与错误状态。 */
export function useSubmit(action: (form: FormData) => Promise<void>) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setError("");
    try {
      await action(form);
    } catch (e) {
      setError(errorMessage(e));
    }
    setBusy(false);
  };
  return { busy, error: <ErrorText>{error}</ErrorText>, submit };
}

export function Field(props: { label: string; hint?: ReactNode; className?: string; children: ReactElement<{ id?: string; "aria-describedby"?: string }> }) {
  const id = useId();
  return (
    <div className={cn("grid min-w-0 content-start gap-2 *:data-[slot=native-select-wrapper]:w-full", props.className)}>
      <Label htmlFor={id}>{props.label}</Label>
      {cloneElement(props.children, { id, "aria-describedby": props.hint ? `${id}-hint` : undefined })}
      {props.hint && <p id={`${id}-hint`} className="text-xs text-muted-foreground">{props.hint}</p>}
    </div>
  );
}

// 浏览器会无视 autoComplete="off"，把面板密码填进密码框。用文本框加 CSS 遮挡可以避免；不支持时退回密码框。
const canMask = typeof CSS !== "undefined" && CSS.supports("-webkit-text-security", "disc");

/** 填写 Token、Key 等密钥：默认遮挡，可显示核对，不会被自动填入面板密码。 */
export function SecretInput({ saved, placeholder, ...props }: ComponentProps<typeof Input> & { saved: boolean }) {
  const [shown, setShown] = useState(false);
  const label = shown ? "隐藏" : "显示";
  return (
    <div className="relative">
      <Input
        {...props}
        type={shown || canMask ? "text" : "password"}
        className={cn("pr-10", !shown && "[-webkit-text-security:disc] placeholder-shown:[-webkit-text-security:none]")}
        placeholder={saved ? "已设置，留空则不修改" : (placeholder ?? " ")}
        autoComplete="off"
        autoCapitalize="none"
        autoCorrect="off"
        spellCheck={false}
        data-1p-ignore
        data-bwignore
        data-lpignore="true"
      />
      <Button
        type="button"
        variant="ghost"
        size="icon"
        className="absolute top-0.5 right-0.5 size-8 text-muted-foreground"
        aria-label={label}
        title={label}
        onClick={() => setShown(!shown)}
      >
        {shown ? <EyeOffIcon /> : <EyeIcon />}
      </Button>
    </div>
  );
}

/** 一行开关：左侧说明，右侧开关。 */
export function Toggle(props: { label: string; hint?: string; name?: string; defaultChecked?: boolean; checked?: boolean; onChange?: (on: boolean) => void }) {
  const id = useId();
  return (
    <div className="flex items-center justify-between gap-4">
      <div className="grid gap-1">
        <Label htmlFor={id}>{props.label}</Label>
        {props.hint && <p id={`${id}-hint`} className="text-xs text-muted-foreground">{props.hint}</p>}
      </div>
      <Switch
        id={id}
        name={props.name}
        defaultChecked={props.defaultChecked}
        checked={props.checked}
        onCheckedChange={props.onChange}
        aria-describedby={props.hint ? `${id}-hint` : undefined}
      />
    </div>
  );
}

export function Command({ text }: { text: string }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setState("copied");
    } catch {
      setState("failed"); // 非 HTTPS 页面没有剪贴板权限
    }
  };
  return (
    <div className="flex min-w-0 items-start gap-2 rounded-md border bg-muted/50 p-2 pl-3">
      <code className="min-w-0 flex-1 py-1.5 font-mono text-xs leading-relaxed wrap-anywhere whitespace-pre-wrap">{text}</code>
      <Button type="button" variant="outline" size="sm" onClick={copy}>
        {state === "copied" ? <CheckIcon /> : <CopyIcon />}
        {{ idle: "复制", copied: "已复制", failed: "请手动复制" }[state]}
      </Button>
    </div>
  );
}

export function Actions({ children }: { children: ReactNode }) {
  return <div className="flex flex-wrap items-center justify-end gap-2">{children}</div>;
}
