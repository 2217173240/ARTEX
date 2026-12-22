import "../../test/dom.mjs";

import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { TablePagination } = loadWebModule("../components/table-pagination.tsx", import.meta.url);
const { PaginationEllipsis } = loadWebModule("../components/ui/pagination.tsx", import.meta.url);
const { Select, SelectTrigger, SelectValue } = loadWebModule("../components/ui/select.tsx", import.meta.url);

test("previous, numbered and next page buttons cannot submit a surrounding form", () => {
  const html = renderToStaticMarkup(
    createElement(TablePagination, {
      page: 2,
      pageSize: 10,
      total: 30,
      onPageChange: () => undefined,
      onPageSizeChange: () => undefined,
    }),
  );
  const navigation = html.match(/<nav\b.*?<\/nav>/s)?.[0] ?? "";
  const buttons = navigation.match(/<button\b[^>]*>/g) ?? [];
  assert.equal(buttons.length, 5);
  for (const button of buttons) {
    assert.match(button, /\stype="button"/);
  }
});

test("pagination ellipsis hides only the decorative icon from assistive tech", () => {
  const html = renderToStaticMarkup(createElement(PaginationEllipsis));
  assert.doesNotMatch(html, /^<span[^>]*aria-hidden="true"/);
  assert.match(html, /<svg[^>]*aria-hidden="true"/);
  assert.match(html, />More pages<\/span>/);
});

test("select trigger caps width to parent container with max-w-full", () => {
  const html = renderToStaticMarkup(
    createElement(Select, { value: "a" }, createElement(SelectTrigger, null, createElement(SelectValue, null))),
  );
  assert.match(html, /data-slot="select-trigger"[^>]*class="[^"]*\bmax-w-full\b/);
});
