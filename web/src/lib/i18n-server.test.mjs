import { createElement } from "react";

import { renderToString } from "react-dom/server";

import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { I18nProvider, useI18n } = loadWebModule("./i18n/index.tsx", import.meta.url);

test("server render uses stable Chinese default and preserves evidence", () => {
  function Probe() {
    const { locale, t } = useI18n();
    return createElement("div", { lang: locale }, t("上传文件"), createElement("pre", null, "上传文件"));
  }
  const rendered = renderToString(createElement(I18nProvider, null, createElement(Probe)));
  assert.match(rendered, /lang="zh-CN"/);
  assert.match(rendered, /<pre>上传文件<\/pre>/);
});
