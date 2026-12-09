import { cookieJar } from "../../test/dom.mjs";
import { replaceProperty } from "../../test/property.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

function apiHarness(t, response, browser = true, { readableCookie = false, ...env } = {}) {
  const url = "http://localhost/function/tasks";
  const location = {
    protocol: "http:",
    hostname: "localhost",
    pathname: "/function/tasks",
    set href(value) {
      this.pathname = new URL(value, url).pathname;
    },
  };
  // JSDOM does not implement cross-document navigation.
  const browserWindow = Object.create(document.defaultView, { location: { value: location } });
  replaceProperty(t, globalThis, "window", browser ? browserWindow : undefined);
  const overrides = { NODE_ENV: "production", NEXT_PUBLIC_MOCK: "0", NEXT_PUBLIC_SSE_BASE: undefined, ...env };
  for (const [key, value] of Object.entries(overrides)) {
    const previous = process.env[key];
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
    t.after(() => {
      if (previous === undefined) delete process.env[key];
      else process.env[key] = previous;
    });
  }
  localStorage.clear();
  localStorage.setItem("artex_token", "expired-token");
  localStorage.setItem("theme", "dark");
  cookieJar.removeAllCookiesSync();
  cookieJar.setCookieSync(`artex_token=expired-token; Path=/${readableCookie ? "" : "; HttpOnly"}`, url);
  cookieJar.setCookieSync("theme=dark; Path=/", url);
  const cookie = t.mock.setter(document.defaultView.Document.prototype, "cookie");
  const requests = [],
    downloads = [],
    blobs = [],
    revoked = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    requests.push({ url, init });
    return typeof response === "function" ? response(url, init) : response.clone();
  });
  t.mock.method(URL, "createObjectURL", (blob) => {
    blobs.push(blob);
    return `blob:test-${blobs.length}`;
  });
  t.mock.method(URL, "revokeObjectURL", (value) => revoked.push(value));
  t.mock.method(document.defaultView.HTMLAnchorElement.prototype, "click", function () {
    downloads.push({ href: this.href, filename: this.download });
  });

  return {
    ...loadWebModule("./api.ts", import.meta.url),
    auth: loadWebModule("./auth.ts", import.meta.url).auth,
    get cookies() {
      return new Map(cookieJar.getCookiesSync(url).map(({ key, value }) => [key, value]));
    },
    get cookieWrites() {
      return cookie.mock.calls.map(({ arguments: args }) => args[0]);
    },
    location,
    requests,
    downloads,
    blobs,
    revoked,
  };
}

test("an expired workspace upload removes legacy storage and redirects to login", async (t) => {
  const client = apiHarness(t, new Response('{"error":"expired token"}', { status: 401 }));
  await assert.rejects(client.api.workspaceUpload("uploads", [new File(["file"], "note.txt")]), (error) => {
    assert.ok(error instanceof client.ApiError);
    assert.equal(error.status, 401);
    return true;
  });
  assert.equal(localStorage.getItem("artex_token"), null);
  assert.equal(client.cookies.has("artex_token"), true);
  assert.equal(client.location.pathname, "/login");
  assert.equal(localStorage.getItem("theme"), "dark");
  assert.equal(client.cookies.get("theme"), "dark");
  assert.equal(client.cookieWrites.length, 0);
  assert.equal(client.downloads.length, 0);
});

test("a delayed write 401 preserves a newer login and never replays the write", async (t) => {
  let resolveResponse;
  const pendingResponse = new Promise((resolve) => {
    resolveResponse = resolve;
  });
  let session = new Response(null, { status: 401 });
  const client = apiHarness(t, (url) => (url === "/api/auth/session" ? session.clone() : pendingResponse));
  const pending = client.api.interceptSetToolConfig(["bash"]);
  session = Response.json({ user: { username: "ARTEX" } });
  await client.auth.signedIn();
  resolveResponse(new Response(null, { status: 401 }));
  await assert.rejects(pending, (error) => error.status === 401);
  assert.equal(client.location.pathname, "/function/tasks");
  assert.equal(client.requests.filter((request) => request.url !== "/api/auth/session").length, 1);
  assert.equal(client.cookieWrites.length, 0);
});

