import { loadWebModule } from "./web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const MiB = 1024 * 1024;
function sizedFile(name, size) {
  return Object.defineProperty(new File(["fixture"], name), "size", { value: size });
}
function uploadClient(t) {
  const { api } = loadWebModule("../src/lib/api.ts", import.meta.url);
  const fetch = t.mock.method(globalThis, "fetch", async () => Response.json({ attachments: [] }));
  const forms = t.mock.method(globalThis, "FormData");
  return { api, fetch, forms };
}

export function testUploadLimit(mock) {
  process.env.NEXT_PUBLIC_MOCK = mock ? "1" : "0";
  test(`chat upload rejects combined sizes over 512 MiB before FormData or fetch (mock=${mock})`, async (t) => {
    const { api, forms, fetch } = uploadClient(t);
    for (const sizes of [[512 * MiB + 1], [256 * MiB, 256 * MiB + 1]]) {
      const picked = sizes.map((size, i) => sizedFile(`${i}.apk`, size));
      for (const scope of ["task", "session", "staging"]) {
        await assert.rejects(api.chatUpload(scope, "42", picked), /512 MiB/);
      }
    }
    assert.equal(forms.mock.callCount(), 0);
    assert.equal(fetch.mock.callCount(), 0);
  });

  test(`chat upload lets exactly 512 MiB through (mock=${mock})`, async (t) => {
    const { api, forms, fetch } = uploadClient(t);
    const file = sizedFile("app.apk", 512 * MiB);
    const result = await api.chatUpload("task", "42", [file]);
    if (mock) {
      assert.deepEqual(result.attachments, [
        { name: "app.apk", path: "uploads/app.apk", size: 512 * MiB, abs: "/mock/app.apk" },
      ]);
      assert.equal(forms.mock.callCount(), 0);
      assert.equal(fetch.mock.callCount(), 0);
    } else {
      assert.equal(fetch.mock.callCount(), 1);
      const [url, init] = fetch.mock.calls[0].arguments;
      assert.equal(url, "/api/chat/upload?scope=task&id=42");
      assert.equal(init.method, "POST");
      assert.equal(forms.mock.callCount(), 1);
      assert.equal(init.body, forms.mock.calls[0].result);
      assert.deepEqual([...init.body], [["file", file]]);
    }
  });
}
