import assert from "node:assert/strict";
import test from "node:test";

import { httpHref, sameOriginImageSrc } from "./markdown-url.ts";

test("sameOriginImageSrc allows only same-origin /api/ and /uploads/ paths", () => {
  const origin = "http://127.0.0.1:8080";
  assert.equal(sameOriginImageSrc("/api/a.png", origin), "/api/a.png");
  assert.equal(sameOriginImageSrc("/uploads/a.png#x", origin), "/uploads/a.png#x");
  assert.equal(sameOriginImageSrc("http://127.0.0.1:8080/api/a.png", origin), "/api/a.png");
  assert.equal(sameOriginImageSrc("/uploads/../api/a.png", origin), "/api/a.png");
  assert.equal(sameOriginImageSrc("/api/a.png", undefined), "/api/a.png");

  for (const src of [
    undefined,
    "",
    "http://127.0.0.1:8081/api/a.png",
    "https://127.0.0.1:8080/api/a.png",
    "http://127.0.0.1:8080/logo.png",
    "//evil.example/api/a.png",
    "/\t/evil.example/api/a.png",
    "/\\evil.example/api/a.png",
    "\\\\evil.example/api/a.png",
    "/api/../evil.png",
    "/uploads/../../evil.png",
    "/api\\..\\..\\evil.png",
    "javascript:alert(1)",
    "data:image/png;base64,AAAA",
    `blob:${origin}/0b6e6c1e-0000-4000-8000-000000000000`,
    "/api/%2e%2e/evil.png",
    "/api/..%2fevil.png",
    "/api/..%2Fevil.png",
    "/uploads/%5c..%5cevil.png",
    "/apix/a.png",
    "/static/a.png",
    "/logo.png",
    "http://user:pass@127.0.0.1:8080/api/a.png",
    "http://user@127.0.0.1:8080/api/a.png",
  ]) {
    assert.equal(sameOriginImageSrc(src, origin), undefined, String(src));
  }
  assert.equal(sameOriginImageSrc("http://127.0.0.1:8080/api/a.png", undefined), undefined);
});

test("httpHref allows only explicit http/https URLs", () => {
  assert.equal(httpHref("https://example.com/a.png?x=1"), "https://example.com/a.png?x=1");
  assert.equal(httpHref("http://127.0.0.1:8080/x"), "http://127.0.0.1:8080/x");

  for (const raw of [
    undefined,
    "",
    "/api/a.png",
    "//evil.example/x.png",
    "javascript:alert(1)",
    "data:text/html,<script>alert(1)</script>",
    "file:///etc/passwd",
  ]) {
    assert.equal(httpHref(raw), undefined, String(raw));
  }
});