test("password rotation supersedes an old session response and a pending write 401", async (t) => {
  let resolveOldSession;
  let resolveOldWrite;
  const oldSession = new Promise((resolve) => {
    resolveOldSession = resolve;
  });
  const oldWrite = new Promise((resolve) => {
    resolveOldWrite = resolve;
  });
  let sessionReads = 0;
  const client = apiHarness(t, (url) => {
    if (url === "/api/auth/session") {
      return ++sessionReads === 1 ? oldSession : new Response(JSON.stringify({ user: { username: "ARTEX" } }));
    }
    if (url === "/api/auth/change-password") return new Response('{"ok":true,"token":"fixture-refreshed"}');
    return oldWrite;
  });
  const pendingSession = client.auth.loadSession();
  const pendingWrite = client.api.interceptSetToolConfig(["bash"]);
  const before = client.auth.generation();
  await client.api.changePassword("fixture-old-password", "fixture-new-password");
  assert.notEqual(client.auth.generation(), before);
  resolveOldSession(new Response(null, { status: 401 }));
  assert.equal((await pendingSession).username, "ARTEX");
  resolveOldWrite(new Response(null, { status: 401 }));
  await assert.rejects(pendingWrite, (error) => error.status === 401);
  assert.equal(client.location.pathname, "/function/tasks");
  assert.equal(client.auth.getCurrentUser().username, "ARTEX");
  assert.equal(client.requests.filter(({ url }) => url === "/api/intercept/tool-config").length, 1);
  assert.equal(
    Object.values(localStorage).some((value) => String(value).includes("password")),
    false,
  );
});

test("a rejected password change preserves the current session generation", async (t) => {
  const client = apiHarness(t, new Response('{"error":"incorrect current password"}', { status: 403 }));
  const before = client.auth.generation();
  await assert.rejects(client.api.changePassword("fixture-old", "fixture-new"), (error) => error.status === 403);
  assert.equal(client.auth.generation(), before);
});

test("initialization sends ownership proof only in the JSON body", async (t) => {
  const client = apiHarness(t, new Response('{"token":"fixture-session"}'));
  await client.api.initPassword("fixture-new-password", "fixture-ownership-proof");
  assert.equal(client.requests[0].url, "/api/auth/init");
  assert.deepEqual(JSON.parse(client.requests[0].init.body), {
    password: "fixture-new-password",
    setup_token: "fixture-ownership-proof",
  });
  assert.equal(
    Object.values(localStorage).some((value) => String(value).includes("ownership-proof")),
    false,
  );
});

test("401 revalidates a cookie session established by another tab", async (t) => {
  const client = apiHarness(t, (url) =>
    url === "/api/auth/session"
      ? new Response(JSON.stringify({ user: { username: "ARTEX" } }))
      : new Response(null, { status: 401 }),
  );
  await assert.rejects(client.http("/settings"), (error) => error.status === 401);
  assert.equal(client.location.pathname, "/function/tasks");
  assert.equal(client.cookieWrites.length, 0);
});

for (const authorization of ["Bearer expired-token", "Bearer old-token", "Basic custom-credentials", ""]) {
  test(`explicit Authorization ${JSON.stringify(authorization)} cannot log out a cookie session`, async (t) => {
    const client = apiHarness(t, new Response(null, { status: 401 }));
    await assert.rejects(
      client.http("/settings", { method: "POST", headers: { Authorization: authorization } }),
      (error) => error.status === 401,
    );
    assert.equal(client.requests.length, 1);
    assert.equal(client.location.pathname, "/function/tasks");
    assert.equal(client.cookieWrites.length, 0);
  });
}

test("a server-side 401 throws the typed error without browser cleanup", async (t) => {
  const client = apiHarness(t, new Response(null, { status: 401 }), false);
  await assert.rejects(client.http("/settings"), (error) => {
    assert.ok(error instanceof client.ApiError);
    return error.status === 401 && error.message === "未授权";
  });
  assert.equal(new Headers(client.requests[0].init.headers).has("Authorization"), false);
  assert.equal(localStorage.getItem("artex_token"), "expired-token");
  assert.equal(client.cookieWrites.length, 0);
  assert.equal(client.location.pathname, "/function/tasks");
});

