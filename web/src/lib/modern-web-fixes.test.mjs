import ts from "typescript";

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { runInNewContext } from "node:vm";

const libDir = path.dirname(fileURLToPath(import.meta.url));
const srcDir = path.resolve(libDir, "..");

function loadTS(absPath, context = {}) {
  const output = ts.transpileModule(readFileSync(absPath, "utf8"), {
    compilerOptions: {
      target: ts.ScriptTarget.ES2022,
      module: ts.ModuleKind.CommonJS,
      jsx: ts.JsxEmit.ReactJSX,
      esModuleInterop: true,
    },
  }).outputText;
  const module = { exports: {} };
  runInNewContext(output, {
    module,
    exports: module.exports,
    ...context,
  });
  return module.exports;
}

test("CJK IME composition guards block premature Enter submission across standard and Safari WebKit events", () => {
  const sendMode = loadTS(path.join(libDir, "chat-send-mode.ts"), {
    require: (name) => {
      if (name === "react") return { useSyncExternalStore: () => "enter" };
      if (name === "@/lib/local-storage.client") {
        return { getLocalStorageValue: () => null, setLocalStorageValue: () => undefined };
      }
      throw new Error(`unexpected require: ${name}`);
    },
  });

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
  const utils = loadTS(path.join(libDir, "utils.ts"), {
    require: (name) => {
      if (name === "clsx") return { clsx: (...a) => a.join(" ") };
      if (name === "tailwind-merge") return { twMerge: (s) => s };
      throw new Error(`unexpected require: ${name}`);
    },
  });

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

test("copyText restores prior keyboard focus with preventScroll on HTTP fallback without navigator.clipboard", async () => {
  const focusCalls = [];
  const previousFocus = {
    focus(opts) {
      focusCalls.push(opts);
    },
  };
  let appended = null;
  let removed = false;
  const fakeTextarea = {
    value: "",
    style: {},
    setAttribute: () => undefined,
    focus: () => undefined,
    select: () => undefined,
    setSelectionRange: () => undefined,
    remove() {
      removed = true;
    },
  };
  const fakeDocument = {
    activeElement: previousFocus,
    addEventListener: () => undefined,
    body: {
      appendChild(el) {
        appended = el;
      },
    },
    createElement() {
      return fakeTextarea;
    },
    execCommand(cmd) {
      return cmd === "copy";
    },
  };

  const utils = loadTS(path.join(libDir, "utils.ts"), {
    document: fakeDocument,
    navigator: {},
    HTMLElement: Object,
    require: (name) => {
      if (name === "clsx") return { clsx: (...a) => a.join(" ") };
      if (name === "tailwind-merge") return { twMerge: (s) => s };
      throw new Error(`unexpected require: ${name}`);
    },
  });

  const ok = await utils.copyText("secret-poc-payload");
  assert.equal(ok, true);
  assert.equal(appended, fakeTextarea);
  assert.equal(fakeTextarea.value, "secret-poc-payload");
  assert.equal(removed, true);
  assert.equal(focusCalls.length, 1);
  assert.equal(focusCalls[0]?.preventScroll, true);
});

test("markdown URL sanitizers allow explicit http/https and same-origin API images while blocking unsafe schemes", () => {
  const mdUrl = loadTS(path.join(libDir, "markdown-url.ts"), { URL });
  const origin = "https://artex.local";

  assert.equal(mdUrl.httpHref("https://example.com/a?x=1"), "https://example.com/a?x=1");
  assert.equal(mdUrl.httpHref("http://127.0.0.1:8787/test"), "http://127.0.0.1:8787/test");
  assert.equal(mdUrl.httpHref("javascript:alert(1)"), undefined);
  assert.equal(mdUrl.httpHref("data:text/html,<script>alert(1)</script>"), undefined);

  assert.equal(mdUrl.sameOriginImageSrc("/api/files/1.png", origin), "/api/files/1.png");
  assert.equal(mdUrl.sameOriginImageSrc("https://evil.example/pixel.png", origin), undefined);
  assert.equal(mdUrl.sameOriginImageSrc("javascript:alert(1)", origin), undefined);
});

test("i18n English dictionary contains zero CJK characters and active locale helper responds to document.lang", () => {
  const enDict = JSON.parse(readFileSync(path.join(libDir, "i18n/en.json"), "utf8"));
  const leaked = Object.entries(enDict).filter(([, value]) => /[\u4e00-\u9fff]/.test(String(value)));
  assert.deepEqual(leaked, [], `en.json must not contain CJK values: ${leaked.map(([k]) => k).join(", ")}`);

  const fakeDoc = { documentElement: { lang: "en" } };
  const i18n = loadTS(path.join(libDir, "i18n/index.tsx"), {
    document: fakeDoc,
    require: (name) => {
      if (name === "react") {
        return {
          createContext: (v) => ({ Provider: () => null, _v: v }),
          useCallback: (f) => f,
          useContext: (c) => c._v,
          useEffect: () => undefined,
          useMemo: (f) => f(),
          useState: (v) => [v, () => undefined],
        };
      }
      if (name === "react/jsx-runtime") return { jsx: () => null, jsxs: () => null };
      if (name === "./en.json") return enDict;
      throw new Error(`unexpected require: ${name}`);
    },
  });

  assert.equal(i18n.getActiveLocale(), "en");
  assert.equal(i18n.tActive("待领意图"), enDict["待领意图"]);
  assert.doesNotMatch(i18n.tActive("待领意图"), /[\u4e00-\u9fff]/);
  fakeDoc.documentElement.lang = "zh-CN";
  assert.equal(i18n.getActiveLocale(), "zh-CN");
  assert.equal(i18n.tActive("待领意图"), "待领意图");
});

test("globals.css declares color-scheme, reduced-motion, React Flow light scheme, and no orphaned print-root rule", () => {
  const css = readFileSync(path.join(srcDir, "app/globals.css"), "utf8");
  assert.doesNotMatch(css, /body > \*:not\(\[data-print-root\]\)/);
  assert.match(css, /color-scheme:\s*light/);
  assert.match(css, /color-scheme:\s*dark/);
  assert.match(css, /prefers-reduced-motion:\s*reduce/);
  assert.match(css, /:root:not\(\.dark\)\s+\.react-flow\s*\{[^}]*color-scheme:\s*light;/);
});
