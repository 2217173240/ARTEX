import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { findingNotes, findingNoteLength } = loadWebModule("./finding-notes.ts", import.meta.url);
const { FindingNotesPanel, FindingLastReview } = loadWebModule(
  "../components/finding-notes-panel.tsx",
  import.meta.url,
);
const button = (root, label) => [...root.querySelectorAll("button")].find((el) => el.textContent.trim() === label);

async function harness(t, initialProps = { findingId: "1" }) {
  const { container, render } = mount(t);
  const requests = [];
  for (const method of ["list", "create", "remove"]) {
    t.mock.method(findingNotes, method, (...args) => {
      const request = { method, args, ...Promise.withResolvers() };
      requests.push(request);
      return request.promise;
    });
  }
  const props = (next) => render(createElement(FindingNotesPanel, next));
  await props(initialProps);
  return {
    container,
    requests,
    props,
    text: () => container.textContent,
    articles: () => container.querySelectorAll("article"),
    textarea: () => container.querySelector("textarea"),
    async remove() {
      await act(async () => container.querySelector("button[aria-label='删除备注']").click());
      await act(async () => button(document.querySelector("[role='alertdialog']"), "删除").click());
    },
    resolve: (i, value) => act(async () => requests[i].resolve(value)),
    reject: (i) => act(async () => requests[i].reject(new Error("archived task is read-only"))),
    click: (label) => act(async () => button(container, label).click()),
    draft: (body) =>
      act(async () => {
        const field = container.querySelector("textarea");
        Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value").set.call(field, body);
        field.dispatchEvent(new window.Event("input", { bubbles: true }));
      }),
    submit: () =>
      act(async () =>
        container.querySelector("form").dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true })),
      ),
    saveDisabled: () => button(container, "保存备注").disabled,
    unmount: () => render(null),
  };
}
const note = (id, body = "<script>raw evidence</script>\n  preserved") => ({
  id,
  author: "ARTEX (shared admin)",
  body,
  created_at: "2026-10-10T01:00:00Z",
});

test("notes client preserves raw bodies, context, cursor, and Unicode code point limit", async (t) => {
  const requests = [];
  t.mock.method(globalThis, "fetch", async (...args) => {
    requests.push(args);
    return Response.json({});
  });
  assert.equal(findingNoteLength("😀".repeat(8000)), 8000);
  assert.equal(findingNoteLength("😀".repeat(8001)), 8001);
  await findingNotes.list("a/b", "task & 2", 99);
  assert.match(requests[0][0], /^\/api\/exploration\/findings\/a%2Fb\/notes\?/);
  const query = new URLSearchParams(requests[0][0].split("?")[1]);
  assert.equal(query.get("context_task"), "task & 2");
  assert.equal(query.get("before"), "99");
  assert.equal(query.get("limit"), "50");
  const body = "  <b>evidence</b>\n";
  await findingNotes.create("1", body, "2");
  assert.equal(JSON.parse(requests[1][1].body).body, body);
  await findingNotes.remove("1", "3", "2");
  assert.equal(requests[2][1].method, "DELETE");
  assert.match(requests[2][0], /\/notes\/3\?context_task=2$/);
});

test("failed list offers retry without empty state; older pagination retains raw evidence", async (t) => {
  const h = await harness(t);
  await h.reject(0);
  assert.match(h.text(), /加载备注失败/);
  assert.doesNotMatch(h.text(), /暂无处置备注/);
  await h.click("重试");
  await h.resolve(1, { notes: [note("50")], has_more: true, next_before: 50 });
  assert.ok([...h.container.querySelectorAll("p")].some((el) => el.textContent === note("50").body));
  await h.click("加载更早备注");
  assert.equal(h.requests[2].args[2], 50);
  await h.resolve(2, { notes: [note("49")], has_more: false });
  assert.equal(h.articles().length, 2);
});

test("inherited context hides create and delete; unmounted reads cannot update state", async (t) => {
  const h = await harness(t, { findingId: "1", contextTask: "2", readOnly: true });
  assert.equal(h.requests[0].args[1], "2");
  await h.resolve(0, { notes: [note("1")], has_more: false });
  assert.equal(Boolean(h.container.querySelector("form, textarea, button[aria-label='删除备注']")), false);
  const late = await harness(t);
  await late.unmount();
  await late.resolve(0, { notes: [note("late")], has_more: false });
  assert.doesNotMatch(late.text(), /raw evidence/);
});

test("Unicode limit permits 8000 astral characters and mutation failure retains draft", async (t) => {
  const h = await harness(t);
  await h.resolve(0, { notes: [], has_more: false });
  await h.draft("😀".repeat(8000));
  assert.equal(h.saveDisabled(), false);
  await h.draft("😀".repeat(8001));
  assert.equal(h.saveDisabled(), true);
  await h.draft("  <b>evidence</b>\n");
  await h.submit();
  assert.equal(h.requests[1].args[1], "  <b>evidence</b>\n");
  await h.reject(1);
  assert.match(h.text(), /archived task is read-only/);
  assert.equal(h.textarea().value, "  <b>evidence</b>\n");
});

test("last manual review reports historical status after an automatic status change", async (t) => {
  const { container, render } = mount(t);
  await render(
    createElement(FindingLastReview, {
      finding: {
        status: "fixed",
        reviewed_by: "ARTEX (shared admin)",
        reviewed_at: "2026-10-10T01:00:00Z",
        reviewed_status: "confirmed",
      },
    }),
  );
  assert.match(container.textContent, /最后人工处置：共享 ARTEX 管理员于 .*标记为「已确认」/);
  assert.doesNotMatch(container.textContent, /已修复|fixed/);
  await render(createElement(FindingLastReview, { finding: { status: "confirmed" } }));
  assert.equal(container.childElementCount, 0);
});

test("finding switches discard draft and ignore late list and mutation results", async (t) => {
  const h = await harness(t);
  await h.props({ findingId: "2", contextTask: "3" });
  await h.resolve(0, { notes: [note("old")], has_more: false });
  assert.equal(Boolean(h.articles().length), false);
  await h.resolve(1, { notes: [], has_more: false });
  await h.draft("old finding draft");
  await h.submit();
  await h.props({ findingId: "3" });
  await h.resolve(2, note("late mutation"));
  assert.equal(Boolean(h.articles().length), false);
  assert.equal(h.textarea().value, "");
  await h.resolve(3, { notes: [note("current")], has_more: false });
  assert.equal(h.articles().length, 1);
});

test("delete failures retain evidence and successful retry removes only the target", async (t) => {
  const h = await harness(t);
  await h.resolve(0, { notes: [note("1"), note("2")], has_more: false });
  await h.remove();
  assert.equal(h.requests[1].method, "remove");
  assert.equal(h.requests[1].args[1], "1");
  await h.reject(1);
  assert.equal(h.articles().length, 2);
  await h.remove();
  await h.resolve(2);
  assert.equal(h.articles().length, 1);
});
