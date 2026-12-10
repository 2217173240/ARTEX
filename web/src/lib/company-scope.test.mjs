import { companyScopeRuleError, normalizeCompanyScopeValue, parseCompanyScopeText } from "./company-scope.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("wildcard domain rules strip *. prefix when scoping registrable domains", () => {
  const parsed = parseCompanyScopeText("*.example.com\nhttps://*.Example.Co.Uk/path");
  assert.deepEqual(parsed.errors, []);
  assert.deepEqual(parsed.rules, [
    { kind: "domain", value: "*.example.com" },
    { kind: "domain", value: "https://*.Example.Co.Uk/path" },
  ]);
  assert.equal(normalizeCompanyScopeValue(parsed.rules[0]), "example.com");
  assert.equal(normalizeCompanyScopeValue(parsed.rules[1]), "example.co.uk");
});

test("wildcard IP or malformed wildcard domain is rejected", () => {
  assert.notEqual(companyScopeRuleError({ kind: "domain", value: "*.1.2.3.4" }), "");
  assert.notEqual(companyScopeRuleError({ kind: "domain", value: "api.*.example.com" }), "");
  assert.notEqual(companyScopeRuleError({ kind: "domain", value: "*example.com" }), "");
});
