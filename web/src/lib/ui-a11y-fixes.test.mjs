import "../../test/dom.mjs";

import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { Progress } = loadWebModule("../components/ui/progress.tsx", import.meta.url);
const { SidebarProvider, SidebarTrigger } = loadWebModule("../components/ui/sidebar.tsx", import.meta.url);
const { isSearchShortcut, isEditableShortcutTarget } = loadWebModule("./search-shortcut.ts", import.meta.url);

test("Progress honors custom max and leaves indeterminate values empty without aria-valuenow", () => {
  const full = renderToStaticMarkup(createElement(Progress, { value: 100 }));
  assert.match(full, /aria-valuenow="100"/);
  assert.match(full, /data-state="complete"/);

  const custom = renderToStaticMarkup(createElement(Progress, { value: 2, max: 8 }));
  assert.match(custom, /aria-valuemax="8"/);
  assert.match(custom, /aria-valuenow="2"/);
  assert.match(custom, /aria-valuetext="25%"/);
  assert.match(custom, /translateX\(-75%\)/);

  for (const value of [null, undefined]) {
    const indet = renderToStaticMarkup(createElement(Progress, { value }));
    assert.match(indet, /data-state="indeterminate"/);
    assert.doesNotMatch(indet, /aria-valuenow|aria-valuetext/);
  }
});

test("SidebarTrigger exposes aria-expanded matching sidebar open state", () => {
  const expandedHtml = renderToStaticMarkup(
    createElement(SidebarProvider, { defaultOpen: true }, createElement(SidebarTrigger)),
  );
  assert.match(expandedHtml, /aria-expanded="true"/);

  const collapsedHtml = renderToStaticMarkup(
    createElement(SidebarProvider, { defaultOpen: false }, createElement(SidebarTrigger)),
  );
  assert.match(collapsedHtml, /aria-expanded="false"/);
});

test("isSearchShortcut respects IME composition, defaultPrevented, and editable targets", () => {
  assert.equal(isSearchShortcut({ key: "j", metaKey: true, ctrlKey: false, defaultPrevented: false }), true);
  assert.equal(isSearchShortcut({ key: "j", metaKey: false, ctrlKey: true, defaultPrevented: false }), true);
  assert.equal(isSearchShortcut({ key: "j", metaKey: true, ctrlKey: false, defaultPrevented: true }), false);
  assert.equal(
    isSearchShortcut({ key: "j", metaKey: false, ctrlKey: true, defaultPrevented: false, isComposing: true }),
    false,
  );
  assert.equal(
    isSearchShortcut({ key: "j", metaKey: false, ctrlKey: true, defaultPrevented: false, keyCode: 229 }),
    false,
  );

  const input = document.createElement("input");
  const button = document.createElement("button");
  const editable = document.createElement("div");
  editable.isContentEditable = true;
  assert.equal(isEditableShortcutTarget(input), true);
  assert.equal(isEditableShortcutTarget(editable), true);
  assert.equal(isEditableShortcutTarget(button), false);
});
