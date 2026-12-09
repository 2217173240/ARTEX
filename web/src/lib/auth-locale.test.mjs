import ts from "typescript";

import assert from "node:assert/strict";
import fs from "node:fs";
import test from "node:test";
import vm from "node:vm";

const english = JSON.parse(fs.readFileSync(new URL("./i18n/en.json", import.meta.url), "utf8"));
function authHarness(pageName, values = {}, callbackName = "handleSubmit") {
  const source = fs.readFileSync(new URL(`../app/(auth)/${pageName}/page.tsx`, import.meta.url), "utf8");
  const tree = ts.createSourceFile("page.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  let submit;
  let errorRenderer;
  function visit(node) {
    if (ts.isFunctionDeclaration(node) && node.name?.text === callbackName) submit = node;
    if (ts.isConditionalExpression(node) && node.condition.getText(tree) === '"key" in error') errorRenderer = node;
    ts.forEachChild(node, visit);
  }
  visit(tree);
  assert.ok(submit, "actual submit handler must exist");
  assert.ok(errorRenderer, "actual error renderer must distinguish UI keys from server messages");
  let error = null;
  let locale = "zh-CN";
  const translate = (key) => (locale === "en" ? (english[key] ?? key) : key);
  const handler = vm.runInNewContext(
    `${ts.transpileModule(submit.getText(tree), { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText}\n${callbackName}`,
    {
      agreed: false,
      password: "abc",
      confirm: "different",
      setupToken: "test-only-setup-token",
      setError: (value) => {
        error = value;
      },
      setLoading: () => undefined,
      setChecking: () => undefined,
      setSetupToken: () => undefined,
      api: { initPassword: async () => undefined },
      auth: { signedIn: async () => undefined },
      router: { replace: () => undefined },
      t: translate,
      uiText: translate,
      Error,
      ...values,
    },
  );
  return {
    submit: () => handler({ preventDefault: () => undefined }),
    setLocale: (next) => {
      locale = next;
    },
    renderError: () => vm.runInNewContext(errorRenderer.getText(tree), { error, t: translate, uiText: translate }),
  };
}

for (const [page, key, values] of [
  ["login", "请先阅读并同意《使用须知》", {}],
  ["setup", "两次输入的密码不一致", {}],
  ["setup", "密码长度至少 8 位", { password: "abc", confirm: "abc" }],
  ["setup", "请输入初始化令牌", { setupToken: "  " }],
]) {
  test(`${page} validation error follows locale changes after creation`, async () => {
    const harness = authHarness(page, values);
    await harness.submit();
    assert.equal(harness.renderError(), key);
    harness.setLocale("en");
    assert.equal(harness.renderError(), english[key]);
    harness.setLocale("zh-CN");
    assert.equal(harness.renderError(), key);
  });
}

test("setup server error stays verbatim even when it matches a translated UI key", async () => {
  const message = "密码长度至少 8 位";
  const harness = authHarness("setup", {
    password: "abcdefgh",
    confirm: "abcdefgh",
    api: {
      initPassword: async () => {
        throw new Error(message);
      },
    },
  });
  await harness.submit();
  assert.equal(harness.renderError(), message);
  harness.setLocale("en");
  assert.equal(harness.renderError(), message);
});

test("setup submits its ownership token and clears it only after success", async () => {
  const calls = [];
  const harness = authHarness("setup", {
    password: "password-for-fixture",
    confirm: "password-for-fixture",
    setupToken: "  fixture-owner-token  ",
    api: {
      initPassword: async (...args) => {
        calls.push(args);
      },
    },
    setSetupToken: (value) => {
      calls.push(["clear", value]);
    },
    auth: {
      signedIn: async () => {
        calls.push(["session"]);
      },
    },
    router: {
      replace: (path) => {
        calls.push(["navigate", path]);
      },
    },
  });
  await harness.submit();
  assert.deepEqual(calls, [
    ["password-for-fixture", "fixture-owner-token"],
    ["clear", ""],
    ["session"],
    ["navigate", "/function/tasks"],
  ]);
});

test("setup rejects four astral characters as fewer than eight password characters", async () => {
  const harness = authHarness("setup", { password: "😀😀😀😀", confirm: "😀😀😀😀" });
  await harness.submit();
  assert.equal(harness.renderError(), "密码长度至少 8 位");
});

test("login startup failure follows locale hydration after the request failed", async () => {
  const key = "无法连接到后端服务";
  const harness = authHarness(
    "login",
    {
      auth: {
        loadSession: async () => {
          throw new Error("backend unavailable");
        },
      },
    },
    "checkSession",
  );
  await harness.submit();
  assert.equal(harness.renderError(), key);
  harness.setLocale("en");
  assert.equal(harness.renderError(), english[key]);
});