const unauthorizedCalls = [
  ["chat upload", (api) => api.chatUpload("task", "task 1", [new File(["file"], "note.txt")])],
  ["skill upload", (api) => api.uploadSkill(new File(["zip"], "skill.zip"))],
  ["workspace download", (api) => api.workspaceDownload("uploads/note.txt")],
  ["finding export", (api) => api.exportFindings({ format: "csv", scope: "all" })],
  ["traffic body download", (api) => api.downloadFindingTrafficBody("finding-1", "binding-1", "response")],
  ["report", (api) => api.report("task-1")],
  ["read tool config", (api) => api.interceptGetToolConfig()],
  ["write tool config", (api) => api.interceptSetToolConfig(["bash"])],
];

for (const [name, invoke] of unauthorizedCalls) {
  test(`an expired ${name} removes legacy storage and redirects before consuming success data`, async (t) => {
    const client = apiHarness(t, new Response('{"error":"expired token"}', { status: 401 }));
    let message;
    await assert.rejects(invoke(client.api), (error) => {
      assert.ok(error instanceof client.ApiError);
      assert.equal(error.status, 401);
      message = error.message;
      return true;
    });
    assert.equal(localStorage.getItem("artex_token"), null);
    assert.equal(client.cookies.has("artex_token"), true);
    assert.equal(client.location.pathname, "/login");
    assert.equal(message, "未授权");
    assert.equal(client.downloads.length, 0);
    assert.equal(client.blobs.length, 0);
  });
}

const uploads = [
  {
    name: "workspace",
    invoke: (api, files) => api.workspaceUpload("uploads/team one", files),
    url: "/api/workspace/upload?path=uploads%2Fteam%20one",
    result: { uploaded: 2 },
  },
  {
    name: "chat",
    invoke: (api, files) => api.chatUpload("staging", "session /1", files),
    url: "/api/chat/upload?scope=staging&id=session%20%2F1",
    result: { attachments: [{ name: "note.txt", path: "uploads/note.txt", size: 4 }] },
  },
  {
    name: "skill",
    invoke: (api, files) => api.uploadSkill(files[0], true),
    url: "/api/skills/upload?overwrite=true",
    result: { name: "example", files: 2 },
    single: true,
  },
];

for (const upload of uploads) {
  test(`${upload.name} upload sends FormData with the generated multipart boundary and returns JSON`, async (t) => {
    let encoded;
    const client = apiHarness(t, async (url, init) => {
      const request = new Request(`http://localhost${url}`, init);
      encoded = { contentType: request.headers.get("Content-Type"), body: await request.text() };
      return Response.json(upload.result);
    });
    const files = [new File(["file"], "note.txt"), new File(["archive"], "skill.zip")];
    assert.deepEqual(await upload.invoke(client.api, files), upload.result);
    const [{ url, init }] = client.requests;
    const headers = new Headers(init.headers);
    assert.equal(url, upload.url);
    assert.equal(init.method, "POST");
    assert.equal(headers.get("Authorization"), null);
    assert.equal(headers.has("Content-Type"), false);
    assert.ok(init.body instanceof FormData);
    assert.deepEqual(init.body.getAll("file"), upload.single ? files.slice(0, 1) : files);
    assert.match(encoded.contentType, /^multipart\/form-data; boundary=/);
    const boundary = encoded.contentType.split("boundary=")[1];
    assert.ok(encoded.body.startsWith(`--${boundary}\r\n`));
    assert.ok(encoded.body.endsWith(`--${boundary}--\r\n`));
    assert.ok(encoded.body.includes('name="file"; filename="note.txt"'));
    if (!upload.single) assert.ok(encoded.body.includes('name="file"; filename="skill.zip"'));
    assert.equal(localStorage.getItem("artex_token"), "expired-token");
    assert.equal(client.cookieWrites.length, 0);
    assert.equal(client.location.pathname, "/function/tasks");
  });
}

