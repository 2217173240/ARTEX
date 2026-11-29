"use client";

import * as React from "react";

import {
  BotIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ClipboardListIcon,
  CopyIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldAlertIcon,
  XIcon,
} from "lucide-react";
import { toast } from "sonner";

import { TablePagination } from "@/components/table-pagination";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { approvalDecisionSource, approvalFilterError } from "@/lib/approval-history";
import {
  type ApprovalTimeoutSource,
  addDecidingId,
  approvalRemainingSeconds,
  isRowDeciding,
  removeDecidingId,
} from "@/lib/approval-queue";
import { isImeComposing } from "@/lib/chat-send-mode";
import { useI18n } from "@/lib/i18n";
import type {
  InterceptApprovalFilter,
  InterceptApprovalRow,
  InterceptAudit,
  InterceptDetail,
  InterceptPending,
  InterceptReviewInput,
} from "@/lib/types";
import { cn, copyText } from "@/lib/utils";

function fmtTime(value?: string) {
  if (!value) return "—";
  return new Date(value).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function originLabel(row: InterceptApprovalRow) {
  if (row.task_id) return row.task_id;
  if (row.conversation_id) return `对话 #${row.conversation_id}`;
  return "—";
}

function ApprovalOrigin({ row, detail = false }: { row: InterceptApprovalRow; detail?: boolean }) {
  const { t: uiText } = useI18n();
  const [locating, setLocating] = React.useState(false);
  const label = detail && row.task_id ? `任务 ${row.task_id}` : originLabel(row);
  const query = new URLSearchParams({ approval: String(row.id) });
  let href: string | undefined;
  if (row.conversation_id) {
    query.set("c", String(row.conversation_id));
    href = `/chat?${query}`;
  } else if (row.task_id) {
    query.set("id", row.task_id);
    href = `/function/tasks/detail?${query}`;
  }
  return href ? (
    <a
      href={href}
      className="text-primary underline-offset-4 hover:underline"
      aria-label={uiText("定位审批 #{v0} 的来源：{v1}", { v0: row.id, v1: label })}
      aria-busy={locating}
      onClick={async (e) => {
        e.stopPropagation();
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
        e.preventDefault();
        if (locating) return;
        setLocating(true);
        try {
          await api.interceptExecution(row.id, row.conversation_id ?? undefined);
          window.location.assign(href);
        } catch (error) {
          toast.error((error as Error).message || uiText("无法定位对应执行"));
          setLocating(false);
        }
      }}
    >
      {label}
    </a>
  ) : (
    <span>{label}</span>
  );
}

function StatusBadge({ status }: { status: string }) {
  const { t: uiText } = useI18n();
  const labels: Record<string, string> = {
    pending: uiText("待审批"),
    allowed: uiText("已允许"),
    denied: uiText("已拒绝"),
    timeout: uiText("已超时"),
  };
  let variant: "default" | "destructive" | "secondary" | "outline" = "outline";
  if (status === "allowed") variant = "default";
  if (status === "denied") variant = "destructive";
  if (status === "pending") variant = "secondary";
  return <Badge variant={variant}>{labels[status] ?? status}</Badge>;
}

function MatchCell({
  row,
  showReason = true,
  audit,
}: {
  row: InterceptApprovalRow;
  showReason?: boolean;
  audit?: InterceptAudit | null;
}) {
  const { t: uiText } = useI18n();
  const reason = row.reason?.replace(/^\[模型\]\s*/, "");
  const decisionSource = approvalDecisionSource(row, audit);
  let label: React.ReactNode = <Badge variant="outline">{uiText("来源未知")}</Badge>;
  if (decisionSource === "model")
    label = (
      <Badge variant="outline">
        <BotIcon />
        {uiText("模型判定")}
      </Badge>
    );
  else if (decisionSource === "manual") label = <Badge variant="outline">{uiText("人工判定")}</Badge>;
  else if (decisionSource === "rule")
    label = <span className="truncate">{row.rule_name || uiText("规则未记录或已删除")}</span>;
  return (
    <div className="flex min-w-0 flex-col gap-1">
      {label}
      {showReason ? (
        <p className="truncate text-muted-foreground text-xs" title={reason}>
          {reason || uiText("未记录理由")}
        </p>
      ) : null}
    </div>
  );
}

function CodeBlock({ label, text, truncated = false }: { label: string; text: string; truncated?: boolean }) {
  const { t: uiText } = useI18n();
  async function copy() {
    const ok = await copyText(text);
    if (ok) {
      toast.success(uiText("已复制"));
    } else {
      toast.error(uiText("复制失败，请手动选择内容复制"));
    }
  }
  return (
    <section className="flex min-w-0 flex-col gap-2" aria-label={label}>
      <div className="flex items-center justify-between gap-2">
        <h3 className="font-medium text-muted-foreground text-xs">{label}</h3>
        {text ? (
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label={uiText("复制{v0}", { v0: label })}
            onClick={() => void copy()}
          >
            <CopyIcon />
          </Button>
        ) : null}
      </div>
      <pre className="max-h-80 min-w-0 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-muted/60 p-3 font-mono text-xs leading-6 [overflow-wrap:anywhere]">
        {text || uiText("未记录")}
      </pre>
      {truncated ? <p className="text-muted-foreground text-xs">{uiText("内容已截断，以上为保存的片段。")}</p> : null}
    </section>
  );
}

const contextLabels: Record<string, string> = {
  user: "用户消息",
  assistant: "Agent 消息",
  text: "Agent 消息",
  tool_use: "工具请求",
  tool_result: "工具输出",
};

const actionLabels: Record<string, string> = { allow: "允许", ask: "转人工审批", deny: "拒绝" };
const executionLabels: Record<InterceptAudit["execution_status"], string> = {
  not_started: "尚未执行",
  not_executed: "未执行",
  awaiting_result: "已允许，等待执行结果",
  succeeded: "执行成功",
  failed: "执行失败",
  unknown: "执行结果未知",
};

function ModelReviewContext({ input }: { input: InterceptReviewInput }) {
  const { t: uiText } = useI18n();
  return (
    <section className="flex min-w-0 flex-col gap-4" aria-label={uiText("模型审查上下文")}>
      <div className="flex flex-col gap-2">
        <h3 className="font-medium text-sm">{uiText("模型审查上下文")}</h3>
        <p className="text-muted-foreground text-xs">
          {uiText("以下为本次实际发送给审查模型的输入快照。背景仅用于理解当前动作，裁决依据为审查策略。")}
          {input.version < 4 ? uiText("此记录使用旧版输入，保留当时实际发送的内容。") : null}
        </p>
      </div>
      <CodeBlock
        label={uiText("当前待审查调用")}
        text={JSON.stringify({ tool_name: input.tool_name, arguments: input.arguments }, null, 2)}
      />
      {input.version >= 2 ? (
        input.background ? (
          <div className="flex min-w-0 flex-col gap-2">
            <CodeBlock
              label={
                input.background.source === "user_message"
                  ? uiText("背景 · 用户消息")
                  : uiText("背景 · Worker 意图摘要（旧版）")
              }
              text={input.background.text}
              truncated={input.background.truncated}
            />
            <p className="text-muted-foreground text-xs">
              {input.background.source === "user_message"
                ? uiText("取自当前用户消息。")
                : uiText("这是旧版发送的 Worker 意图摘要；新版 Worker 审查不再发送此内容。")}
            </p>
          </div>
        ) : (
          <p className="text-muted-foreground text-xs">{uiText("本次审查未附带背景消息。")}</p>
        )
      ) : (
        <>
          {input.turn_input ? (
            <CodeBlock
              label={uiText("当前轮输入（旧版）")}
              text={input.turn_input}
              truncated={input.background_truncated}
            />
          ) : null}
          {input.task ? (
            <>
              <CodeBlock
                label={uiText("任务描述（旧版）")}
                text={input.task.description}
                truncated={input.task.truncated}
              />
              <CodeBlock label={uiText("任务目标（旧版）")} text={input.task.goal} truncated={input.task.truncated} />
              <CodeBlock
                label={uiText("任务操作约束（旧版）")}
                text={JSON.stringify(input.task.constraints, null, 2)}
              />
            </>
          ) : null}
          {input.worker_intent ? (
            <CodeBlock
              label={uiText("Worker 意图（旧版）")}
              text={input.worker_intent}
              truncated={input.background_truncated}
            />
          ) : null}
        </>
      )}
      {input.working_directory ? <CodeBlock label={uiText("工作目录")} text={input.working_directory} /> : null}
      {input.version >= 3 ? (
        <p className="text-muted-foreground text-xs">{uiText("本次审查未发送历史调用或执行结果。")}</p>
      ) : (
        <div className="flex min-w-0 flex-col gap-3">
          <h4 className="font-medium text-muted-foreground text-xs">{uiText("当时提供给模型的历史调用（旧版）")}</h4>
          {input.history?.length ? (
            input.history.map((entry) => (
              <div key={entry.tool_use_id} className="flex min-w-0 flex-col gap-2 rounded-lg border p-3">
                <p className="break-words font-medium text-xs">
                  {entry.tool} · {entry.status === "succeeded" ? uiText("成功") : uiText("失败（可能有部分副作用）")}
                </p>
                <CodeBlock label={uiText("历史调用参数")} text={entry.arguments_preview} truncated={entry.truncated} />
                <CodeBlock label={uiText("历史执行结果")} text={entry.result} truncated={entry.truncated} />
              </div>
            ))
          ) : (
            <p className="text-muted-foreground text-xs">{uiText("本次未提供可配对的历史工具执行记录。")}</p>
          )}
          {input.history_truncated ? (
            <p className="text-muted-foreground text-xs">{uiText("历史为有限窗口，部分内容已截断。")}</p>
          ) : null}
        </div>
      )}

      <Collapsible>
        <CollapsibleTrigger asChild>
          <Button variant="outline" size="sm" className="self-start">
            <ChevronDownIcon data-icon="inline-start" />
            {uiText("查看完整模型审查输入 JSON")}
          </Button>
        </CollapsibleTrigger>
        <CollapsibleContent className="pt-3">
          <CodeBlock label={uiText("模型审查输入")} text={JSON.stringify(input, null, 2)} />
        </CollapsibleContent>
      </Collapsible>
    </section>
  );
}

type Decide = (id: number, decision: "allowed" | "denied") => Promise<void>;

function DecisionActions({ row, busy, decide }: { row: InterceptApprovalRow; busy: boolean; decide: Decide }) {
  const { t: uiText } = useI18n();
  if (row.status !== "pending") return null;
  return (
    <div className="flex flex-wrap gap-2">
      <Button size="sm" disabled={busy} onClick={() => void decide(row.id, "allowed")}>
        <CheckIcon data-icon="inline-start" />
        {uiText("允许")}
      </Button>
      <Button size="sm" variant="destructive" disabled={busy} onClick={() => void decide(row.id, "denied")}>
        <XIcon data-icon="inline-start" />
        {uiText("拒绝")}
      </Button>
    </div>
  );
}

export function ApprovalDetail({
  row,
  busy,
  decide,
  revision,
  readOnly = false,
  defaultExpanded = false,
  onResolved,
}: {
  row: InterceptApprovalRow;
  busy: boolean;
  decide: Decide;
  revision: number;
  readOnly?: boolean;
  defaultExpanded?: boolean;
  onResolved?: (status: "allowed" | "denied" | "timeout") => void;
}) {
  const { t: uiText } = useI18n();
  const [detail, setDetail] = React.useState<InterceptDetail | null>(null);
  const [error, setError] = React.useState("");
  const [retry, setRetry] = React.useState(0);
  const [more, setMore] = React.useState(defaultExpanded);

  // biome-ignore lint/correctness/useExhaustiveDependencies: Status, refresh and retry invalidate details without closing the panel.
  React.useEffect(() => {
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function load() {
      try {
        const next = await api.interceptDetail(row.id);
        if (cancelled) return;
        setDetail(next);
        setError("");
        if (next.status !== "pending") onResolved?.(next.status);
        if (next.status === "pending" || next.audit?.execution_status === "awaiting_result")
          timer = setTimeout(() => void load(), 5000);
      } catch (e) {
        if (!cancelled) setError((e as Error).message || uiText("详情加载失败"));
      }
    }
    void load();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [row.id, row.status, revision, retry, onResolved]);

  // Row updates are authoritative until the lazy detail has caught up.
  const current = detail?.status === row.status ? detail : row;
  const audit = detail?.audit;
  let execution = audit ? executionLabels[audit.execution_status] : uiText("未记录");
  if (row.status === "pending") execution = uiText("尚未执行");
  if (audit && audit.correlation !== "exact" && audit.effective_action === "allow")
    execution = uiText("未关联执行结果");
  const command = typeof row.tool_input?.command === "string" ? row.tool_input.command : undefined;
  // The final manual source does not establish who made the initial review.
  let initialLabel = uiText("初判");
  if (audit?.initial_reason.startsWith("[模型]") || audit?.model_input || audit?.profile_id)
    initialLabel = uiText("模型初判");
  else if (audit?.rule_name || row.rule_id) initialLabel = uiText("规则初判");
  if (audit?.model_fallback) initialLabel = uiText("模型异常回退");

  return (
    <div className="flex min-w-0 flex-col gap-4 p-3 sm:p-5">
      <div className="grid min-w-0 gap-5 rounded-xl border bg-muted/20 p-4 lg:grid-cols-2">
        <div className="flex min-w-0 flex-col gap-3">
          <CodeBlock
            label={`${current.agent_name || current.conv_agent_key || "Agent"} · 工具请求`}
            text={JSON.stringify(row.tool_input ?? {}, null, 2)}
          />
          {command ? (
            <Collapsible>
              <CollapsibleTrigger asChild>
                <Button variant="ghost" size="sm">
                  <ChevronDownIcon data-icon="inline-start" />
                  {uiText("查看命令内容")}
                </Button>
              </CollapsibleTrigger>
              <CollapsibleContent className="pt-2">
                <CodeBlock label={uiText("命令内容")} text={command} />
              </CollapsibleContent>
            </Collapsible>
          ) : null}
          <p className="text-muted-foreground text-xs">
            {uiText("执行结果：")}
            <span className="text-foreground">{detail ? execution : uiText("加载中…")}</span>
          </p>
        </div>
        <div className="flex min-w-0 flex-col gap-4 lg:border-l lg:pl-5">
          <h3 className="font-medium text-muted-foreground text-xs">
            {current.status === "pending" ? uiText("审查状态") : uiText("审批裁决")}
          </h3>
          <div className="flex flex-wrap items-center gap-2">
            <StatusBadge status={current.status} />
            <MatchCell row={current} showReason={false} audit={audit} />
          </div>
          <p className="whitespace-pre-wrap break-words text-sm leading-7 [overflow-wrap:anywhere]">
            {current.reason?.replace(/^\[模型\]\s*/, "") || uiText("未记录审批理由")}
          </p>
          {audit?.decision_reason ? <p className="text-sm">{audit.decision_reason}</p> : null}
          {audit?.effective_action ? (
            <p className="text-sm">
              {uiText("最终动作：")}
              {actionLabels[audit.effective_action]}
            </p>
          ) : null}
          <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2 text-xs">
            <dt className="text-muted-foreground">{uiText("来源")}</dt>
            <dd className="break-words">
              <ApprovalOrigin row={current} detail />
            </dd>
            <dt className="text-muted-foreground">{uiText("申请时间")}</dt>
            <dd>{fmtTime(row.created_at)}</dd>
            <dt className="text-muted-foreground">{uiText("决定时间")}</dt>
            <dd>{fmtTime(current.decided_at)}</dd>
            {audit?.rule_name ? (
              <>
                <dt className="text-muted-foreground">{uiText("规则快照")}</dt>
                <dd>{audit.rule_name}</dd>
              </>
            ) : null}
            {audit?.profile_id ? (
              <>
                <dt className="text-muted-foreground">{uiText("审批模型配置")}</dt>
                <dd>#{audit.profile_id}</dd>
              </>
            ) : null}
          </dl>
          {!readOnly ? <DecisionActions row={current} busy={busy} decide={decide} /> : null}
        </div>
      </div>
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>
            <div className="flex flex-wrap items-center gap-2">
              <span>
                {uiText("详情加载失败：")}
                {error}
              </span>
              <Button variant="outline" size="sm" onClick={() => setRetry((v) => v + 1)}>
                {uiText("重试详情")}
              </Button>
            </div>
          </AlertDescription>
        </Alert>
      ) : null}
      {!detail && !error ? <Skeleton className="h-8 w-60" /> : null}
      {detail && !audit ? (
        <Alert>
          <AlertDescription>
            {uiText("此记录未保存审批详情快照，无法还原当时的上下文、模型初判和执行输出。")}
          </AlertDescription>
        </Alert>
      ) : null}
      {audit ? (
        <Collapsible open={more} onOpenChange={setMore}>
          <CollapsibleTrigger asChild>
            <Button variant="ghost" size="sm">
              <ChevronDownIcon data-icon="inline-start" className={cn(more && "rotate-180")} />
              {more ? uiText("收起上下文") : uiText("查看上下文与执行结果")}
            </Button>
          </CollapsibleTrigger>
          <CollapsibleContent className="pt-4">
            <div className="flex min-w-0 flex-col gap-5">
              {audit.model_input ? (
                <ModelReviewContext input={audit.model_input} />
              ) : (
                <Alert>
                  <AlertDescription>
                    {audit.model_input_digest
                      ? uiText(
                          "此历史记录仅保存审查输入指纹，未保存输入原文，无法还原当时发给模型的上下文。这不代表审查时没有上下文；新产生的模型裁决会保留输入快照。",
                        )
                      : uiText("此记录没有保存模型审查输入，可能由规则直接裁决、模型调用前发生异常或产生于旧版本。")}
                  </AlertDescription>
                </Alert>
              )}
              {audit.user_message || audit.context?.length ? (
                <Collapsible>
                  <CollapsibleTrigger asChild>
                    <Button variant="ghost" size="sm">
                      <ChevronDownIcon data-icon="inline-start" />
                      {audit.model_input && audit.model_input.version >= 3
                        ? uiText("查看会话审计片段（未发送模型）")
                        : uiText("查看会话审计片段")}
                    </Button>
                  </CollapsibleTrigger>
                  <CollapsibleContent className="pt-3">
                    <div className="flex min-w-0 flex-col gap-3">
                      {audit.user_message ? (
                        <CodeBlock
                          label={uiText("会话当前轮输入（审计片段）")}
                          text={audit.user_message}
                          truncated={audit.user_truncated}
                        />
                      ) : null}
                      <section className="flex min-w-0 flex-col gap-3">
                        <h3 className="font-medium text-muted-foreground text-xs">{uiText("可见会话上下文")}</h3>
                        <p className="text-muted-foreground text-xs">
                          {uiText("保存于")} {fmtTime(audit.captured_at)}{" "}
                          {uiText("的会话记录片段。模型实际使用的内容以“模型审查输入”为准。")}
                        </p>
                        {audit.context_truncated ? (
                          <p className="text-muted-foreground text-xs">
                            {uiText("仅保存最近的上下文，部分内容已截断。")}
                          </p>
                        ) : null}
                        {audit.context?.length ? (
                          audit.context.map((entry, index) => (
                            <CodeBlock
                              key={`${entry.kind}-${entry.tool_use_id || index}`}
                              label={`${contextLabels[entry.kind] ?? entry.kind}${entry.tool ? ` · ${entry.tool}` : ""}${entry.is_error ? uiText(" · 异常") : ""}`}
                              text={entry.text}
                              truncated={entry.truncated}
                            />
                          ))
                        ) : (
                          <p className="text-muted-foreground text-sm">{uiText("未记录可关联的上下文")}</p>
                        )}
                      </section>
                    </div>
                  </CollapsibleContent>
                </Collapsible>
              ) : null}
              <CodeBlock
                label={`${initialLabel}：${actionLabels[audit.initial_action] ?? audit.initial_action}`}
                text={audit.initial_reason.replace(/^\[模型\]\s*/, "")}
              />
              <CodeBlock
                label={uiText("执行输出")}
                text={
                  audit.output ??
                  (audit.execution_status === "not_executed" ? uiText("工具未执行。") : uiText("尚无执行输出"))
                }
                truncated={audit.output_truncated}
              />
              {audit.correlation !== "exact" ? (
                <Alert>
                  <AlertDescription>
                    {audit.correlation === "ambiguous"
                      ? uiText("存在相同参数的并发调用，无法唯一关联工具调用；本记录不展示推测的执行结果。")
                      : uiText("未记录可唯一关联的工具调用 ID。")}
                  </AlertDescription>
                </Alert>
              ) : null}
              <dl className="grid gap-2 text-muted-foreground text-xs [overflow-wrap:anywhere]">
                <div>
                  {uiText("工具调用 ID：")}
                  {audit.tool_use_id || uiText("未记录")}
                </div>
                <div>
                  {uiText("参数摘要 SHA-256：")}
                  {audit.input_digest}
                </div>
                <div>
                  {uiText("审查配置指纹 SHA-256：")}
                  {audit.config_digest || uiText("未记录")}
                </div>
                {audit.model_input_digest ? (
                  <div>
                    {uiText("模型审查输入 SHA-256：")}
                    {audit.model_input_digest}
                  </div>
                ) : null}
                {audit.execution_ended_at ? (
                  <div>
                    {uiText("结果记录时间：")}
                    {fmtTime(audit.execution_ended_at)}
                  </div>
                ) : null}
              </dl>
            </div>
          </CollapsibleContent>
        </Collapsible>
      ) : null}
    </div>
  );
}

