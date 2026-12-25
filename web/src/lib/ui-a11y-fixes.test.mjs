import "../../test/dom.mjs";

import { act, createElement } from "react";

import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";

import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { Progress } = loadWebModule("../components/ui/progress.tsx", import.meta.url);
const { Sidebar, SidebarInset, SidebarProvider, SidebarRail, SidebarTrigger } = loadWebModule(
  "../components/ui/sidebar.tsx",
  import.meta.url,
);
const { TooltipProvider } = loadWebModule("../components/ui/tooltip.tsx", import.meta.url);
const { HttpCodeBlock } = loadWebModule("../components/http-code-block.tsx", import.meta.url);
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

test("collapsed offcanvas Sidebar marks sidebar-inner inert, keeps rail outside inert, and moves focus to trigger", async (t) => {
  const previousWidth = window.innerWidth;
  Object.defineProperty(window, "innerWidth", { configurable: true, value: 1280 });
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  t.after(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
    Object.defineProperty(window, "innerWidth", { configurable: true, value: previousWidth });
  });

  function Harness({ open }) {
    return createElement(
      SidebarProvider,
      { open },
      createElement(
        Sidebar,
        { collapsible: "offcanvas" },
        createElement("button", { type: "button", id: "inside-sidebar" }, "Inside"),
        createElement(SidebarRail),
      ),
      createElement(SidebarInset, null, createElement(SidebarTrigger)),
    );
  }

  await act(async () => {
    root.render(createElement(Harness, { open: true }));
  });

  const inner = container.querySelector('[data-slot="sidebar-inner"]');
  const rail = container.querySelector('[data-slot="sidebar-rail"]');
  const insideBtn = container.querySelector("#inside-sidebar");
  const trigger = container.querySelector('[data-slot="sidebar-trigger"]');
  const inset = container.querySelector('[data-slot="sidebar-inset"]');
  assert.ok(inner && rail && insideBtn && trigger && inset);
  assert.equal(inner.contains(rail), false, "SidebarRail must sit outside sidebar-inner so it stays clickable");
  assert.equal(inset.getAttribute("tabindex"), "-1");

  insideBtn.focus();
  assert.equal(document.activeElement, insideBtn);

  await act(async () => {
    root.render(createElement(Harness, { open: false }));
  });

  assert.equal(inner.hasAttribute("inert") || inner.inert === true, true, "collapsed offcanvas sidebar-inner is inert");
  assert.equal(rail.closest("[inert]"), null, "SidebarRail must remain outside inert subtree");
  assert.equal(document.activeElement, trigger, "focus inside collapsed sidebar moves to SidebarTrigger");
});

test("HttpCodeBlock clears copied state when packet changes and ignores stale async copy completion", async (t) => {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);

  const prevSecure = Object.getOwnPropertyDescriptor(window, "isSecureContext");
  const prevClipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  const pending = [];
  Object.defineProperty(window, "isSecureContext", { configurable: true, value: true });
  Object.defineProperty(navigator, "clipboard", {
    configurable: true,
    value: {
      writeText(text) {
        return new Promise((resolve, reject) => {
          pending.push({ text, resolve, reject });
        });
      },
    },
  });

  t.after(async () => {
    await act(async () => {
      root.unmount();
    });
    container.remove();
    if (prevSecure) Object.defineProperty(window, "isSecureContext", prevSecure);
    else delete window.isSecureContext;
    if (prevClipboard) Object.defineProperty(navigator, "clipboard", prevClipboard);
    else delete navigator.clipboard;
  });

  const renderPacket = (raw) =>
    act(async () => {
      root.render(createElement(TooltipProvider, null, createElement(HttpCodeBlock, { raw })));
    });

  await renderPacket("GET /first HTTP/1.1\r\nHost: a.test");
  const copyButton = () => container.querySelector('button[aria-label="复制报文"], button[aria-label="已复制报文"]');

  // Start a slow first copy, then trigger a second copy that resolves first.
  await act(async () => {
    copyButton().click();
  });
  await renderPacket("GET /second HTTP/1.1\r\nHost: b.test");
  await act(async () => {
    copyButton().click();
  });

  assert.equal(pending.length, 2);
  assert.equal(pending[0].text, "GET /first HTTP/1.1\r\nHost: a.test");
  assert.equal(pending[1].text, "GET /second HTTP/1.1\r\nHost: b.test");

  // Second copy succeeds -> shows copied.
  await act(async () => {
    pending[1].resolve();
  });
  assert.equal(copyButton().getAttribute("aria-label"), "已复制报文");

  // First (stale) copy fails later -> must NOT clear the newer copied feedback or toast error.
  await act(async () => {
    pending[0].reject(new Error("late failure"));
  });
  assert.equal(copyButton().getAttribute("aria-label"), "已复制报文");

  // Switching to a different packet immediately clears the copied indicator.
  await renderPacket("GET /third HTTP/1.1\r\nHost: c.test");
  assert.equal(copyButton().getAttribute("aria-label"), "复制报文");
});