for (const [name, invoke] of [
  ["workspace upload", (client) => client.api.workspaceUpload("uploads", [])],
  ["chat upload", (client) => client.api.chatUpload("task", "task-1", [])],
  ["skill upload", (client) => client.api.uploadSkill(new File(["zip"], "skill.zip"))],
  ["blob download", (client) => client.api.workspaceDownload("note.txt")],
  ["JSON request", (client) => client.http("/settings")],
]) {
  test(`${name} retains the backend JSON error without clearing a valid login`, async (t) => {
    const client = apiHarness(t, Response.json({ error: "  缺少 SKILL.md\n" }, { status: 409 }));
    await assert.rejects(invoke(client), (error) => {
      assert.ok(error instanceof client.ApiError);
      assert.equal(error.status, 409);
      return error.message === "缺少 SKILL.md";
    });
    assert.equal(localStorage.getItem("artex_token"), "expired-token");
    assert.equal(client.cookies.get("artex_token"), "expired-token");
    assert.equal(client.cookieWrites.length, 0);
    assert.equal(client.location.pathname, "/function/tasks");
    assert.equal(client.downloads.length, 0);
  });
}

for (const body of ["not JSON", JSON.stringify({ error: "  " }), JSON.stringify({ error: 123 })]) {
  test(`an error without a usable JSON message uses the request status fallback: ${body}`, async (t) => {
    const client = apiHarness(t, new Response(body, { status: 500 }));
    await assert.rejects(client.api.workspaceUpload("uploads", []), (error) => {
      assert.ok(error instanceof client.ApiError);
      assert.equal(error.status, 500);
      return error.message === "POST /workspace/upload?path=uploads: 500";
    });
  });
}

for (const download of [
  {
    name: "workspace",
    invoke: (api) => api.workspaceDownload("folder/report.bin"),
    url: "/api/workspace/download?path=folder%2Freport.bin",
    filename: "report.bin",
  },
  {
    name: "finding export",
    invoke: (api) => api.exportFindings({ format: "csv", scope: "all" }),
    url: "/api/exploration/findings/export?format=csv&scope=all&mode=consolidated&include_originals=false",
    filename: "findings.csv",
  },
  {
    name: "traffic evidence",
    invoke: (api) => api.downloadFindingTrafficBody("finding-1", "binding-1", "response", "task /1"),
    url: "/api/exploration/findings/finding-1/traffic/binding-1/body?side=response&download=1&context_task=task%20%2F1",
    filename: "evidence-binding-1-response.bin",
  },
]) {
  test(`successful ${download.name} download preserves binary data and its filename`, async (t) => {
    t.mock.timers.enable({ apis: ["setTimeout"] });
    const bytes = Uint8Array.from([0, 1, 255, 10, 13]);
    const client = apiHarness(
      t,
      new Response(bytes, {
        headers: {
          "Content-Type": "application/octet-stream",
          "Content-Disposition": 'attachment; filename="findings.csv"',
        },
      }),
    );
    await download.invoke(client.api);
    assert.equal(client.requests[0].url, download.url);
    assert.equal(new Headers(client.requests[0].init.headers).get("Authorization"), null);
    assert.equal(client.blobs.length, 1);
    assert.ok(client.blobs[0] instanceof Blob);
    assert.equal(client.blobs[0].type, "application/octet-stream");
    assert.deepEqual(new Uint8Array(await client.blobs[0].arrayBuffer()), bytes);
    assert.deepEqual(client.downloads, [{ href: "blob:test-1", filename: download.filename }]);
    t.mock.timers.tick(1000);
    assert.deepEqual(client.revoked, ["blob:test-1"]);
    assert.equal(client.cookieWrites.length, 0);
  });
}

test("JSON requests retain headers, JSON content type, response parsing and 204 behavior", async (t) => {
  const client = apiHarness(t, (_url, init) =>
    init.method === "DELETE" ? new Response(null, { status: 204 }) : Response.json({ ok: true }),
  );
  assert.deepEqual(
    await client.http("/settings", {
      method: "POST",
      body: '{"mode":"active"}',
      headers: new Headers({ "X-Request-ID": "1" }),
    }),
    { ok: true },
  );
  const headers = new Headers(client.requests[0].init.headers);
  assert.equal(headers.get("Content-Type"), "application/json");
  assert.equal(headers.get("Authorization"), null);
  assert.equal(headers.get("X-Request-ID"), "1");
  assert.equal(await client.http("/settings", { method: "DELETE" }), undefined);
});

