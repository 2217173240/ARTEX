import { act, createElement, useLayoutEffect } from "react";

import { testUploadLimit } from "../../test/chat-upload-limit.mjs";
import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

testUploadLimit(false);
const { api, ApiError } = loadWebModule("./api.ts", import.meta.url);
const { toast } = loadWebModule("sonner", import.meta.url);
const { useDraftUpload, useConversationAttachments } = loadWebModule("../hooks/use-chat-upload.ts", import.meta.url);

async function draftHarness(t, options = {}) {
  const { render } = mount(t);
  const handoffs = [],
    toasts = [],
    uploadingStates = [],
    editEvents = [];
  const create = Promise.withResolvers();
  const upload = Promise.withResolvers();
  const creates = [],
    uploads = [];
  t.mock.method(api, "createConversation", (...args) => {
    creates.push(args);
    return create.promise;
  });
  t.mock.method(api, "chatUpload", (...args) => {
    uploads.push(args);
    return upload.promise;
  });
  t.mock.method(toast, "error", (message) => toasts.push(message));
  let pickFiles;
  function Probe() {
    const state = useDraftUpload({
      agentKey: "auto",
      llmProfileId: 7,
      input: "  keep this unsent draft\n",
      sending: false,
      ...options,
      onEdit: () => editEvents.push("cancel-restore"),
      onStarted: (conversation, pending) => handoffs.push({ conversation, pending }),
    });
    useLayoutEffect(() => {
      pickFiles = state.pickFiles;
    });
    useLayoutEffect(() => {
      uploadingStates.push(state.uploading);
    }, [state.uploading]);
    return null;
  }
  await render(createElement(Probe));
  assert.deepEqual(uploadingStates.splice(0), [false]);
  return {
    create,
    upload,
    creates,
    uploads,
    handoffs,
    toasts,
    uploadingStates,
    editEvents,
    pickFiles(files) {
      let pending;
      act(() => {
        pending = pickFiles(files);
      });
      return pending;
    },
  };
}

const files = [new File(["one"], "one.txt"), new File(["two"], "two.txt")];
const conversation = { id: 42, agent_key: "auto" };

async function createForUpload(harness) {
  const done = harness.pickFiles(files);
  assert.deepEqual(harness.editEvents, ["cancel-restore"]);
  assert.deepEqual(harness.creates, [["auto", "", 7]]);
  assert.deepEqual(harness.uploadingStates, [true]);
  assert.equal(harness.uploads.length, 0);
  assert.equal(harness.handoffs.length, 0);
  harness.create.resolve(conversation);
  for (let turn = 0; turn < 10 && harness.uploads.length === 0; turn++) await Promise.resolve();
  assert.deepEqual(harness.uploads, [["session", "conv-42", files]]);
  assert.equal(harness.handoffs.length, 0);
  return { done };
}

test("failed conversation creation keeps the draft without uploading or handing off", async (t) => {
  const harness = await draftHarness(t);
  const done = harness.pickFiles(files);
  await act(async () => {
    harness.create.reject(new Error("creation unavailable"));
    await done;
  });
  assert.equal(harness.creates.length, 1);
  assert.equal(harness.uploads.length, 0);
  assert.equal(harness.handoffs.length, 0);
  assert.deepEqual(harness.uploadingStates, [true, false]);
  assert.deepEqual(harness.toasts, ["上传失败：creation unavailable"]);
});

