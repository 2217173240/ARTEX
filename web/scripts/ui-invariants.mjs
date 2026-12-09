#!/usr/bin/env node
// Real headless browser DOM invariant checker for ARTEX web UI.
// Verifies across desktop (1440x900) and mobile (390x844), light & dark themes,
// and zh-CN & en locales:
//   1. Zero horizontal viewport overflow (scrollWidth <= innerWidth + 1).
//   2. Zero CJK characters in visible DOM text under `en` locale (excluding
//      explicit native autonyms like <option lang="zh-CN"> and raw evidence <pre>).
//   3. CJK IME compositionstart + Enter does not prematurely submit textareas.
//   4. WCAG AA contrast ratio on visible text (>= 4.5 normal, >= 3.0 large).
//   5. Zero uncaught page errors.
//
// Zero fake-green policy: exits non-zero whenever Playwright cannot launch or any
// invariant fails. Pass `--url=http://127.0.0.1:8787` to audit a live server, or
// omit `--url` to serve `web/out` on an ephemeral localhost port automatically.
import { createReadStream, existsSync, readdirSync } from "node:fs";
import http from "node:http";
import path from "node:path";
import { fileURLToPath } from "node:url";

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const webDir = path.resolve(scriptDir, "..");
const outDir = path.join(webDir, "out");

const MIME = {
  ".html": "text/html; charset=utf-8",
  ".js": "application/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".woff2": "font/woff2",
  ".ico": "image/x-icon",
};

function parseArgs(argv) {
  let url = "";
  let routes = ["/login", "/dashboard", "/function/tasks", "/function/findings", "/chat", "/system/settings"];
  for (const arg of argv) {
    if (arg.startsWith("--url=")) url = arg.slice("--url=".length).replace(/\/$/, "");
    if (arg.startsWith("--routes=")) routes = arg.slice("--routes=".length).split(",").filter(Boolean);
  }
  return { url, routes };
}

async function loadPlaywright() {
  for (const pkg of ["playwright", "playwright-core"]) {
    try {
      const mod = await import(pkg);
      return mod.chromium ?? mod.default?.chromium;
    } catch {
      // Try next package name.
    }
  }
  throw new Error(
    "Playwright is not installed in this environment. Install `playwright` or `playwright-core` with Chromium to run DOM invariants.",
  );
}

function indexStaticFiles(rootDir) {
  const files = new Map();
  const walk = (dir, relPrefix) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      if (entry.isSymbolicLink()) continue;
      const fullPath = path.join(dir, entry.name);
      const urlPath = `${relPrefix}/${entry.name}`;
      if (entry.isDirectory()) {
        walk(fullPath, urlPath);
      } else if (entry.isFile()) {
        files.set(urlPath, fullPath);
        if (entry.name === "index.html") {
          files.set(relPrefix || "/", fullPath);
          files.set(`${relPrefix}/`, fullPath);
        } else if (entry.name.endsWith(".html")) {
          files.set(urlPath.slice(0, -".html".length), fullPath);
        }
      }
    }
  };
  walk(rootDir, "");
  return files;
}

function startStaticServer(rootDir) {
  const resolvedRoot = path.resolve(rootDir);
  if (!existsSync(path.join(resolvedRoot, "index.html"))) {
    throw new Error(`Static export not found at ${resolvedRoot}. Run 'npm run build:static' first or pass --url=...`);
  }
  const staticFiles = indexStaticFiles(resolvedRoot);
  const fallbackIndex = staticFiles.get("/index.html");
  const server = http.createServer((req, res) => {
    let reqPath = "/";
    try {
      reqPath = decodeURIComponent((req.url ?? "/").split("?")[0]);
    } catch {
      res.writeHead(400);
      res.end("Bad request");
      return;
    }
    const normalized = path.posix.normalize(reqPath.startsWith("/") ? reqPath : `/${reqPath}`);
    const trimmed = normalized.length > 1 && normalized.endsWith("/") ? normalized.slice(0, -1) : normalized;
    const target = staticFiles.get(normalized) ?? staticFiles.get(trimmed) ?? fallbackIndex;
    if (!target) {
      res.writeHead(404);
      res.end("Not found");
      return;
    }
    const ext = path.extname(target);
    res.writeHead(200, { "Content-Type": MIME[ext] ?? "application/octet-stream" });
    createReadStream(target).pipe(res);
  });

  return new Promise((resolve, reject) => {
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      resolve({
        baseUrl: `http://127.0.0.1:${addr.port}`,
        close: () => new Promise((done) => server.close(() => done())),
      });
    });
  });
}

