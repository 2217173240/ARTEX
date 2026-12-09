#!/usr/bin/env node
// Audit static Next.js export artifacts in web/out for structural regressions:
// 1. Zero unused GeistPixel font preloads in out/index.html.
// 2. Zero orphaned [data-print-root] body-hiding @media print rules in CSS chunks.
// 3. When --require-no-mock (or NEXT_PUBLIC_MOCK !== "1"), zero mock handler/fixture
//    or page-local MOCK_ leakage into chunks or non-mock source pages.
// 4. Static export size budgets from scripts/static-budget.json (total web/out,
//    total chunks JS, and max single JS chunk).
import { readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";

const webDir = path.resolve(import.meta.dirname, "..");
const outDir = path.join(webDir, "out");
const budgetPath = path.join(import.meta.dirname, "static-budget.json");
const requireNoMock = process.argv.includes("--require-no-mock") || process.env.NEXT_PUBLIC_MOCK !== "1";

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

// 3. In non-mock production export, verify zero mock handler/fixture/page-local MOCK_ leakage.
const chunksDir = path.join(staticDir, "chunks");
const jsFiles = walkFiles(chunksDir, ".js");
if (requireNoMock) {
  const mockChunkPatterns = [
    /\bmockHandle\b/,
    /\bmockInterceptHistory\b/,
    /\bmockInterceptPending\b/,
    /\bmockNotificationChannels\b/,
    /\bmockWorkspaceDownloadText\b/,
    /\bmockReport\b/,
    /\bmock-demo-token\b/,
    /\bMOCK_[A-Z0-9_]+\b/,
    /lib\/mock\/(?:handler|data)/,
    /\bt-acme-web\b|\bt-acme-api\b|\bt-shop-pay\b|\bt-vpn-edge\b/,
    /ARTEX v0\.1\.0 backend listening on :8787|curl https:\/\/out\.evil\.example\/exfil/,
    /测试用模拟任务|（demo）本报告由 mock 数据生成|（demo）.*的下载内容示例/,
  ];
  for (const file of jsFiles) {
    const js = readFileSync(file, "utf8");
    for (const pattern of mockChunkPatterns) {
      if (pattern.test(js)) {
        failures.push(`${path.relative(webDir, file)} leaks mock fixture marker (${pattern}) into non-mock web/out`);
        break;
      }
    }
  }

  // Also ensure page/component sources outside src/lib/mock/ do not define page-local MOCK_* fixtures.
  const srcAppDir = path.join(webDir, "src", "app");
  const srcComponentsDir = path.join(webDir, "src", "components");
  for (const dir of [srcAppDir, srcComponentsDir]) {
    for (const file of walkFiles(dir, ".tsx").concat(walkFiles(dir, ".ts"))) {
      const src = readFileSync(file, "utf8");
      if (/\b(?:const|let|var)\s+MOCK_[A-Z0-9_]+\b/.test(src)) {
        failures.push(`${path.relative(webDir, file)} defines a page-local MOCK_* fixture outside src/lib/mock/`);
      }
    }
  }
}

// 4. Enforce static export size budgets from scripts/static-budget.json.
const budget = JSON.parse(readFileSync(budgetPath, "utf8"));
const allOutFiles = walkFiles(outDir);
const totalOutBytes = allOutFiles.reduce((sum, f) => sum + statSync(f).size, 0);
let totalJsBytes = 0;
let maxSingleJsChunkBytes = 0;
let maxSingleJsChunkFile = "";
for (const file of jsFiles) {
  const size = statSync(file).size;
  totalJsBytes += size;
  if (size > maxSingleJsChunkBytes) {
    maxSingleJsChunkBytes = size;
    maxSingleJsChunkFile = path.relative(webDir, file);
  }
}

if (totalOutBytes > budget.maxTotalOutBytes) {
  failures.push(`web/out total size ${totalOutBytes} bytes exceeds budget ${budget.maxTotalOutBytes} bytes`);
}
if (totalJsBytes > budget.maxTotalJsBytes) {
  failures.push(`web/out JS chunks total ${totalJsBytes} bytes exceeds budget ${budget.maxTotalJsBytes} bytes`);
}
if (maxSingleJsChunkBytes > budget.maxSingleJsChunkBytes) {
  failures.push(
    `max single JS chunk ${maxSingleJsChunkFile} (${maxSingleJsChunkBytes} bytes) exceeds budget ${budget.maxSingleJsChunkBytes} bytes`,
  );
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
    sizes: {
      totalOutBytes,
      maxTotalOutBytes: budget.maxTotalOutBytes,
      totalJsBytes,
      maxTotalJsBytes: budget.maxTotalJsBytes,
      maxSingleJsChunkBytes,
      maxSingleJsChunkLimit: budget.maxSingleJsChunkBytes,
      maxSingleJsChunkFile,
    },
  }),
);
