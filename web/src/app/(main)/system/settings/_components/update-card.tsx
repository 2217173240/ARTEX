"use client";

import * as React from "react";

import {
  CheckCircle2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { api } from "@/lib/api";
import { openEventStream } from "@/lib/event-stream";
import { useI18n } from "@/lib/i18n";
import type { UpdateCheck, UpdateProgress } from "@/lib/types";

/** 等待新版本上线的最长时间。一次升级要经过三次进程启动（暂存 → 换装 → 新版），
 *  每次都是秒级，三分钟足够覆盖慢磁盘和 Docker 容器重建。 */
const RESTART_TIMEOUT_MS = 180_000;

function humanSize(n?: number): string {
  if (!n || n <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

export function UpdateCard() {
  const { t: uiText } = useI18n();
  const [info, setInfo] = React.useState<UpdateCheck | null>(null);
  const [checking, setChecking] = React.useState(true);
  const [progress, setProgress] = React.useState<UpdateProgress | null>(null);
  // 与 progress 分开：暂存完成后进程就没了，SSE 会断，此时要切到轮询 /api/health。
  const [restarting, setRestarting] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  const aliveRef = React.useRef(true);
  const activeStreamRef = React.useRef<ReturnType<typeof openEventStream> | null>(null);
  const waitTimerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  const resolveWaitRef = React.useRef<(() => void) | null>(null);

  const sleepCancellable = React.useCallback((ms: number) => {
    return new Promise<void>((resolve) => {
      if (!aliveRef.current) {
        resolve();
        return;
      }
      resolveWaitRef.current = resolve;
      waitTimerRef.current = setTimeout(() => {
        waitTimerRef.current = null;
        if (resolveWaitRef.current === resolve) resolveWaitRef.current = null;
        resolve();
      }, ms);
    });
  }, []);

  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
      activeStreamRef.current?.close();
      activeStreamRef.current = null;
      if (waitTimerRef.current !== null) {
        clearTimeout(waitTimerRef.current);
        waitTimerRef.current = null;
      }
      resolveWaitRef.current?.();
      resolveWaitRef.current = null;
    };
  }, []);

  // quiet 同时决定要不要绕过后端缓存：进页面时的自动检查用缓存（顶栏刚查过），
  // 用户手动点「检查更新」则强制回源，否则刚发布的版本要等缓存过期才看得到。
  const check = React.useCallback(
    (quiet = false) => {
      setChecking(true);
      api
        .checkUpdate(!quiet)
        .then((r) => {
          if (!aliveRef.current) return;
          setInfo(r);
          if (!quiet) {
            if (r.error) toast.error(uiText("检查更新失败：") + r.error);
            else if (r.has_update) toast.success(uiText("发现新版本 {v0}", { v0: r.latest }));
            else if (r.comparable) toast.success(uiText("当前已是最新版本"));
          }
        })
        .catch((e) => {
          if (!aliveRef.current) return;
          if (!quiet) toast.error(uiText("检查更新失败：") + (e as Error).message);
        })
        .finally(() => {
          if (aliveRef.current) setChecking(false);
        });
    },
    [uiText],
  );

  React.useEffect(() => {
    check(true);
  }, [check]);

  // 轮询 /api/health 直到版本号变化。
  //
  // 判据必须是"版本变了"而不是"能连上了"：换装过程中旧版本会短暂地重新起来一次
  // （那一次只负责把 artex.new 换上去然后立刻退出），只看连通性会误判成功。
  const waitForNewVersion = React.useCallback(
    async (fromVersion: string) => {
      if (!aliveRef.current) return;
      setRestarting(true);
      const deadline = Date.now() + RESTART_TIMEOUT_MS;
      while (aliveRef.current && Date.now() < deadline) {
        await sleepCancellable(2000);
        if (!aliveRef.current) return;
        try {
          const j = await api.health();
          if (!aliveRef.current) return;
          if (j.version && j.version !== fromVersion) {
            toast.success(uiText("已更新到 {v0}，正在重新加载页面", { v0: j.version }));
            await sleepCancellable(800);
            if (!aliveRef.current) return;
            window.location.reload();
            return;
          }
        } catch {
          // 重启窗口内连不上是预期的，继续轮询。
        }
      }
      if (!aliveRef.current) return;
      setRestarting(false);
      toast.error(uiText("等待服务重启超时。请检查后端日志，或确认 artex 是通过 start.sh / start.bat 启动的。"));
    },
    [sleepCancellable, uiText],
  );

  // 订阅更新进度。SSE 不走 Next 的 /api 重写（那层会缓冲，事件推不出来）。
  const openStream = React.useCallback(
    (fromVersion: string) => {
      activeStreamRef.current?.close();
      const stream = openEventStream("/api/update/stream", {
        onMessage: (ev) => {
          if (!aliveRef.current) {
            stream.close();
            return;
          }
          let p: UpdateProgress;
          try {
            p = JSON.parse(ev.data) as UpdateProgress;
          } catch {
            return;
          }
          setProgress(p);
          if (p.phase === "failed") {
            stream.close();
            if (activeStreamRef.current === stream) activeStreamRef.current = null;
            setBusy(false);
            toast.error(uiText("更新失败：") + (p.error || p.message));
            return;
          }
          if (p.phase === "staged") {
            stream.close();
            if (activeStreamRef.current === stream) activeStreamRef.current = null;
            void waitForNewVersion(fromVersion);
          }
        },
        onError: () => {
          // 进程退出时 SSE 必然断开。如果已经进入等待重启，这属于正常现象，
          // 交给 /api/health 轮询继续判定即可。
          stream.close();
          if (activeStreamRef.current === stream) activeStreamRef.current = null;
        },
      });
      activeStreamRef.current = stream;
      return stream;
    },
    [waitForNewVersion, uiText],
  );

  const doUpdate = () => {
    if (!info || info.mode === "managed") return;
    const from = info.current;
    const ok = window.confirm(
      uiText("确定更新到 {v0}？\n\n", { v0: info.latest }) +
        uiText("更新会重启程序，正在运行的任务会被中断。\n") +
        (info.mode === "docker"
          ? uiText("\n注意：容器内更新只替换程序本身，不会更新镜像里的 playwright / nmap 等工具链；") +
            uiText("若新版本依赖新工具，请改用 docker compose pull。")
          : ""),
    );
    if (!ok) return;

    setBusy(true);
    setProgress({ phase: "downloading", percent: 0, message: uiText("准备中…") });
    const es = openStream(from);
    api.applyUpdate().catch((e) => {
      es.close();
      if (activeStreamRef.current === es) activeStreamRef.current = null;
      if (!aliveRef.current) return;
      setBusy(false);
      setProgress(null);
      toast.error(uiText("启动更新失败：") + (e as Error).message);
    });
  };

  const doRollback = () => {
    if (!info || info.mode === "managed") return;
    if (
      !window.confirm(
        uiText(
          "回滚到上一版本？\n\n程序会重启，正在运行的任务会被中断。\n注意：数据库结构不会回退，旧版本可能无法识别新版写入的数据。",
        ),
      )
    )
      return;
    const from = info.current;
    setBusy(true);
    api
      .rollbackUpdate()
      .then(() => {
        if (!aliveRef.current) return;
        toast.success(uiText("已切换到上一版本，正在重启…"));
        void waitForNewVersion(from);
      })
      .catch((e) => {
        if (!aliveRef.current) return;
        setBusy(false);
        toast.error(uiText("回滚失败：") + (e as Error).message);
      });
  };

  const managed = info?.mode === "managed";
  let installationLabel = info?.mode === "docker" ? "Docker" : uiText("独立程序");
  if (managed) installationLabel = info?.distribution_channel?.toUpperCase() ?? uiText("安装包");
  const phase = progress?.phase;
  const showProgress = busy || restarting;
  // 只有下载阶段拿得到真实百分比（按 Content-Length 算）。校验/解压/等待重启都是
  // 时长不可知的阶段，进度条填满并加个脉冲动画表示"在忙但说不准还要多久"。
  const downloading = !restarting && phase === "downloading";
  const pct = downloading ? Math.max(progress?.percent ?? 0, 0) : 100;

  return (
    // 设置页是多列瀑布流布局，卡片自己负责行间距并禁止跨列断开（见 page.tsx 的注释）。
    <Card className="mb-4 break-inside-avoid md:mb-6">
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <DownloadIcon className="size-4" />
          {uiText("版本与更新")}
        </CardTitle>
        <CardDescription>
          {managed
            ? uiText("检查新版本，并通过安装包或包管理器升级。")
            : uiText("从 GitHub 检查并安装新版本。更新会重启程序，正在运行的任务会被中断。")}
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">{uiText("当前版本")}</span>
          <Badge variant="secondary" className="font-mono">
            {info?.current ?? "…"}
          </Badge>
          {info && (
            <>
              <Badge variant="outline" className="font-mono">
                {info.os}/{info.arch}
              </Badge>
              <Badge variant="outline">{installationLabel}</Badge>
            </>
          )}
          {info?.latest && (
            <>
              <span className="text-muted-foreground">{uiText("最新版本")}</span>
              <Badge variant={info.has_update ? "default" : "secondary"} className="font-mono">
                {info.latest}
              </Badge>
            </>
          )}
          {info?.html_url && (
            <a
              href={info.html_url}
              target="_blank"
              rel="noopener noreferrer"
              className="inline-flex items-center gap-1 text-xs text-muted-foreground underline-offset-4 hover:underline"
            >
              {uiText("更新日志")} <ExternalLinkIcon className="size-3" />
            </a>
          )}
        </div>

        {managed && (
          <p className="text-xs text-muted-foreground">
            {uiText(
              "此版本由安装包管理。停止 ARTEX 后，使用对应系统和架构的新安装包升级；回滚也通过安装包管理器完成。个人数据保留在用户目录。",
            )}
            {info.distribution_channel === "deb" && (
              <span className="block font-mono">sudo apt install ./&lt;package&gt;.deb</span>
            )}
            {info.distribution_channel === "rpm" && (
              <span className="block font-mono">sudo dnf install ./&lt;package&gt;.rpm</span>
            )}
          </p>
        )}

        {info?.boot_notice && (
          <p className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-xs text-amber-700 dark:text-amber-400">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.boot_notice}
          </p>
        )}

        {info?.error && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-xs text-destructive">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {uiText("无法连接 GitHub：")}
            {info.error}
            {"　"}
            {uiText("可在上方配置全局代理后重试。")}
          </p>
        )}

        {info && !info.comparable && info.reason && <p className="text-xs text-muted-foreground">{info.reason}</p>}

        {!managed && info?.has_update && info.asset_available === false && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-xs text-destructive">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.latest} {uiText("没有提供")} {info.os}/{info.arch} {uiText("的发布包（缺少")} {info.asset}
            {uiText("），无法自动更新。")}
          </p>
        )}

        {!managed && info?.has_update && info.asset_available !== false && (
          <p className="text-xs text-muted-foreground">
            {uiText("将下载")} <span className="font-mono">{info.asset}</span>
            {info.size ? `（${humanSize(info.size)}）` : ""}
            {uiText("，校验 SHA256 并冒烟测试后才会替换，失败自动保留当前版本。")}
          </p>
        )}

        {info && !info.has_update && info.comparable && !info.error && (
          <p className="flex items-center gap-2 text-xs text-muted-foreground">
            <CheckCircle2Icon className="size-3.5 text-emerald-600" />
            {uiText("当前已是最新版本。")}
          </p>
        )}

        {info?.mode === "docker" && info.has_update && (
          <p className="text-xs text-muted-foreground">
            {uiText("Docker 下的更新只替换程序本身，不更新镜像里的 playwright / nmap 等工具链，且")}
            <span className="font-mono"> docker compose up -d </span>
            {uiText("重建容器后会退回镜像自带的版本。需要连镜像一起升级请执行")}
            <span className="font-mono"> docker compose pull artex &amp;&amp; docker compose up -d artex</span>。
          </p>
        )}

        {showProgress && (
          <div className="space-y-1.5">
            <Progress value={pct} className={downloading ? undefined : "animate-pulse"} />
            <p className="text-xs text-muted-foreground">
              {restarting ? uiText("正在重启并应用新版本，请稍候（页面会自动刷新）…") : progress?.message}
            </p>
          </div>
        )}

        <div className="flex flex-wrap gap-2">
          <Button variant="outline" size="sm" onClick={() => check(false)} disabled={checking || busy || restarting}>
            <RefreshCwIcon className={checking ? "size-4 animate-spin" : "size-4"} />
            {uiText("检查更新")}
          </Button>
          {managed ? (
            info?.release_url && (
              <Button size="sm" asChild>
                <a href={info.release_url} target="_blank" rel="noopener noreferrer">
                  <ExternalLinkIcon className="size-4" />
                  {uiText("获取安装包")}
                </a>
              </Button>
            )
          ) : (
            <Button
              size="sm"
              onClick={doUpdate}
              disabled={busy || restarting || !info?.has_update || info?.asset_available === false}
            >
              <DownloadIcon className="size-4" />
              {info?.has_update ? uiText("更新到 {v0}", { v0: info.latest }) : uiText("立即更新")}
            </Button>
          )}
          {!managed && info?.has_backup && (
            <Button variant="ghost" size="sm" onClick={doRollback} disabled={busy || restarting}>
              <RotateCcwIcon className="size-4" />
              {uiText("回滚到上一版本")}
            </Button>
          )}
        </div>

        {!managed && (
          <p className="text-xs text-muted-foreground">
            {uiText("一键更新依赖守护脚本重启程序。请通过")} <span className="font-mono">start.sh</span>
            {uiText("（Windows 为")}
            <span className="font-mono"> start.bat</span>
            {uiText("）启动 ARTEX；直接运行 artex 本体时，程序退出后不会被自动拉起。")}
          </p>
        )}
      </CardContent>
    </Card>
  );
}
