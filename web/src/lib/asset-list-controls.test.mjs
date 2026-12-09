import { act, createElement, useLayoutEffect } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { useAssetListControls } = loadWebModule("../hooks/use-asset-list-controls.ts", import.meta.url);

test("asset requests observe page zero on the first render of a new filter, size or asset type", async (t) => {
  const { render } = mount(t);
  const requests = [];
  let controls;
  function Probe() {
    const next = useAssetListControls("company");
    const { tab, query, size, page } = next;
    useLayoutEffect(() => {
      controls = next;
    });
    useLayoutEffect(() => {
      requests.push([tab, query, size, page]);
    }, [tab, query, size, page]);
    return null;
  }
  await render(createElement(Probe));
  await act(async () => controls.setPage(2));
  await act(async () => controls.changeQuery("example"));
  await act(async () => controls.setPage(1));
  await act(async () => controls.changeQuery("example"));
  await act(async () => controls.changeSize(25));
  await act(async () => controls.setPage(3));
  await act(async () => controls.changeSize(25));
  await act(async () => controls.changeTab("ip"));
  assert.deepEqual(requests, [
    ["company", "", 50, 0],
    ["company", "", 50, 2],
    ["company", "example", 50, 0],
    ["company", "example", 50, 1],
    ["company", "example", 25, 0],
    ["company", "example", 25, 3],
    ["ip", "", 25, 0],
  ]);
});