test("a JSON 401 keeps the same session revalidation and unauthorized error contract", async (t) => {
  const client = apiHarness(t, new Response(null, { status: 401 }));
  await assert.rejects(client.http("/settings"), (error) => {
    assert.ok(error instanceof client.ApiError);
    assert.equal(error.status, 401);
    return error.message === "未授权";
  });
  assert.equal(localStorage.getItem("artex_token"), null);
  assert.equal(client.cookies.has("artex_token"), true);
  assert.equal(client.location.pathname, "/login");
});

test("report and tool config retain their text, JSON and void success responses", async (t) => {
  const client = apiHarness(t, (url, init) => {
    if (url.split("?")[0] === "/api/report") return new Response("# Report\n\n原始报告内容");
    return init.method === "PUT" ? new Response(null) : Response.json({ enabled_tools: ["bash"] });
  });
  assert.equal(await client.api.report("task-1"), "# Report\n\n原始报告内容");
  assert.deepEqual(await client.api.interceptGetToolConfig(), { enabled_tools: ["bash"] });
  assert.equal(await client.api.interceptSetToolConfig(["bash"]), undefined);
  const { init } = client.requests[2];
  assert.equal(init.method, "PUT");
  assert.equal(new Headers(init.headers).get("Content-Type"), "application/json");
  assert.deepEqual(JSON.parse(init.body), { enabled_tools: ["bash"] });
});

test("reload recovers verified display data, removes legacy storage, and logout awaits the server", async (t) => {
  let finishLogout;
  const logout = new Promise((resolve) => {
    finishLogout = resolve;
  });
  const client = apiHarness(t, (url) =>
    url === "/api/auth/logout" ? logout : new Response(JSON.stringify({ user: { username: "ARTEX" } })),
  );
  assert.equal((await client.auth.loadSession()).username, "ARTEX");
  assert.equal(localStorage.getItem("artex_token"), null);
  const pending = client.auth.logout();
  assert.equal(client.auth.getCurrentUser().username, "ARTEX");
  finishLogout(new Response(JSON.stringify({ ok: true })));
  await pending;
  assert.equal(client.auth.getCurrentUser(), null);
  assert.equal(
    client.requests.every(({ init }) => init.credentials === "include"),
    true,
  );
  assert.equal(client.cookieWrites.length, 0);
});

test("SSE URLs never expose tokens and default to same origin in production", (t) => {
  const client = apiHarness(t, new Response(null));
  assert.equal(client.sseUrl("/api/logs/stream?since=0"), "/api/logs/stream?since=0");
});

test("development SSE connects directly to backend and never reads legacy JWT storage", (t) => {
  const client = apiHarness(t, new Response(null), true, { NODE_ENV: "development" });
  assert.equal(client.sseUrl("/api/logs/stream"), "http://localhost:8787/api/logs/stream");
});

test("mock mode recovers a display session without real requests", async (t) => {
  const { register } = await import("tsx/esm/api");
  t.after(register());
  const cjs = await import("tsx/cjs/api");
  t.after(cjs.register());
  const client = apiHarness(t, new Response(null), true, { NEXT_PUBLIC_MOCK: "1" });
  assert.equal((await client.auth.loadSession()).username, "ARTEX");
  assert.equal(client.requests.length, 0);
  assert.equal((await client.api.login("ARTEX", "password")).token, "mock-demo");
  await client.auth.logout();
  assert.equal(client.requests.length, 0);
});

test("session revalidation network failure retains typed original 401 without redirect", async (t) => {
  const client = apiHarness(t, (url) => {
    if (url === "/api/auth/session") throw new Error("offline");
    return new Response(null, { status: 401 });
  });
  await assert.rejects(client.http("/settings"), (error) => error instanceof client.ApiError && error.status === 401);
  assert.equal(client.location.pathname, "/function/tasks");
});