type ApprovalQueueRow = InterceptApprovalRow & ApprovalTimeoutSource;

// Hidden cells do not occupy table columns. Keep the detail span in sync so
// expansion cannot create empty columns and leave a gap in the selected row.
const approvalBreakpoints = ["(min-width: 40rem)", "(min-width: 48rem)", "(min-width: 64rem)", "(min-width: 80rem)"];
function subscribeColumns(onChange: () => void) {
  const queries = approvalBreakpoints.map((query) => window.matchMedia(query));
  for (const query of queries) query.addEventListener("change", onChange);
  return () => {
    for (const query of queries) query.removeEventListener("change", onChange);
  };
}
function visibleColumnsDefault() {
  const matches = approvalBreakpoints.map((query) => window.matchMedia(query).matches);
  return 3 + Number(matches[0]) + Number(matches[1]) + 2 * Number(matches[2]) + 2 * Number(matches[3]);
}
function visibleColumnsWithActions() {
  return visibleColumnsDefault() + 1;
}
function serverColumnsDefault() {
  return 9;
}
function serverColumnsWithActions() {
  return 10;
}

function ApprovalTable({
  rows,
  decidingIds,
  decide,
  revision,
  label,
  showQuickActions = false,
  nowMs,
  readOnly = false,
}: {
  rows: ApprovalQueueRow[];
  decidingIds: ReadonlySet<number>;
  decide: Decide;
  revision: number;
  label: string;
  showQuickActions?: boolean;
  nowMs?: number;
  readOnly?: boolean;
}) {
  const { t: uiText } = useI18n();
  const [expanded, setExpanded] = React.useState<Set<number>>(() => new Set());
  const columns = React.useSyncExternalStore(
    subscribeColumns,
    showQuickActions ? visibleColumnsWithActions : visibleColumnsDefault,
    showQuickActions ? serverColumnsWithActions : serverColumnsDefault,
  );
  const prefix = React.useId();
  function toggle(id: number) {
    setExpanded((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }
  return (
    <Table className="table-fixed" aria-label={label}>
      <TableHeader>
        <TableRow>
          <TableHead className="w-10">
            <span className="sr-only">{uiText("展开详情")}</span>
          </TableHead>
          <TableHead className="hidden w-14 sm:table-cell">#</TableHead>
          <TableHead className="w-28">{uiText("工具")}</TableHead>
          <TableHead className="hidden md:table-cell">{uiText("来源")}</TableHead>
          <TableHead className="hidden lg:table-cell">{uiText("匹配规则")}</TableHead>
          <TableHead className="hidden xl:table-cell">{uiText("参数")}</TableHead>
          <TableHead className={showQuickActions ? "w-28" : "w-24"}>{uiText("状态")}</TableHead>
          <TableHead className="hidden w-36 lg:table-cell">{uiText("申请时间")}</TableHead>
          <TableHead className="hidden w-36 xl:table-cell">{uiText("决定时间")}</TableHead>
          {showQuickActions ? <TableHead className="w-36">{uiText("操作")}</TableHead> : null}
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((row) => {
          const open = expanded.has(row.id);
          const panelID = `${prefix}-${row.id}`;
          const rowBusy = isRowDeciding(decidingIds, row.id);
          const remainingSeconds =
            row.status === "pending" && nowMs !== undefined ? approvalRemainingSeconds(row, nowMs) : null;
          return (
            <React.Fragment key={row.id}>
              <TableRow
                data-state={open ? "selected" : undefined}
                className="cursor-pointer"
                onClick={() => toggle(row.id)}
              >
                <TableCell>
                  <Button
                    variant="ghost"
                    size="icon-sm"
                    aria-label={uiText("{v0}审批 #{v1}", { v0: open ? uiText("收起") : uiText("展开"), v1: row.id })}
                    aria-expanded={open}
                    aria-controls={open ? panelID : undefined}
                    onClick={(e) => {
                      e.stopPropagation();
                      toggle(row.id);
                    }}
                  >
                    {open ? <ChevronDownIcon /> : <ChevronRightIcon />}
                  </Button>
                </TableCell>
                <TableCell className="hidden text-muted-foreground sm:table-cell">{row.id}</TableCell>
                <TableCell>
                  <code className="block truncate text-xs">{row.tool_name}</code>
                </TableCell>
                <TableCell className="hidden md:table-cell">
                  <div className="flex flex-col gap-1">
                    <span className="truncate" title={originLabel(row)}>
                      <ApprovalOrigin row={row} />
                    </span>
                    <span className="truncate text-muted-foreground text-xs">
                      {row.agent_name || row.conv_agent_key}
                    </span>
                  </div>
                </TableCell>
                <TableCell className="hidden lg:table-cell">
                  <MatchCell row={row} />
                </TableCell>
                <TableCell className="hidden xl:table-cell">
                  <code className="block truncate text-muted-foreground text-xs">{JSON.stringify(row.tool_input)}</code>
                </TableCell>
                <TableCell>
                  <div className="flex flex-wrap items-center gap-1.5">
                    <StatusBadge status={row.status} />
                    {remainingSeconds !== null ? (
                      <Badge
                        variant={remainingSeconds <= 10 ? "destructive" : "outline"}
                        className="font-mono text-xs tabular-nums"
                        aria-label={uiText("剩余 {v0} 秒", { v0: remainingSeconds })}
                      >
                        {remainingSeconds}s
                      </Badge>
                    ) : null}
                  </div>
                </TableCell>
                <TableCell className="hidden text-muted-foreground text-xs lg:table-cell">
                  {fmtTime(row.created_at)}
                </TableCell>
                <TableCell className="hidden text-muted-foreground text-xs xl:table-cell">
                  {fmtTime(row.decided_at)}
                </TableCell>
                {showQuickActions ? (
                  <TableCell>
                    {row.status === "pending" ? (
                      <div className="flex items-center gap-1.5">
                        <Button
                          size="xs"
                          disabled={rowBusy || readOnly}
                          aria-label={uiText("允许审批 #{v0}", { v0: row.id })}
                          onClick={(e) => {
                            e.stopPropagation();
                            void decide(row.id, "allowed");
                          }}
                        >
                          <CheckIcon data-icon="inline-start" />
                          {uiText("允许")}
                        </Button>
                        <Button
                          size="xs"
                          variant="destructive"
                          disabled={rowBusy || readOnly}
                          aria-label={uiText("拒绝审批 #{v0}", { v0: row.id })}
                          onClick={(e) => {
                            e.stopPropagation();
                            void decide(row.id, "denied");
                          }}
                        >
                          <XIcon data-icon="inline-start" />
                          {uiText("拒绝")}
                        </Button>
                      </div>
                    ) : null}
                  </TableCell>
                ) : null}
              </TableRow>
              {open ? (
                <TableRow className="hover:bg-transparent has-aria-expanded:bg-transparent">
                  <TableCell colSpan={columns} className="whitespace-normal p-0">
                    <section id={panelID} aria-label={uiText("审批详情 #{v0}", { v0: row.id })}>
                      <ApprovalDetail
                        row={row}
                        busy={rowBusy}
                        decide={decide}
                        revision={revision}
                        readOnly={readOnly}
                      />
                    </section>
                  </TableCell>
                </TableRow>
              ) : null}
            </React.Fragment>
          );
        })}
      </TableBody>
    </Table>
  );
}

export function ApprovalRecords({ taskId, readOnly = false }: { taskId?: string; readOnly?: boolean }) {
  const { t: uiText } = useI18n();
  const [rows, setRows] = React.useState<InterceptApprovalRow[]>([]);
  const [pendingRows, setPendingRows] = React.useState<InterceptPending[]>([]);
  const [page, setPage] = React.useState(1);
  const [pageSize, setPageSize] = React.useState(20);
  const [total, setTotal] = React.useState(0);
  const [filter, setFilter] = React.useState<InterceptApprovalFilter>({});
  const [searchText, setSearchText] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [refreshing, setRefreshing] = React.useState(false);
  const [error, setError] = React.useState("");
  const [pendingError, setPendingError] = React.useState("");
  const [decidingIds, setDecidingIds] = React.useState<Set<number>>(new Set());
  const [nowMs, setNowMs] = React.useState(Date.now());
  const [revision, setRevision] = React.useState(0);
  const request = React.useRef(0);
  const decidingIdsRef = React.useRef<Set<number>>(new Set());
  const decisionRefreshTimer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  const filterID = React.useId();
  const filtered = Boolean(
    filter.status || filter.decision_source || searchText.trim() || filter.created_from || filter.created_to,
  );
  const searchError = approvalFilterError({ q: searchText });
  const dateError = approvalFilterError({ created_from: filter.created_from, created_to: filter.created_to });
  const filterError = searchError || dateError;
  const searchPending = searchText.trim() !== (filter.q ?? "");
  const historyReady = !filterError && !searchPending;

  // A task can stay mounted while the user switches between task details.
  // Reset the cursor so the new scope always starts at its newest records.
  // biome-ignore lint/correctness/useExhaustiveDependencies: taskId intentionally resets pagination when scope changes.
  React.useEffect(() => {
    request.current++;
    setPage(1);
    setRows([]);
    setTotal(0);
    setError("");
    setLoading(true);
  }, [taskId]);

  const load = React.useCallback(
    async (manual = false) => {
      const id = ++request.current;
      if (manual) setRefreshing(true);
      try {
        // The approval queue is independent of the current history page and its
        // filter. Older requests must remain actionable even when newer decisions
        // fill the page or a filter would hide them.
        const historyRequest = async () => {
          if (!historyReady) return null;
          return taskId
            ? api.interceptTaskPage(taskId, page, pageSize, filter)
            : api.interceptHistoryPage(page, pageSize, filter);
        };
        const [history, pending] = await Promise.allSettled([historyRequest(), api.interceptPending()]);
        if (id !== request.current) return;
        if (history.status === "fulfilled") {
          if (history.value) {
            setRows(history.value.items);
            setTotal(history.value.total);
            setError("");
          }
        } else {
          setError((history.reason as Error).message || uiText("加载失败"));
        }
        if (pending.status === "fulfilled") {
          setPendingRows(pending.value);
          setPendingError("");
        } else {
          setPendingError((pending.reason as Error).message || uiText("加载失败"));
        }
        if (manual) setRevision((v) => v + 1);
      } catch (e) {
        if (id === request.current) setError((e as Error).message || uiText("加载失败"));
      } finally {
        if (id === request.current) {
          setLoading(!filterError && searchPending);
          setRefreshing(false);
        }
      }
    },
    [taskId, page, pageSize, filter, historyReady, filterError, searchPending, uiText],
  );
  const latestLoad = React.useRef(load);
  latestLoad.current = load;

  React.useEffect(() => {
    void load();
    const timer = setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      void load();
    }, 5000);
    const onVisibilityChange = () => {
      if (typeof document !== "undefined" && !document.hidden) {
        void load();
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVisibilityChange);
    }
    return () => {
      request.current++;
      clearInterval(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVisibilityChange);
      }
    };
  }, [load]);

  const changePageSize = (next: number) => {
    setPageSize(next);
    setPage(1);
  };

  const changeFilter = React.useCallback((next: InterceptApprovalFilter) => {
    // An in-flight response for the old filter must not repopulate the table.
    request.current++;
    setFilter(next);
    setPage(1);
    setRows([]);
    setTotal(0);
    setError("");
    setLoading(true);
  }, []);

  const changeSearch = (value: string) => {
    setSearchText(value);
    if (value.trim() === (filter.q ?? "") && !filterError) return;
    request.current++;
    setPage(1);
    setRows([]);
    setTotal(0);
    setError("");
    setLoading(!approvalFilterError({ ...filter, q: value }));
  };

  const submitSearch = () => {
    if (approvalFilterError({ ...filter, q: searchText })) return;
    changeFilter({ ...filter, q: searchText.trim() || undefined });
  };

  React.useEffect(() => {
    if (!searchPending || approvalFilterError({ q: searchText })) return;
    const timer = setTimeout(() => {
      request.current++;
      setFilter((previous) => ({ ...previous, q: searchText.trim() || undefined }));
      setPage(1);
      setRows([]);
      setTotal(0);
      setError("");
      setLoading(true);
    }, 300);
    return () => clearTimeout(timer);
  }, [searchText, searchPending]);

  React.useEffect(() => {
    return () => {
      if (decisionRefreshTimer.current !== null) {
        clearTimeout(decisionRefreshTimer.current);
        decisionRefreshTimer.current = null;
      }
    };
  }, []);

  const scheduleDecisionRefresh = React.useCallback(() => {
    if (decisionRefreshTimer.current !== null) {
      clearTimeout(decisionRefreshTimer.current);
    }
    decisionRefreshTimer.current = setTimeout(() => {
      decisionRefreshTimer.current = null;
      void latestLoad.current(true);
    }, 150);
  }, []);

  const decide: Decide = async (id, decision) => {
    if (decidingIdsRef.current.has(id)) return;
    decidingIdsRef.current = addDecidingId(decidingIdsRef.current, id);
    setDecidingIds((prev) => addDecidingId(prev, id));
    try {
      await api.interceptDecide(id, decision);
      // Invalidate a list request started before this decision.
      request.current++;
      // Optimistically drop the decided item from the independent pending queue
      // for instant feedback; the coalesced re-fetch below reconciles with server truth.
      setRows((prev) =>
        prev.map((row) =>
          row.id === id
            ? { ...row, status: decision, decision_source: "manual", decided_at: new Date().toISOString() }
            : row,
        ),
      );
      setPendingRows((prev) => prev.filter((row) => row.id !== id));
      setRevision((v) => v + 1);
      toast.success(decision === "allowed" ? uiText("已允许执行") : uiText("已拒绝执行"));
      // Coalesce rapid decisions into one background reconciliation fetch.
      scheduleDecisionRefresh();
    } catch (e) {
      toast.error((e as Error).message);
      scheduleDecisionRefresh();
    } finally {
      decidingIdsRef.current = removeDecidingId(decidingIdsRef.current, id);
      setDecidingIds((prev) => removeDecidingId(prev, id));
    }
  };

  const historyById = new Map(rows.map((row) => [row.id, row]));
  const pending: ApprovalQueueRow[] = pendingRows
    .filter((row) => !taskId || row.task_id === taskId)
    .map((row) => ({
      conv_title: "",
      conv_agent_key: "",
      rule_name: row.rule_id ? `规则 #${row.rule_id}` : "",
      ...historyById.get(row.id),
      ...row,
    }));
  const hasCountdownPending = pending.some((row) => approvalRemainingSeconds(row, Date.now()) !== null);
  React.useEffect(() => {
    if (!hasCountdownPending) return;
    setNowMs(Date.now());
    const timer = setInterval(() => {
      if (typeof document !== "undefined" && document.hidden) return;
      setNowMs(Date.now());
    }, 1000);
    return () => clearInterval(timer);
  }, [hasCountdownPending]);
  const title = taskId ? uiText("拦截审批") : uiText("审批记录");
  return (
    <div className="flex min-w-0 flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <ClipboardListIcon className="size-5 text-muted-foreground" />
          <h1 className="font-semibold text-xl">{title}</h1>
          {pending.length ? (
            <Badge variant="secondary">
              {pending.length} {uiText("待审批")}
            </Badge>
          ) : null}
        </div>
        <Button variant="outline" size="sm" onClick={() => void load(true)} disabled={loading || refreshing}>
          <RefreshCwIcon data-icon="inline-start" className={cn(refreshing && "animate-spin")} />
          {uiText("刷新")}
        </Button>
      </div>
      <p className="text-muted-foreground text-sm">
        {uiText("展开记录查看工具请求和审批裁决，以及当时的上下文与执行结果。")}{" "}
        {uiText("输入 #编号 可精确定位审批。日期按 UTC 自然日筛选，包含起止日。")}
      </p>
      <FieldGroup className="flex-row flex-wrap items-end gap-3" aria-label={uiText("审批记录筛选")}>
        <Field className="w-full sm:min-w-72 sm:flex-1">
          <FieldLabel htmlFor={`${filterID}-search`}>{uiText("搜索审批内容")}</FieldLabel>
          <div className="flex gap-2">
            <div className="relative min-w-0 flex-1">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                id={`${filterID}-search`}
                type="search"
                className="pl-8"
                value={searchText}
                aria-invalid={Boolean(searchError)}
                aria-describedby={searchError ? `${filterID}-error` : undefined}
                placeholder={uiText("#编号、标题、URL、命令或审计内容")}
                onChange={(event) => changeSearch(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" && !isImeComposing(event)) {
                    event.preventDefault();
                    submitSearch();
                  }
                }}
              />
            </div>
            <Button type="button" variant="outline" onClick={submitSearch} disabled={Boolean(filterError)}>
              {uiText("搜索")}
            </Button>
          </div>
        </Field>
        <Field className="w-full sm:w-44">
          <FieldLabel htmlFor={`${filterID}-from`}>{uiText("申请日期从（UTC）")}</FieldLabel>
          <Input
            id={`${filterID}-from`}
            type="date"
            value={filter.created_from ?? ""}
            aria-invalid={Boolean(dateError)}
            aria-describedby={dateError ? `${filterID}-error` : undefined}
            onChange={(event) => changeFilter({ ...filter, created_from: event.target.value || undefined })}
          />
        </Field>
        <Field className="w-full sm:w-44">
          <FieldLabel htmlFor={`${filterID}-to`}>{uiText("申请日期至（UTC）")}</FieldLabel>
          <Input
            id={`${filterID}-to`}
            type="date"
            value={filter.created_to ?? ""}
            aria-invalid={Boolean(dateError)}
            aria-describedby={dateError ? `${filterID}-error` : undefined}
            onChange={(event) => changeFilter({ ...filter, created_to: event.target.value || undefined })}
          />
        </Field>
        <Field className="w-full sm:w-40">
          <FieldLabel htmlFor={`${filterID}-status`}>{uiText("审批状态")}</FieldLabel>
          <Select
            value={filter.status ?? "all"}
            onValueChange={(value) =>
              changeFilter({
                ...filter,
                status: value === "all" ? undefined : (value as InterceptApprovalFilter["status"]),
              })
            }
          >
            <SelectTrigger id={`${filterID}-status`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">{uiText("全部状态")}</SelectItem>
                <SelectItem value="denied">{uiText("已拒绝")}</SelectItem>
                <SelectItem value="pending">{uiText("待审批")}</SelectItem>
                <SelectItem value="allowed">{uiText("已允许")}</SelectItem>
                <SelectItem value="timeout">{uiText("已超时")}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        <Field className="w-full sm:w-40">
          <FieldLabel htmlFor={`${filterID}-source`}>{uiText("判定来源")}</FieldLabel>
          <Select
            value={filter.decision_source ?? "all"}
            onValueChange={(value) =>
              changeFilter({
                ...filter,
                decision_source: value === "all" ? undefined : (value as InterceptApprovalFilter["decision_source"]),
              })
            }
          >
            <SelectTrigger id={`${filterID}-source`}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">{uiText("全部来源")}</SelectItem>
                <SelectItem value="model">{uiText("模型判定")}</SelectItem>
                <SelectItem value="rule">{uiText("规则判定")}</SelectItem>
                <SelectItem value="manual">{uiText("人工判定")}</SelectItem>
                <SelectItem value="unknown">{uiText("来源未知")}</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
        </Field>
        {filtered ? (
          <Button
            variant="ghost"
            size="sm"
            onClick={() => {
              setSearchText("");
              changeFilter({});
            }}
          >
            {uiText("清除筛选")}
          </Button>
        ) : null}
      </FieldGroup>
      {filterError ? (
        <Alert variant="destructive" id={`${filterID}-error`} role="alert">
          <AlertDescription>{uiText(filterError)}</AlertDescription>
        </Alert>
      ) : null}
      {error ? (
        <Alert variant="destructive">
          <AlertDescription>
            {uiText("记录加载失败：")}
            {error}
            {uiText("。请点击刷新重试。")}
          </AlertDescription>
        </Alert>
      ) : null}
      {pendingError ? (
        <Alert variant="destructive">
          <AlertDescription>
            {uiText("待审批加载失败：")}
            {pendingError}
            {uiText("。请点击刷新重试。")}
          </AlertDescription>
        </Alert>
      ) : null}
      {pending.length ? (
        <section className="overflow-hidden rounded-xl border">
          <div className="flex items-center gap-2 border-b bg-muted/40 px-4 py-3 font-medium text-sm">
            <ShieldAlertIcon className="size-4" />
            {uiText("待处理（")}
            {pending.length}）
            <span className="text-muted-foreground text-xs">{uiText("可直接允许/拒绝，或展开查看详情")}</span>
          </div>
          <ApprovalTable
            rows={pending}
            decidingIds={decidingIds}
            decide={decide}
            revision={revision}
            label={uiText("待处理审批")}
            showQuickActions
            nowMs={nowMs}
            readOnly={readOnly}
          />
        </section>
      ) : null}
      <section className="overflow-hidden rounded-xl border">
        <div className="border-b px-4 py-3 font-medium text-sm">
          {filtered ? uiText("筛选结果") : uiText("全部记录")}（{total}）
        </div>
        {loading ? (
          <div className="flex flex-col gap-3 p-4">
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
            <Skeleton className="h-10 w-full" />
          </div>
        ) : null}
        {!loading && !rows.length && !error && !filterError ? (
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <ClipboardListIcon />
              </EmptyMedia>
              <EmptyTitle>{filtered ? uiText("没有符合筛选条件的审批记录") : uiText("暂无审批记录")}</EmptyTitle>
              <EmptyDescription>
                {filtered
                  ? uiText("请调整搜索、日期、审批状态或判定来源，或清除筛选查看全部记录。")
                  : uiText("规则或模型作出审批决定后，记录将显示在这里。")}
              </EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : null}
        {rows.length ? (
          <ApprovalTable
            rows={rows}
            decidingIds={decidingIds}
            decide={decide}
            revision={revision}
            label={uiText("审批记录列表")}
            readOnly={readOnly}
          />
        ) : null}
        {!loading && !error && historyReady ? (
          <TablePagination
            page={page}
            pageSize={pageSize}
            total={total}
            onPageChange={setPage}
            onPageSizeChange={changePageSize}
            pageSizeOptions={[10, 20, 50]}
          />
        ) : null}
      </section>
    </div>
  );
}
