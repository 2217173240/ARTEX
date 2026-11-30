#!/usr/bin/env node
// Audit static Next.js export artifacts in web/out for structural regressions:
// 1. Zero unused GeistPixel font preloads in out/index.html.
// 2. Zero orphaned [data-print-root] body-hiding @media print rules in CSS chunks.
// 3. When --require-no-mock (or NEXT_PUBLIC_MOCK !== "1"), zero mock demo chunks in out/_next/static/chunks.
import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";

const webDir = path.resolve(import.meta.dirname, "..");
const outDir = path.join(webDir, "out");
const requireNoMock =
  process.argv.includes("--require-no-mock") || process.env.NEXT_PUBLIC_MOCK !== "1";

function walkFiles(dir, ext) {
  const results = [];
  for (const entry of readdirSync(dir)) {
    const full = path.join(dir, entry);
    const st = statSync(full);
    if (st.isDirectory()) {
      results.push(...walkFiles(full, ext));
    } else if (!ext || full.endsWith(ext)) {
      results.push(full);
    }
  }
  return results;
}

const failures = [];

// 1. Check out/index.html for unused GeistPixel font preloads.
const indexPath = path.join(outDir, "index.html");
const indexHtml = readFileSync(indexPath, "utf8");
const pixelPreloads = indexHtml.match(/<link[^>]*rel="preload"[^>]*as="font"[^>]*GeistPixel[^>]*>/gi) ?? [];
if (pixelPreloads.length > 0) {
  failures.push(`out/index.html preloads ${pixelPreloads.length} unused GeistPixel font(s)`);
}

// 2. Check compiled CSS for orphaned [data-print-root] print-hiding rules.
const staticDir = path.join(outDir, "_next", "static");
const cssFiles = walkFiles(staticDir, ".css");
for (const file of cssFiles) {
  const css = readFileSync(file, "utf8");
  if (/data-print-root/.test(css)) {
    failures.push(`${path.relative(webDir, file)} contains orphaned [data-print-root] print rule`);
  }
}

// 3. In non-mock production export, verify zero mock handler/fixture code leaks into chunks.
const chunksDir = path.join(staticDir, "chunks");
const jsFiles = walkFiles(chunksDir, ".js");
if (requireNoMock) {
  const mockPattern = /mockHandle|mockInterceptHistory|mock-demo-token|测试用模拟任务/;
  for (const file of jsFiles) {
    const js = readFileSync(file, "utf8");
    if (mockPattern.test(js)) {
      failures.push(`${path.relative(webDir, file)} leaks mock fixture code into non-mock web/out`);
    }
  }
}

if (failures.length > 0) {
  console.error("[audit-static-export] FAILED:");
  for (const item of failures) console.error(`  - ${item}`);
  process.exit(1);
}

console.log(
  JSON.stringify({
    status: "PASS",
    checkedCssFiles: cssFiles.length,
    checkedJsChunks: jsFiles.length,
    requireNoMock,
  }),
);
