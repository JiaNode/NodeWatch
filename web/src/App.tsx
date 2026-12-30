import { type FormEvent, useCallback, useEffect, useState } from "react";
import { ApiError, api, type Session } from "./api";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { ErrorText, errorMessage, Logo } from "./common";
import { Dashboard } from "./Dashboard";
import { Field } from "./form";
import { StatusPage } from "./StatusPage";

type State = { kind: "loading" } | { kind: "error"; message: string } | { kind: "login" } | { kind: "ready"; session: Session };

export function App() {
  return location.pathname === "/status" ? <StatusPage /> : <Admin />;
}

function Admin() {
  const [state, setState] = useState<State>({ kind: "loading" });

  const load = useCallback(() => {
    setState({ kind: "loading" });
    api.session().then(
      (session) => setState({ kind: "ready", session }),
      (e) =>
        setState(
          e instanceof ApiError && e.status === 401 ? { kind: "login" } : { kind: "error", message: errorMessage(e) },
        ),
    );
  }, []);
  useEffect(load, [load]);
  const toLogin = useCallback(() => setState({ kind: "login" }), []);

  switch (state.kind) {
    case "loading":
      return <p className="grid min-h-svh place-items-center text-sm text-muted-foreground">加载中…</p>;
    case "error":
      return (
        <div className="grid min-h-svh place-content-center justify-items-center gap-4 p-6 text-center">
          <ErrorText>{state.message}</ErrorText>
          <Button variant="outline" onClick={load}>重试</Button>
        </div>
      );
    case "login":
      return <Login onLogin={(session) => setState({ kind: "ready", session })} />;
    case "ready":
      return <Dashboard username={state.session.username} onSignedOut={toLogin} />;
  }
}

function Login({ onLogin }: { onLogin: (s: Session) => void }) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [needCode, setNeedCode] = useState(false);

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    setBusy(true);
    setError("");
    try {
      onLogin(await api.login(String(form.get("username")), String(form.get("password")), String(form.get("code") ?? "")));
    } catch (e) {
      const wantsCode = e instanceof ApiError && e.reason === "totp_required";
      // 第一次只是提示输入验证码，不算错误。
      setError(wantsCode && !needCode ? "" : errorMessage(e));
      if (wantsCode) setNeedCode(true);
      setBusy(false);
    }
  };

  return (
    <main className="grid min-h-svh place-items-center bg-muted/40 p-4">
      <Card className="w-full max-w-sm gap-6 p-6">
        <div className="grid justify-items-center gap-3 text-center">
          <Logo className="size-10" />
          <div>
            <h1 className="text-lg font-semibold">登录 NodeWatch</h1>
            <p className="mt-1 text-sm text-muted-foreground">{needCode ? "输入验证器上的验证码完成登录" : "使用管理员账号登录"}</p>
          </div>
        </div>
        <form onSubmit={submit} className="grid gap-5">
          <Field label="用户名">
            <Input name="username" autoComplete="username" required autoFocus />
          </Field>
          <Field label="密码">
            <Input name="password" type="password" autoComplete="current-password" required />
          </Field>
          {needCode && (
            <Field label="两步验证码或恢复码">
              <Input name="code" autoComplete="one-time-code" autoCapitalize="none" spellCheck={false} required autoFocus />
            </Field>
          )}
          <ErrorText>{error}</ErrorText>
          <Button disabled={busy}>{busy ? "登录中…" : "登录"}</Button>
        </form>
      </Card>
    </main>
  );
}
