import { packetLines, selectedPacketText } from "./http-packet-selection.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("packet offsets preserve CRLF, LF, lone CR, empty rows and trailing endings", () => {
  assert.deepEqual(packetLines("a\r\n\nb\rc\n"), [
    { text: "a", start: 0 },
    { text: "", start: 3 },
    { text: "b", start: 4 },
    { text: "c", start: 6 },
    { text: "", start: 8 },
  ]);
  assert.deepEqual(packetLines(""), [{ text: "", start: 0 }]);
});

test("missing or collapsed selection leaves native copy alone", () => {
  assert.equal(selectedPacketText(null, "abc", null), null);
  assert.equal(selectedPacketText(null, "abc", { isCollapsed: true }), null);
});
