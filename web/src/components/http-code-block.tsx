"use client";

import * as React from "react";

import { CheckIcon, CopyIcon, WrapTextIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { statusTone } from "@/lib/format";
import { packetLines, selectedPacketText } from "@/lib/http-packet-selection";
import { useI18n } from "@/lib/i18n";
import { cn, copyText } from "@/lib/utils";

function StartLine({ line }: { line: string }) {
  const response = /^(HTTP\/\S+)(\s+)(\d{3})(.*)$/.exec(line);
  if (response) {
    return (
      <>
        <span className="text-muted-foreground">{response[1]}</span>
        {response[2]}
        <span className={statusTone(Number(response[3]))}>{response[3]}</span>
        {response[4]}
      </>
    );
  }

  const request = /^([A-Z]+)(\s+)(\S+)(\s+)(HTTP\/\S+)$/.exec(line);
  if (request) {
    return (
      <>
        <span className="font-semibold text-primary">{request[1]}</span>
        {request[2]}
        <span className="text-chart-2">{request[3]}</span>
        {request[4]}
        <span className="text-muted-foreground">{request[5]}</span>
      </>
    );
  }

  return line;
}

function HeaderLine({ line }: { line: string }) {
  const separator = line.indexOf(":");
  if (separator <= 0) return line;
  return (
    <>
      <span className="text-primary">{line.slice(0, separator)}</span>
      <span className="text-muted-foreground">:</span>
      <span className="text-chart-2">{line.slice(separator + 1)}</span>
    </>
  );
}

function JsonBody({ body }: { body: string }) {
  const parts: React.ReactNode[] = [];
  const tokens = /("(?:\\.|[^"\\])*")(\s*:)?|\b(true|false|null)\b|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/g;
  let cursor = 0;
  for (const match of body.matchAll(tokens)) {
    const index = match.index ?? 0;
    if (index > cursor) parts.push(body.slice(cursor, index));
    let className = "text-chart-4";
    if (match[1]) className = match[2] ? "text-primary" : "text-chart-2";
    else if (match[3]) className = "text-chart-3";
    parts.push(
      <span key={`${index}-${match[0].length}`} className={className}>
        {match[0]}
      </span>,
    );
    cursor = index + match[0].length;
  }
  if (cursor < body.length) parts.push(body.slice(cursor));
  return parts;
}

function MarkupBody({ body }: { body: string }) {
  const parts: React.ReactNode[] = [];
  const tags = /<\/?[A-Za-z][^>]*>|<!--[\s\S]*?-->/g;
  let cursor = 0;
  for (const match of body.matchAll(tags)) {
    const index = match.index ?? 0;
    if (index > cursor) parts.push(body.slice(cursor, index));
    parts.push(
      <span key={`${index}-${match[0].length}`} className="text-primary">
        {match[0]}
      </span>,
    );
    cursor = index + match[0].length;
  }
  if (cursor < body.length) parts.push(body.slice(cursor));
  return parts;
}

type BodyFormat = "json" | "markup" | "plain";

function detectBodyFormatFromLines(lines: ReadonlyArray<{ text: string }>, startIndex: number): BodyFormat {
  for (let i = startIndex; i < lines.length; i++) {
    const text = lines[i].text;
    for (let j = 0; j < text.length; j++) {
      const ch = text.charCodeAt(j);
      // Skip whitespace (space, tab, CR, LF, etc.) without joining/copying the body.
      if (ch <= 32) continue;
      if (ch === 123 /* { */ || ch === 91 /* [ */) return "json";
      if (ch === 60 /* < */) return "markup";
      return "plain";
    }
  }
  return "plain";
}

function HighlightedBody({ body, format }: { body: string; format: BodyFormat }) {
  if (format === "json") return <JsonBody body={body} />;
  if (format === "markup") return <MarkupBody body={body} />;
  return body;
}

const MAX_HIGHLIGHT_LINE_CHARS = 4000;
const MAX_HIGHLIGHT_BODY_CHARS = 128 * 1024;

