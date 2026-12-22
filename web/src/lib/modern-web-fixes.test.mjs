import "../../test/dom.mjs";

import postcss from "postcss";

import { loadWebModule } from "../../test/web-module.mjs";
import * as mdUrl from "./markdown-url.ts";
import * as utils from "./utils.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const sendMode = loadWebModule("./chat-send-mode.ts", import.meta.url);
const i18n = loadWebModule("./i18n/index.tsx", import.meta.url);
const enDict = loadWebModule("./i18n/en.json", import.meta.url);

test("CJK IME composition guards block premature Enter submission across standard and Safari WebKit events", () => {
  const keyEvent = (overrides = {}) => ({
    key: "Enter",
    shiftKey: false,
    ctrlKey: false,
    metaKey: false,
    nativeEvent: { isComposing: false, keyCode: 13 },
    ...overrides,
  });

  assert.equal(sendMode.isImeComposing(keyEvent()), false);
  assert.equal(sendMode.isImeComposing(keyEvent({ nativeEvent: { isComposing: true, keyCode: 13 } })), true);
  assert.equal(sendMode.isImeComposing(keyEvent({ nativeEvent: { isComposing: false, keyCode: 229 } })), true);

  // "enter" mode: plain Enter submits, Shift+Enter inserts newline, IME blocks submission
  assert.equal(sendMode.shouldSubmitOnKey(keyEvent(), "enter"), true);
  assert.equal(sendMode.shouldSubmitOnKey(keyEvent({ shiftKey: true }), "enter"), false);
  assert.equal(
    sendMode.shouldSubmitOnKey(keyEvent({ nativeEvent: { isComposing: true, keyCode: 13 } }), "enter"),
    false,
  );
  assert.equal(
    sendMode.shouldSubmitOnKey(keyEvent({ nativeEvent: { isComposing: false, keyCode: 229 } }), "enter"),
    false,
  );

  // "ctrl-enter" mode: plain Enter inserts newline, Ctrl/Cmd+Enter submits unless composing
  assert.equal(sendMode.shouldSubmitOnKey(keyEvent(), "ctrl-enter"), false);
  assert.equal(sendMode.shouldSubmitOnKey(keyEvent({ ctrlKey: true }), "ctrl-enter"), true);
  assert.equal(sendMode.shouldSubmitOnKey(keyEvent({ metaKey: true }), "ctrl-enter"), true);
  assert.equal(
    sendMode.shouldSubmitOnKey(
      keyEvent({ ctrlKey: true, nativeEvent: { isComposing: true, keyCode: 229 } }),
      "ctrl-enter",
    ),
    false,
  );
});

test("preventDismissUnlessOverlayClick permits direct overlay clicks and blocks accidental inner/popover dismissal", () => {
  const makeOutsideEvent = (targetSlot) => {
    let prevented = false;
    return {
      get prevented() {
        return prevented;
      },
      preventDefault() {
        prevented = true;
      },
      detail: {
        originalEvent: {
          target: {
            closest: (selector) => (selector === `[data-slot='${targetSlot}']` ? {} : null),
          },
        },
      },
    };
  };

  const overlayClick = makeOutsideEvent("sheet-overlay");
  utils.preventDismissUnlessOverlayClick(overlayClick, "sheet-overlay");
  assert.equal(overlayClick.prevented, false);

  const nonOverlayClick = makeOutsideEvent("select-content");
  utils.preventDismissUnlessOverlayClick(nonOverlayClick, "sheet-overlay");
  assert.equal(nonOverlayClick.prevented, true);

  const dialogOverlayClick = makeOutsideEvent("dialog-overlay");
  utils.preventDismissUnlessOverlayClick(dialogOverlayClick, "dialog-overlay");
  assert.equal(dialogOverlayClick.prevented, false);

  const mismatchedOverlay = makeOutsideEvent("sheet-overlay");
  utils.preventDismissUnlessOverlayClick(mismatchedOverlay, "dialog-overlay");
  assert.equal(mismatchedOverlay.prevented, true);
});

test("copyText restores prior keyboard focus with preventScroll on HTTP fallback without navigator.clipboard", async (t) => {
  const button = document.createElement("button");
  document.body.appendChild(button);
  button.focus();
  const focus = t.mock.method(button, "focus");
  let textarea;
  document.execCommand = (command) => {
    assert.equal(command, "copy");
    textarea = document.activeElement;
    assert.equal(textarea.tagName, "TEXTAREA");
    assert.equal(textarea.value, "clipboard fixture");
    return true;
  };
  t.after(() => {
    delete document.execCommand;
    button.remove();
  });
  assert.equal(await utils.copyText("clipboard fixture"), true);
  assert.equal(textarea.isConnected, false);
  assert.equal(document.activeElement, button);
  assert.equal(focus.mock.callCount(), 1);
  assert.deepEqual(focus.mock.calls[0].arguments, [{ preventScroll: true }]);
});

test("markdown URL sanitizers allow explicit http/https and same-origin API images while blocking unsafe schemes", () => {
  const origin = "https://artex.local";

  assert.equal(mdUrl.httpHref("https://example.com/a?x=1"), "https://example.com/a?x=1");
  assert.equal(mdUrl.httpHref("http://127.0.0.1:8787/test"), "http://127.0.0.1:8787/test");
  assert.equal(mdUrl.httpHref("javascript:alert(1)"), undefined);
  assert.equal(mdUrl.httpHref("data:text/html,<script>alert(1)</script>"), undefined);

  assert.equal(mdUrl.sameOriginImageSrc("/api/files/1.png", origin), "/api/files/1.png");
  assert.equal(mdUrl.sameOriginImageSrc("https://evil.example/pixel.png", origin), undefined);
  assert.equal(mdUrl.sameOriginImageSrc("javascript:alert(1)", origin), undefined);
});

test("i18n English dictionary contains zero CJK characters and active locale helper responds to document.lang", async () => {
  await i18n.loadLocale("en");
  const leaked = Object.entries(enDict).filter(([, value]) => /[\u4e00-\u9fff]/.test(String(value)));
  assert.deepEqual(leaked, [], `en.json must not contain CJK values: ${leaked.map(([k]) => k).join(", ")}`);

  document.documentElement.lang = "en";
  assert.equal(i18n.getActiveLocale(), "en");
  assert.equal(i18n.tActive("待领意图"), enDict["待领意图"]);
  assert.doesNotMatch(i18n.tActive("待领意图"), /[\u4e00-\u9fff]/);
  document.documentElement.lang = "zh-CN";
  assert.equal(i18n.getActiveLocale(), "zh-CN");
  assert.equal(i18n.tActive("待领意图"), "待领意图");
});

test("globals.css declares color-scheme, reduced-motion, React Flow light scheme, and no orphaned print-root rule", () => {
  const css = postcss.parse(readFileSync(new URL("../app/globals.css", import.meta.url), "utf8"));
  const schemes = new Map();
  css.walkDecls("color-scheme", (decl) => schemes.set(decl.parent.selector, decl.value));
  assert.equal(schemes.get(":root"), "light");
  assert.equal(schemes.get(".dark"), "dark");
  assert.equal(schemes.get(":root:not(.dark) .react-flow"), "light");
  css.walkRules((rule) => assert.doesNotMatch(rule.selector, /body > \*:not\(\[data-print-root\]\)/));
  const reducedMotion = css.nodes.find(
    (node) => node.type === "atrule" && node.params === "(prefers-reduced-motion: reduce)",
  );
  assert.ok(reducedMotion?.nodes.some((rule) => rule.selector === ".animate-spin"));
});
