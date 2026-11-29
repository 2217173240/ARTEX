"use client";

import { useI18n } from "@/lib/i18n";

import { useEffect, useState } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";

export default function SetupPage() {
  const { t: uiText } = useI18n();
  const router = useRouter();
  const [setupToken, setSetupToken] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState<{ key: string } | { message: string } | null>(null);
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  // 查不到初始化状态时不能默认当成"未初始化"——那样会把初始化表单摆给一个
  // 其实已经设过密码的实例，用户照着填就会覆盖掉原密码。此时关闭入口。
  const [unavailable, setUnavailable] = useState(false);

  useEffect(() => {
    api
      .authStatus()
      .then(({ initialized }) => {
        if (initialized) router.replace("/login");
      })
      .catch((err) => {
        setError(err instanceof Error ? { message: err.message } : { key: "无法连接到后端服务" });
        setUnavailable(true);
      })
      .finally(() => setChecking(false));
  }, [router]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!setupToken.trim()) {
      setError({ key: "请输入初始化令牌" });
      return;
    }
    if (password !== confirm) {
      setError({ key: "两次输入的密码不一致" });
      return;
    }
    if ([...password].length < 8) {
      setError({ key: "密码长度至少 8 位" });
      return;
    }
    setLoading(true);
    setError(null);
    try {
      await api.initPassword(password, setupToken.trim());
      setSetupToken("");
      await auth.signedIn();
      router.replace("/function/tasks");
    } catch (err) {
      setError(err instanceof Error ? { message: err.message } : { key: "初始化失败" });
    } finally {
      setLoading(false);
    }
  }

  if (checking) return null;

  return (
    <div className="flex min-h-dvh">
      {/* Left panel */}
      <div className="hidden flex-col items-center justify-center bg-primary p-12 text-center lg:flex lg:w-1/3">
        <div className="relative flex items-center justify-center">
          <div className="absolute size-80 rounded-full border border-primary-foreground/10" />
          <div className="absolute size-60 rounded-full border border-primary-foreground/15" />
          <div className="absolute size-40 rounded-full border border-primary-foreground/20" />
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img src="/logo.svg" alt="ARTEX" width={160} height={160} className="relative brightness-0 invert" />
        </div>
      </div>

      {/* Right panel */}
      <div className="flex w-full items-center justify-center overflow-y-auto bg-background p-8 lg:w-2/3">
        <div className="w-full max-w-md space-y-10 py-8 sm:py-16">
          <div className="space-y-4 text-center">
            <h2 className="text-2xl font-medium tracking-tight">
              {unavailable ? uiText("无法确认初始化状态") : uiText("初始化密码")}
            </h2>
            <p className="mx-auto max-w-xl text-muted-foreground">
              {unavailable
                ? uiText("后端或数据库暂时不可用。为避免覆盖实例上已有的密码，初始化入口已临时关闭——请恢复服务后重试。")
                : uiText("首次使用 ARTEX，请为账户设置一个登录密码（至少 8 位）")}
            </p>
          </div>
          {unavailable ? (
            <div className="flex flex-col gap-4">
              {error && (
                <p className="text-center text-sm text-destructive">
                  {"key" in error ? uiText(error.key) : error.message}
                </p>
              )}
              <Button type="button" className="w-full" onClick={() => window.location.reload()}>
                {uiText("重试")}
              </Button>
            </div>
          ) : (
            <form onSubmit={handleSubmit} className="flex flex-col gap-4">
              <div className="space-y-1.5">
                <Label htmlFor="setup-token">{uiText("初始化令牌")}</Label>
                <Input
                  id="setup-token"
                  type="password"
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  placeholder={uiText("粘贴初始化令牌")}
                  autoFocus
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  aria-describedby="setup-token-help"
                />
                <p id="setup-token-help" className="text-sm text-muted-foreground">
                  {uiText("从启动日志标出的 setup.token 文件读取令牌。令牌仅用于首次设置密码。")}
                </p>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="password">{uiText("新密码")}</Label>
                <Input
                  id="password"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  placeholder={uiText("至少 8 位")}
                  autoComplete="new-password"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="confirm">{uiText("确认密码")}</Label>
                <Input
                  id="confirm"
                  type="password"
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                  placeholder={uiText("再次输入密码")}
                  autoComplete="new-password"
                />
              </div>
              {error && (
                <p className="text-sm text-destructive">{"key" in error ? uiText(error.key) : error.message}</p>
              )}
              <Button type="submit" className="w-full" disabled={loading || !setupToken.trim() || !password || !confirm}>
                {loading ? uiText("保存中...") : uiText("设置密码并登录")}
              </Button>
            </form>
          )}
        </div>
      </div>
    </div>
  );
}
