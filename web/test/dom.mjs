import { JSDOM } from "jsdom";

import { after } from "node:test";

// Each test file runs in its own Node process. Install the document before React DOM loads.
const dom = new JSDOM("<!doctype html><html lang='zh-CN'><body></body></html>", {
  url: "http://localhost/",
  pretendToBeVisual: true,
});
const { window } = dom;
for (const name of [
  "window",
  "self",
  "document",
  "DocumentFragment",
  "Element",
  "HTMLElement",
  "HTMLInputElement",
  "Node",
  "NodeFilter",
  "MutationObserver",
  "localStorage",
  "getComputedStyle",
  "Event",
  "CustomEvent",
]) {
  Object.defineProperty(globalThis, name, { configurable: true, value: window[name] });
}
globalThis.ResizeObserver = (await import("resize-observer-polyfill")).default;
globalThis.requestAnimationFrame = window.requestAnimationFrame.bind(window);
globalThis.cancelAnimationFrame = window.cancelAnimationFrame.bind(window);
globalThis.IS_REACT_ACT_ENVIRONMENT = true;
after(() => window.close());
