import "../../test/dom.mjs";
import assert from "node:assert/strict";
import test from "node:test";
import { pathToFileURL } from "node:url";

const { applyThemeMode } = await import(
  process.env.THEME_UTILS_SOURCE ? pathToFileURL(process.env.THEME_UTILS_SOURCE) : "./preferences/theme-utils.ts"
);

function harness(t) {
  const frames = [];
  const root = document.documentElement;
  root.className = "";
  t.mock.method(globalThis, "requestAnimationFrame", (callback) => frames.push(callback));
  window.matchMedia = () => ({ matches: true });
  t.after(() => {
    delete window.matchMedia;
  });
  return {
    apply: applyThemeMode,
    root,
    frame() {
      for (const callback of frames.splice(0)) callback();
    },
  };
}

test("theme updates immediately and suppresses transitions through its first painted frame", (t) => {
  const page = harness(t);
  assert.equal(page.apply("dark"), "dark");
  assert.equal(page.root.getAttribute("data-theme-mode"), "dark");
  assert.equal(page.root.style.colorScheme, "dark");
  assert.ok(page.root.classList.contains("dark"));
  assert.ok(page.root.classList.contains("disable-transitions"));
  page.frame();
  assert.ok(page.root.classList.contains("disable-transitions"));
  page.frame();
  assert.equal(page.root.classList.contains("disable-transitions"), false);
});

test("an older transition cleanup cannot uncover a newer theme before it paints", (t) => {
  const page = harness(t);
  page.apply("dark");
  page.frame();
  page.apply("light");
  page.frame();
  assert.equal(page.root.classList.contains("dark"), false);
  assert.ok(page.root.classList.contains("disable-transitions"));
  page.frame();
  assert.equal(page.root.classList.contains("disable-transitions"), false);
  assert.equal(page.apply("system"), "dark");
  assert.equal(page.root.getAttribute("data-theme-mode"), "system");
});