test("bootstrap removes an old readable JWT cookie without reissuing it", async (t) => {
  const client = apiHarness(t, new Response(null, { status: 401 }), true, { readableCookie: true });
  assert.equal(await client.auth.loadSession(), null);
  assert.equal(localStorage.getItem("artex_token"), null);
  assert.equal(client.cookies.has("artex_token"), false);
  assert.equal(client.cookieWrites.length, 1);
  assert.match(client.cookieWrites[0], /max-age=0/);
});

test("a cross-tab login during pending failed session revalidation preserves the newer session", async (t) => {
  let finishOldSession;
  const oldSession = new Promise((resolve) => {
    finishOldSession = resolve;
  });
  let sessionReads = 0;
  const client = apiHarness(t, (url) => {
    if (url !== "/api/auth/session") return new Response(null, { status: 401 });
    sessionReads++;
    return sessionReads === 1 ? oldSession : new Response(JSON.stringify({ user: { username: "ARTEX" } }));
  });
  const pending = client.http("/settings");
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(sessionReads, 1);
  localStorage.setItem("artex_session_epoch", "different-tab-new-login");
  finishOldSession(new Response(null, { status: 401 }));
  await assert.rejects(pending, (error) => error.status === 401);
  assert.equal(client.location.pathname, "/function/tasks");
  assert.equal(client.auth.getCurrentUser().username, "ARTEX");
  assert.equal(client.cookieWrites.length, 0);
  assert.equal(localStorage.getItem("artex_session_epoch"), "different-tab-new-login");
});

test("HTTP LAN login and logout work when crypto.randomUUID is unavailable", async (t) => {
  const client = apiHarness(t, new Response(JSON.stringify({ user: { username: "ARTEX" } })));
  replaceProperty(t, crypto, "randomUUID", undefined);
  await client.auth.signedIn();
  const loginEpoch = localStorage.getItem("artex_session_epoch");
  assert.ok(loginEpoch);
  assert.equal(localStorage.getItem("artex_token"), null);
  await client.auth.logout();
  assert.ok(localStorage.getItem("artex_session_epoch"));
  assert.notEqual(localStorage.getItem("artex_session_epoch"), loginEpoch);
  assert.equal(client.auth.getCurrentUser(), null);
});

test("case export selection retains raw IDs and optional originals without leaking filtered scope", async (t) => {
  const client = apiHarness(t, new Response("report"));
  await client.api.exportFindings({
    format: "md-single",
    scope: "selected",
    ids: ["7", "8"],
    includeOriginals: true,
    filters: { task: "other", assetScope: "asset:99" },
  });
  const params = new URL(client.requests[0].url, "https://example.test").searchParams;
  assert.equal(params.get("scope"), "selected");
  assert.equal(params.get("ids"), "7,8");
  assert.equal(params.get("mode"), "consolidated");
  assert.equal(params.get("include_originals"), "true");
  assert.equal(params.has("task_id"), false);
  assert.equal(params.has("asset_scope"), false);
});

test("approval pages serialize trimmed literal search and canonical UTC date filters for both scopes", async (t) => {
  const client = apiHarness(t, () => new Response(JSON.stringify({ items: [], total: 0 })));
  const filter = {
    status: "denied",
    decision_source: "manual",
    q: " https://example.test/a?rate=100%_\\path 😀 ",
    created_from: "2026-10-01",
    created_to: "2026-10-12",
  };
  await client.api.interceptHistoryPage(2, 10, filter);
  await client.api.interceptTaskPage("task-1", 2, 10, filter);
  for (const request of client.requests) {
    const params = new URL(request.url, "https://example.test").searchParams;
    assert.equal(params.get("q"), filter.q.trim());
    assert.equal(params.get("created_from"), filter.created_from);
    assert.equal(params.get("created_to"), filter.created_to);
    assert.equal(params.get("decision_source"), "manual");
    assert.equal(params.get("status"), "denied");
    assert.equal(params.get("page"), "2");
    assert.equal(params.get("size"), "10");
    assert.equal(params.has("from"), false);
    assert.equal(params.has("to"), false);
  }
});
