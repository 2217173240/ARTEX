import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { AppRouterContext } = loadWebModule("next/dist/shared/lib/app-router-context.shared-runtime", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { auth } = loadWebModule("./auth.ts", import.meta.url);
const { I18nProvider, loadLocale } = loadWebModule("./i18n/index.tsx", import.meta.url);
await loadLocale("en");
const { LanguageToggle } = loadWebModule("../components/language-toggle.tsx", import.meta.url);
const english = loadWebModule("./i18n/en.json", import.meta.url);
const pages = {
  setup: loadWebModule("../app/(auth)/setup/page.tsx", import.meta.url).default,
  login: loadWebModule("../app/(auth)/login/page.tsx", import.meta.url).default,
};

async function authForm(t, name, options = {}) {
  localStorage.clear();
  const { container, render } = mount(t);
  const navigations = [];
  t.mock.method(api, "authStatus", async () => ({ initialized: name === "login" }));
  t.mock.method(auth, "loadSession", options.loadSession ?? (async () => null));
  const router = { replace: (path) => navigations.push(path) };
  await render(
    createElement(
      AppRouterContext.Provider,
      { value: router },
      createElement(I18nProvider, null, createElement(LanguageToggle), createElement(pages[name])),
    ),
  );
  const input = (id) => container.querySelector(`#${id}`);
  const fill = async (id, value) => {
    const field = input(id);
    Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value").set.call(field, value);
    await act(async () => field.dispatchEvent(new window.Event("input", { bubbles: true })));
  };
  const setLocale = async (locale) => {
    const select = container.querySelector("select");
    select.value = locale;
    await act(async () => select.dispatchEvent(new window.Event("change", { bubbles: true })));
  };
  return {
    input,
    navigations,
    setLocale,
    error: () => container.querySelector("form p.text-destructive")?.textContent,
    async submit(values = {}) {
      if (name === "setup") {
        await fill("setup-token", values.setupToken ?? "fixture-owner-token");
        await fill("password", values.password ?? "abc");
        await fill("confirm", values.confirm ?? "different");
      }
      await act(async () =>
        container.querySelector("form").dispatchEvent(new window.Event("submit", { bubbles: true, cancelable: true })),
      );
    },
  };
}

for (const [page, key, values] of [
  ["login", "请先阅读并同意《使用须知》", {}],
  ["setup", "两次输入的密码不一致", {}],
  ["setup", "密码长度至少 8 位", { password: "abc", confirm: "abc" }],
  ["setup", "请输入初始化令牌", { setupToken: "  " }],
]) {
  test(`${page} validation error follows locale changes after creation`, async (t) => {
    const form = await authForm(t, page);
    await form.submit(values);
    assert.equal(form.error(), key);
    await form.setLocale("en");
    assert.equal(form.error(), english[key]);
    await form.setLocale("zh-CN");
    assert.equal(form.error(), key);
  });
}

test("setup server error stays verbatim even when it matches a translated UI key", async (t) => {
  const message = "密码长度至少 8 位";
  t.mock.method(api, "initPassword", async () => {
    throw new Error(message);
  });
  const form = await authForm(t, "setup");
  await form.submit({ password: "abcdefgh", confirm: "abcdefgh" });
  assert.equal(form.error(), message);
  assert.equal(form.input("setup-token").value, "fixture-owner-token");
  await form.setLocale("en");
  assert.equal(form.error(), message);
});

test("setup submits its ownership token and clears it only after success", async (t) => {
  const password = "password-for-fixture";
  const init = Promise.withResolvers();
  const session = Promise.withResolvers();
  const save = t.mock.method(api, "initPassword", () => init.promise);
  const signIn = t.mock.method(auth, "signedIn", () => session.promise);
  const form = await authForm(t, "setup");
  await form.submit({ password, confirm: password, setupToken: "  fixture-owner-token  " });
  assert.deepEqual(
    save.mock.calls.map((call) => call.arguments),
    [[password, "fixture-owner-token"]],
  );
  assert.equal(form.input("setup-token").value, "  fixture-owner-token  ");
  assert.equal(signIn.mock.callCount(), 0);
  await act(async () => init.resolve());
  assert.equal(form.input("setup-token").value, "");
  assert.equal(signIn.mock.callCount(), 1);
  assert.deepEqual(form.navigations, []);
  await act(async () => session.resolve());
  assert.deepEqual(form.navigations, ["/function/tasks"]);
});

test("setup rejects four astral characters as fewer than eight password characters", async (t) => {
  const form = await authForm(t, "setup");
  await form.submit({ password: "😀😀😀😀", confirm: "😀😀😀😀" });
  assert.equal(form.error(), "密码长度至少 8 位");
});

test("login startup failure follows locale hydration after the request failed", async (t) => {
  const key = "无法连接到后端服务";
  const form = await authForm(t, "login", {
    loadSession: async () => {
      throw new Error("backend unavailable");
    },
  });
  assert.equal(form.error(), key);
  await form.setLocale("en");
  assert.equal(form.error(), english[key]);
});