test("upload failure hands the existing conversation and original draft to ChatView for retry", async (t) => {
  const harness = await draftHarness(t);
  const { done } = await createForUpload(harness);
  await act(async () => {
    harness.upload.reject(new Error("upload unavailable"));
    await done;
  });
  assert.equal(harness.creates.length, 1);
  assert.equal(harness.handoffs.length, 1);
  const [{ conversation: selected, pending }] = harness.handoffs;
  assert.equal(selected, conversation);
  assert.equal(pending.input, "  keep this unsent draft\n");
  assert.equal(pending.attachments.length, 0);
  assert.deepEqual(harness.uploadingStates, [true, false]);
  assert.deepEqual(harness.toasts, ["上传失败：upload unavailable"]);

  const retryUploads = [];
  const attachments = [{ name: "one.txt", path: "uploads/one.txt", size: 3 }];
  const { render } = mount(t);
  let state;
  t.mock.method(api, "chatUpload", async (...args) => {
    retryUploads.push(args);
    return { attachments };
  });
  function OpenConversation() {
    const next = useConversationAttachments(selected.id, pending.attachments);
    useLayoutEffect(() => {
      state = next;
    });
    return null;
  }
  await render(createElement(OpenConversation));
  await act(async () => state.pickFiles(files));
  assert.deepEqual(retryUploads, [["session", "conv-42", files]]);
  assert.deepEqual(state.attachments, attachments);
  assert.equal(harness.creates.length, 1);
});

test("an upload 401 leaves navigation to the API login redirect without conversation handoff", async (t) => {
  assert.equal(typeof ApiError, "function");
  const harness = await draftHarness(t);
  const { done } = await createForUpload(harness);
  await act(async () => {
    harness.upload.reject(new ApiError(401, "localized auth error"));
    await done;
  });
  assert.equal(harness.handoffs.length, 0);
  assert.deepEqual(harness.uploadingStates, [true, false]);
});

test("a non-401 HTTP upload failure still hands off regardless of localized error text", async (t) => {
  const harness = await draftHarness(t);
  const { done } = await createForUpload(harness);
  await act(async () => {
    harness.upload.reject(new ApiError(503, "localized auth error"));
    await done;
  });
  assert.equal(harness.handoffs.length, 1);
  assert.equal(harness.handoffs[0].conversation, conversation);
  assert.equal(harness.handoffs[0].pending.input, "  keep this unsent draft\n");
  assert.equal(harness.handoffs[0].pending.attachments.length, 0);
});

test("successful upload hands off once with the original draft and returned attachments", async (t) => {
  const harness = await draftHarness(t);
  const { done } = await createForUpload(harness);
  const attachments = [{ name: "one.txt", path: "uploads/one.txt", size: 3 }];
  await act(async () => {
    harness.upload.resolve({ attachments });
    await done;
  });
  assert.equal(harness.creates.length, 1);
  assert.equal(harness.handoffs.length, 1);
  assert.equal(harness.handoffs[0].conversation, conversation);
  assert.equal(harness.handoffs[0].pending.input, "  keep this unsent draft\n");
  assert.equal(harness.handoffs[0].pending.attachments, attachments);
  assert.equal(harness.toasts.length, 0);
});

for (const [name, options, picked] of [
  ["empty file selection", {}, []],
  ["missing agent", { agentKey: "" }, files],
  ["send in progress", { sending: true }, files],
]) {
  test(`${name} has no creation, upload, state or handoff effects`, async (t) => {
    const harness = await draftHarness(t, options);
    await harness.pickFiles(picked);
    assert.equal(harness.creates.length, 0);
    assert.equal(harness.uploads.length, 0);
    assert.equal(harness.handoffs.length, 0);
    assert.equal(harness.toasts.length, 0);
    assert.equal(harness.uploadingStates.length, 0);
    assert.deepEqual(harness.editEvents, []);
  });
}

test("upload in progress has no additional creation, upload, state or handoff effects", async (t) => {
  const harness = await draftHarness(t);
  const { done } = await createForUpload(harness);
  await harness.pickFiles(files);
  assert.equal(harness.creates.length, 1);
  assert.equal(harness.uploads.length, 1);
  assert.deepEqual(harness.uploadingStates, [true]);
  assert.deepEqual(harness.editEvents, ["cancel-restore"]);
  assert.deepEqual(harness.toasts, []);
  assert.deepEqual(harness.handoffs, []);
  await act(async () => {
    harness.upload.resolve({ attachments: [] });
    await done;
  });
});