export function HttpCodeBlock({ raw }: { raw: string }) {
  const { t: uiText } = useI18n();
  const [wrapLines, setWrapLines] = React.useState(true);
  const [copiedValue, setCopiedValue] = React.useState<string | null>(null);
  const attempt = React.useRef(0);
  const timer = React.useRef<ReturnType<typeof setTimeout> | null>(null);
  const value = raw || uiText("（空）");
  const copied = copiedValue !== null && copiedValue === value;

  const renderedRows = React.useMemo(() => {
    const sourceLines = packetLines(value);
    const separator = sourceLines.findIndex((item) => item.text === "");
    let bodyChars = 0;
    if (separator >= 0) {
      for (let i = separator + 1; i < sourceLines.length; i++) {
        bodyChars += sourceLines[i].text.length + 1;
        if (bodyChars > MAX_HIGHLIGHT_BODY_CHARS) break;
      }
    }
    const largeBody = bodyChars > MAX_HIGHLIGHT_BODY_CHARS;
    const bodyFormat = separator >= 0 && !largeBody ? detectBodyFormatFromLines(sourceLines, separator + 1) : "plain";

    return sourceLines.map((item, index) => {
      let content: React.ReactNode;
      if (index === 0) {
        content = item.text.length > MAX_HIGHLIGHT_LINE_CHARS ? item.text : <StartLine line={item.text} />;
      } else if (separator < 0 || index < separator) {
        content = item.text.length > MAX_HIGHLIGHT_LINE_CHARS ? item.text : <HeaderLine line={item.text} />;
      } else if (index === separator) {
        content = null;
      } else if (largeBody || item.text.length > MAX_HIGHLIGHT_LINE_CHARS) {
        content = item.text;
      } else {
        content = <HighlightedBody body={item.text} format={bodyFormat} />;
      }
      return {
        start: item.start,
        lineNumber: index + 1,
        content,
      };
    });
  }, [value]);

  React.useEffect(() => {
    return () => {
      attempt.current++;
      if (timer.current) clearTimeout(timer.current);
    };
  }, []);

  const copyPacket = async () => {
    const id = ++attempt.current;
    const text = value;
    const ok = await copyText(text);
    // A slower clipboard write must not replace feedback from a newer click.
    if (id !== attempt.current) return;
    if (timer.current) clearTimeout(timer.current);
    setCopiedValue(ok ? text : null);
    if (ok) {
      timer.current = setTimeout(() => setCopiedValue(null), 1500);
      return;
    }
    toast.error(uiText("复制失败，请使用 Ctrl/Cmd+A 后复制"));
  };

  return (
    <div className="relative mx-3 my-4 overflow-hidden rounded-md border bg-background shadow-xs">
      <div className="absolute top-2 right-2 z-10 flex items-center gap-0.5 rounded-md border bg-background/95 p-0.5 shadow-xs">
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={wrapLines ? uiText("关闭自动换行") : uiText("开启自动换行")}
              aria-pressed={wrapLines}
              onClick={() => setWrapLines((current) => !current)}
            >
              <WrapTextIcon />
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{wrapLines ? uiText("关闭自动换行") : uiText("开启自动换行")}</TooltipContent>
        </Tooltip>
        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={copied ? uiText("已复制报文") : uiText("复制报文")}
              onClick={() => void copyPacket()}
            >
              {copied ? <CheckIcon /> : <CopyIcon />}
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom">{copied ? uiText("已复制") : uiText("复制报文")}</TooltipContent>
        </Tooltip>
      </div>
      {/* biome-ignore lint/a11y/useSemanticElements: textarea cannot preserve line numbers and syntax-highlighting markup. */}
      <div
        role="textbox"
        aria-label={uiText("HTTP 报文代码")}
        aria-multiline="true"
        aria-readonly="true"
        tabIndex={0}
        className="max-h-[calc(100vh-15rem)] min-w-0 overflow-auto bg-background py-3 font-mono text-xs outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        onCopy={(event) => {
          if (!event.clipboardData) return;
          const text = selectedPacketText(event.currentTarget, value, window.getSelection());
          if (text === null) return;
          event.clipboardData.setData("text/plain", text);
          event.preventDefault();
        }}
        onKeyDown={(event) => {
          if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "a") return;
          event.preventDefault();
          const selection = window.getSelection();
          if (!selection) return;
          const range = document.createRange();
          range.selectNodeContents(event.currentTarget);
          selection.removeAllRanges();
          selection.addRange(range);
        }}
      >
        {renderedRows.map((row) => (
          <div
            key={row.start}
            data-line={row.lineNumber}
            className="http-line-row grid min-w-0 grid-cols-[1.5rem_minmax(0,1fr)] leading-relaxed [content-visibility:auto] [contain-intrinsic-size:auto_1.25rem] before:sticky before:left-0 before:self-stretch before:border-r before:bg-muted/20 before:px-1 before:text-right before:text-muted-foreground/60"
          >
            <code
              data-packet-start={row.start}
              className={cn(
                "min-h-[1lh] min-w-0 pr-16 pl-1.5 [tab-size:4]",
                wrapLines ? "break-words whitespace-pre-wrap" : "whitespace-pre",
              )}
            >
              {row.content}
            </code>
          </div>
        ))}
      </div>
    </div>
  );
}
