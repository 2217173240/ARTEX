import ts from "typescript";

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";

function matchesAny(attrs, selectorList) {
  return selectorList.split(",").some((raw) => {
    const compound = raw.trim();
    const parts = [...compound.matchAll(/(:not\()?\[([\w-]+)(?:='([^']*)')?\]\)?/g)];
    if (parts.map((m) => m[0]).join("") !== compound) {
      throw new Error(`unsupported selector: ${compound}`);
    }
    return parts.every(([, negated, name, value]) => {
      const has = value === undefined ? name in attrs : attrs[name] === value;
      return negated ? !has : has;
    });
  });
}

function loadUtilsHarness() {
  const source = readFileSync(new URL("./utils.ts", import.meta.url), "utf8");
  let elements = [];
  let onPointerDown = null;
  const mod = { exports: {} };
  runInNewContext(
    ts.transpileModule(source, {
      compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
    }).outputText,
    {
      exports: mod.exports,
      module: mod,
      require: (id) => {
        if (id === "clsx") return { clsx: (...xs) => xs.filter(Boolean).join(" ") };
        if (id === "tailwind-merge") return { twMerge: (s) => s };
        throw new Error(`unexpected require: ${id}`);
      },
      document: {
        documentElement: {},
        addEventListener(type, fn, capture) {
          if (type === "pointerdown" && capture === true) onPointerDown = fn;
        },
        querySelector: (selector) => elements.find((el) => matchesAny(el, selector)) ?? null,
      },
    },
  );
  const { preventDismissUnlessOverlayClick } = mod.exports;
  return {
    blocked(present, { onOverlay = true, slot = "sheet-overlay" } = {}) {
      elements = present;
      onPointerDown();
      const target = { closest: (sel) => (onOverlay && sel === `[data-slot='${slot}']` ? {} : null) };
      let prevented = false;
      preventDismissUnlessOverlayClick(
        { detail: { originalEvent: { target } }, preventDefault: () => (prevented = true) },
        slot,
      );
      return prevented;
    },
  };
}

const sheetTrigger = {
  "aria-haspopup": "dialog",
  "aria-expanded": "true",
  "data-state": "open",
  "data-slot": "button",
};

test("overlay click with nothing open closes sheet and dialog", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([]), false);
  assert.equal(h.blocked([], { slot: "dialog-overlay" }), false);
});

test("outside click not on the overlay never closes", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([], { onOverlay: false }), true);
});

test("overlay click with open Radix Select/listbox only closes the Select", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([{ "data-slot": "select-content", "data-state": "open" }]), true);
  assert.equal(h.blocked([{ role: "listbox", "data-state": "open" }]), true);
});

test("overlay click with open Radix popper only closes it", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([{ "data-radix-popper-content-wrapper": "" }]), true);
});

test("overlay click with open Base UI Combobox only closes the Combobox", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([{ "data-slot": "combobox-content", "data-open": "" }]), true);
  assert.equal(h.blocked([{ "data-slot": "combobox-content", "data-closed": "" }]), false);
});

test("open menu trigger counts as an open popup", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([{ "aria-haspopup": "menu", "aria-expanded": "true", "data-state": "open" }]), true);
});

test("trigger of open sheet/dialog does not block its own overlay close", () => {
  const h = loadUtilsHarness();
  assert.equal(h.blocked([sheetTrigger]), false);
  assert.equal(h.blocked([sheetTrigger], { slot: "dialog-overlay" }), false);
});

test("expanded Collapsible does not block overlay close", () => {
  const h = loadUtilsHarness();
  assert.equal(
    h.blocked([{ "aria-expanded": "true", "data-state": "open", "data-slot": "collapsible-trigger" }]),
    false,
  );
});