async function evaluateDomInvariants(page, { locale }) {
  return page.evaluate((activeLocale) => {
    const violations = [];

    // 1. Horizontal overflow check
    const overflowPx = document.documentElement.scrollWidth - window.innerWidth;
    if (overflowPx > 1) {
      violations.push({ type: "horizontal-overflow", overflowPx });
    }

    // 2. English locale zero-CJK DOM check
    if (activeLocale === "en") {
      const cjkRe = /[\u4e00-\u9fff]/;
      const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
      const leaked = [];
      let current = walker.nextNode();
      while (current) {
        const text = (current.nodeValue ?? "").trim();
        if (text && cjkRe.test(text)) {
          const el = current.parentElement;
          const exempt = !el || Boolean(el.closest('[lang="zh-CN"], [data-evidence], pre, code, script, style'));
          if (!exempt) {
            leaked.push(text.slice(0, 60));
            if (leaked.length >= 10) break;
          }
        }
        current = walker.nextNode();
      }
      if (leaked.length > 0) {
        violations.push({ type: "en-locale-cjk-leak", samples: leaked });
      }
    }

    // 3. CJK IME composition guard check on visible textareas
    const textarea = document.querySelector("textarea:not([disabled])");
    if (textarea) {
      const before = textarea.value;
      textarea.value = "测试";
      textarea.dispatchEvent(new CompositionEvent("compositionstart", { data: "测试", bubbles: true }));
      const keyEvent = new KeyboardEvent("keydown", {
        key: "Enter",
        isComposing: true,
        bubbles: true,
        cancelable: true,
      });
      textarea.dispatchEvent(keyEvent);
      if (textarea.value === "") {
        violations.push({ type: "ime-premature-submit" });
      }
      textarea.value = before;
    }

    // 4. WCAG AA contrast check on visible leaf text elements
    const parseRgba = (raw) => {
      const m = raw?.match(/rgba?\((\d+),\s*(\d+),\s*(\d+)(?:,\s*([\d.]+))?\)/);
      if (!m) return null;
      return { r: Number(m[1]), g: Number(m[2]), b: Number(m[3]), a: m[4] === undefined ? 1 : Number(m[4]) };
    };
    const relLum = ({ r, g, b }) => {
      const ch = [r, g, b].map((v) => {
        const s = v / 255;
        return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
      });
      return 0.2126 * ch[0] + 0.7152 * ch[1] + 0.0722 * ch[2];
    };
    const effectiveBg = (el) => {
      let node = el;
      while (node) {
        const bg = parseRgba(getComputedStyle(node).backgroundColor);
        if (bg && bg.a >= 0.95) return bg;
        node = node.parentElement;
      }
      return document.documentElement.classList.contains("dark")
        ? { r: 10, g: 10, b: 10, a: 1 }
        : { r: 255, g: 255, b: 255, a: 1 };
    };

    const lowContrast = [];
    for (const el of document.querySelectorAll("h1, h2, h3, p, button, a, label")) {
      const rect = el.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) continue;
      const text = (el.textContent ?? "").trim();
      if (!text) continue;
      const style = getComputedStyle(el);
      if (style.visibility === "hidden" || Number(style.opacity) === 0) continue;
      const fg = parseRgba(style.color);
      if (!fg || fg.a < 0.95) continue;
      const bg = effectiveBg(el);
      const l1 = Math.max(relLum(fg), relLum(bg));
      const l2 = Math.min(relLum(fg), relLum(bg));
      const ratio = (l1 + 0.05) / (l2 + 0.05);
      const fontSize = Number.parseFloat(style.fontSize) || 14;
      const fontWeight = Number.parseInt(style.fontWeight, 10) || 400;
      const minRatio = fontSize >= 18 || (fontSize >= 14 && fontWeight >= 700) ? 3.0 : 4.5;
      if (ratio < minRatio) {
        lowContrast.push({ text: text.slice(0, 40), ratio: Number(ratio.toFixed(2)), minRatio });
        if (lowContrast.length >= 10) break;
      }
    }
    if (lowContrast.length > 0) {
      violations.push({ type: "wcag-aa-contrast", samples: lowContrast });
    }

    return violations;
  }, locale);
}

async function main() {
  const { url, routes } = parseArgs(process.argv.slice(2));
  const chromium = await loadPlaywright();
  const staticSrv = url ? null : await startStaticServer(outDir);
  const baseUrl = url || staticSrv.baseUrl;
  const browser = await chromium.launch({ headless: true });

  const failures = [];
  const viewports = [
    { name: "desktop", width: 1440, height: 900 },
    { name: "mobile", width: 390, height: 844 },
  ];
  const locales = ["zh-CN", "en"];
  const themes = ["light", "dark"];

  try {
    for (const theme of themes) {
      for (const locale of locales) {
        for (const vp of viewports) {
          const context = await browser.newContext({
            viewport: { width: vp.width, height: vp.height },
            colorScheme: theme,
          });
          await context.addCookies([{ name: "theme_mode", value: theme, url: baseUrl }]);
          await context.addInitScript(
            ({ loc, themeMode }) => {
              localStorage.setItem("artex-locale", loc);
              localStorage.setItem("theme_mode", themeMode);
            },
            { loc: locale, themeMode: theme },
          );
          const page = await context.newPage();
          const pageErrors = [];
          page.on("pageerror", (err) => pageErrors.push(err.message));

          for (const route of routes) {
            pageErrors.length = 0;
            await page.goto(`${baseUrl}${route}`, { waitUntil: "domcontentloaded", timeout: 20_000 });
            await page.evaluate((themeMode) => {
              document.documentElement.dataset.themeMode = themeMode;
              document.documentElement.classList.toggle("dark", themeMode === "dark");
            }, theme);
            await page.waitForTimeout(400);
            const violations = await evaluateDomInvariants(page, { locale });
            if (pageErrors.length > 0) {
              violations.push({ type: "pageerror", errors: [...pageErrors] });
            }
            if (violations.length > 0) {
              failures.push({ route, theme, locale, viewport: vp.name, violations });
            }
          }
          await context.close();
        }
      }
    }
  } finally {
    await browser.close();
    if (staticSrv) await staticSrv.close();
  }

  if (failures.length > 0) {
    console.error(JSON.stringify({ status: "FAIL", failures }, null, 2));
    process.exit(1);
  }

  console.log(JSON.stringify({ status: "PASS", routes, themes, locales, viewports: viewports.map((v) => v.name) }));
}

main().catch((err) => {
  console.error(`[ui-invariants] FAILED: ${err instanceof Error ? err.message : String(err)}`);
  process.exit(1);
});
