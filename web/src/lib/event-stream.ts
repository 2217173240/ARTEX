import { sseUrl } from "@/lib/api";

export interface EventStreamOptions {
  /** Whether to attach credentials (cookies). Defaults to true. */
  withCredentials?: boolean;
  onOpen?: (event: Event, source: EventSource) => void;
  onMessage?: (event: MessageEvent, source: EventSource) => void;
  onError?: (event: Event, source: EventSource) => void;
  /** Named SSE events (e.g. "snapshot", "cleared"). */
  events?: Record<string, (event: MessageEvent, source: EventSource) => void>;
}

export interface EventStreamHandle {
  readonly source: EventSource;
  close: () => void;
}

/**
 * Opens a Server-Sent Events stream through the canonical `sseUrl` boundary
 * with consistent credential handling, named event listeners, and idempotent cleanup.
 */
export function openEventStream(path: string, options: EventStreamOptions = {}): EventStreamHandle {
  const source = new EventSource(sseUrl(path), {
    withCredentials: options.withCredentials ?? true,
  });

  if (options.onOpen) {
    const handler = options.onOpen;
    source.addEventListener("open", (event) => handler(event, source));
  }
  if (options.onMessage) {
    const handler = options.onMessage;
    source.addEventListener("message", (event) => handler(event as MessageEvent, source));
  }
  if (options.onError) {
    const handler = options.onError;
    source.addEventListener("error", (event) => handler(event, source));
  }
  if (options.events) {
    for (const [eventName, handler] of Object.entries(options.events)) {
      source.addEventListener(eventName, (event) => handler(event as MessageEvent, source));
    }
  }

  let closed = false;
  return {
    source,
    close: () => {
      if (closed) return;
      closed = true;
      source.close();
    },
  };
}
