"use client";

import * as React from "react";

import { toast } from "sonner";

import { ApiError, api } from "@/lib/api";
import { useI18n } from "@/lib/i18n";
import type { ChatAttachment, Conversation } from "@/lib/types";

export function useDraftUpload({
  agentKey,
  llmProfileId,
  input,
  sending,
  onEdit,
  onStarted,
}: {
  agentKey: string;
  llmProfileId: number | null;
  input: string;
  sending: boolean;
  onEdit: () => void;
  onStarted: (conversation: Conversation, draft: { input: string; attachments: ChatAttachment[] }) => void;
}) {
  const { t: uiText } = useI18n();
  const [uploading, setUploading] = React.useState(false);
  async function pickFiles(files: File[]) {
    if (files.length === 0 || !agentKey || uploading || sending) return;
    onEdit();
    setUploading(true);
    let c: Conversation | undefined;
    try {
      c = await api.createConversation(agentKey, "", llmProfileId);
      const r = await api.chatUpload("session", `conv-${c.id}`, files);
      onStarted(c, { input, attachments: r.attachments });
    } catch (e) {
      toast.error(uiText("上传失败：") + (e as Error).message);
      setUploading(false);
      // Keep the created conversation for retry, while allowing a 401's login
      // redirect to take precedence over the conversation handoff.
      if (c && !(e instanceof ApiError && e.status === 401)) {
        onStarted(c, { input, attachments: [] });
      }
    }
  }

  return { uploading, pickFiles };
}

export function useConversationAttachments(conversationId: number, initial?: ChatAttachment[]) {
  const { t: uiText } = useI18n();
  const [uploading, setUploading] = React.useState(false);
  const [attachments, setAttachments] = React.useState<ChatAttachment[]>(initial ?? []);
  async function pickFiles(files: File[]) {
    if (files.length === 0) return;
    setUploading(true);
    try {
      const r = await api.chatUpload("session", `conv-${conversationId}`, files);
      setAttachments((prev) => [...prev, ...r.attachments]);
    } catch (e) {
      toast.error(uiText("上传失败：") + (e as Error).message);
    } finally {
      setUploading(false);
    }
  }

  return { attachments, setAttachments, uploading, pickFiles };
}
