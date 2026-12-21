import "../../test/dom.mjs";

import { createElement } from "react";

import { renderToStaticMarkup } from "react-dom/server";

import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { Markdown } = loadWebModule("../components/markdown.tsx", import.meta.url);

function render(text) {
  return renderToStaticMarkup(createElement(Markdown, { text }));
}

test("untagged and indented code blocks render as block code instead of inline code", () => {
  const untagged = render("```\n1. Send POST /api/login\n2. Observe 200 OK\n```");
  assert.match(
    untagged,
    /<pre [^>]*><code class="block font-mono text-xs">1\. Send POST \/api\/login\n2\. Observe 200 OK\n<\/code><\/pre>/,
  );
  assert.doesNotMatch(untagged, /px-1 py-0\.5/);
  assert.doesNotMatch(untagged, /break-all/);

  const indented = render("    step 1\n    step 2\n");
  assert.match(indented, /<pre [^>]*><code class="block font-mono text-xs">step 1\nstep 2\n<\/code><\/pre>/);

  const tagged = render("```http\nGET / HTTP/1.1\n```");
  assert.match(
    tagged,
    /<pre [^>]*><code class="block font-mono text-xs language-http">GET \/ HTTP\/1\.1\n<\/code><\/pre>/,
  );

  const inline = render("Run `curl -i` on the host");
  assert.match(
    inline,
    /<p [^>]*>Run <code class="break-all rounded bg-muted px-1 py-0\.5 font-mono text-\[0\.85em\]">curl -i<\/code> on the host<\/p>/,
  );
});
