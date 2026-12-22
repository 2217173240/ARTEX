import { act, createElement } from "react";

import { mount as mountDOM } from "../../../test/render.mjs";
import { loadWebModule } from "../../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { translate, loadLocale, I18nProvider, LOCALE_STORAGE_KEY, tActive, useI18n } = loadWebModule(
  "./index.tsx",
  import.meta.url,
);
const { LanguageToggle } = loadWebModule("../../components/language-toggle.tsx", import.meta.url);
await loadLocale("en");

test("Chinese default, English labels, parameter substitution, and unknown content", () => {
  assert.equal(translate("zh-CN", "上传文件"), "上传文件");
  assert.equal(translate("en", "上传文件"), "Upload file");
  assert.equal(translate("en", "Target {name}", { name: "测试.example" }), "Target 测试.example");
  assert.equal(translate("en", "任意用户输入 / 原始证据"), "任意用户输入 / 原始证据");
});

async function mount(t) {
  const { container, render } = mountDOM(t);
  localStorage.clear();
  t.after(() => localStorage.clear());
  localStorage.setItem(LOCALE_STORAGE_KEY, '{"state":{"locale":"en"}}');
  await render(
    createElement(I18nProvider, null, createElement(LanguageToggle), createElement("pre", null, "上传文件")),
  );
  const select = container.querySelector("select");
  return {
    container,
    select,
    async choose(value) {
      select.value = value;
      await act(() => select.dispatchEvent(new window.Event("change", { bubbles: true })));
    },
  };
}

test("preference hydration, toggling, document language, and blocked storage", async (t) => {
  const walks = t.mock.method(document, "createTreeWalker");
  const observers = t.mock.method(globalThis, "MutationObserver");
  const page = await mount(t);
  assert.equal(page.select.value, "en");
  assert.equal(document.documentElement.lang, "en");
  assert.equal(page.container.querySelector("pre").textContent, "上传文件");
  await page.choose("zh-CN");
  assert.equal(localStorage.getItem(LOCALE_STORAGE_KEY), "zh-CN");
  t.mock.method(window.Storage.prototype, "setItem", () => {
    throw new Error("denied");
  });
  await page.choose("en");
  assert.equal(page.select.value, "en");
  assert.equal(document.documentElement.lang, "en");
  assert.equal(page.container.querySelector("pre").textContent, "上传文件");
  assert.equal(walks.mock.callCount(), 0);
  assert.equal(observers.mock.callCount(), 0);
});

test("language selector exposes translated accessible label and switches locale", async (t) => {
  const page = await mount(t);
  assert.equal(page.select.getAttribute("aria-label"), "Interface language");
  assert.equal(page.select.title, "Interface language");
  assert.equal(page.select.value, "en");
  await page.choose("zh-CN");
  assert.equal(page.select.value, "zh-CN");
  assert.equal(page.select.getAttribute("aria-label"), "界面语言");
});

test("tActive stays synchronized during render on hydration and locale toggles", async (t) => {
  function ActiveReader() {
    useI18n();
    return createElement("span", { "data-testid": "active-label" }, tActive("上传文件"));
  }
  const { container, render } = mountDOM(t);
  localStorage.clear();
  t.after(() => localStorage.clear());
  localStorage.setItem(LOCALE_STORAGE_KEY, "en");
  await render(createElement(I18nProvider, null, createElement(LanguageToggle), createElement(ActiveReader)));
  const span = container.querySelector('[data-testid="active-label"]');
  const select = container.querySelector("select");
  assert.equal(span.textContent, "Upload file");
  select.value = "zh-CN";
  await act(() => select.dispatchEvent(new window.Event("change", { bubbles: true })));
  assert.equal(span.textContent, "上传文件");
  select.value = "en";
  await act(() => select.dispatchEvent(new window.Event("change", { bubbles: true })));
  assert.equal(span.textContent, "Upload file");
});
