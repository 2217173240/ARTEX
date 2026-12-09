#!/usr/bin/env node
// Deterministic zero-dependency Go <-> TS DTO contract checker.
// Parses exported *DTO structs in ../server/dto.go and verifies every non-omitted
// json:"..." field exists in the mapped TypeScript interface in src/lib/types.ts.
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const webDir = path.resolve(scriptDir, "..");
const repoDir = path.resolve(webDir, "..");

const goDtoPath = path.join(repoDir, "server", "dto.go");
const tsTypesPath = path.join(webDir, "src", "lib", "types.ts");

// Explicit canonical mapping between Go DTO structs in server/dto.go
// and TypeScript interfaces in web/src/lib/types.ts.
const DTO_MAP = {
  TaskDTO: "Task",
  FindingSeverityDTO: "FindingSeverityCounts",
  TokenTotalDTO: "TokenTotal",
  TrafficExchangeDTO: "TrafficExchange",
  TaskNodeDTO: "TaskNode",
  GoalDTO: "TaskGoal",
  ConstraintDTO: "TaskConstraint",
  EdgeDTO: "Edge",
  CoverageAssetRefDTO: "CoverageAssetRef",
  FindingDTO: "Finding",
  FindingAssetDTO: "FindingAsset",
  ActivityDTO: "Activity",
  AgentDTO: "Agent",
  LLMProfileDTO: "LLMProfile",
};

function extractBlock(source, startIndex) {
  let depth = 0;
  let started = false;
  for (let i = startIndex; i < source.length; i++) {
    const ch = source[i];
    if (ch === "{") {
      depth++;
      started = true;
    } else if (ch === "}") {
      depth--;
      if (started && depth === 0) {
        return source.slice(startIndex + 1, i);
      }
    }
  }
  return "";
}

function parseGoDTOStructs(goSource) {
  const structs = new Map();
  const re = /^type\s+([A-Z]\w*DTO)\s+struct\s*\{/gm;
  let match = re.exec(goSource);
  while (match !== null) {
    const name = match[1];
    const openBraceIdx = match.index + match[0].length - 1;
    const body = extractBlock(goSource, openBraceIdx);
    const fields = [];
    for (const rawLine of body.split("\n")) {
      const line = rawLine.trim();
      if (!line || line.startsWith("//")) continue;
      const tagMatch = line.match(/`[^`]*json:"([^"]+)"[^`]*`/);
      if (!tagMatch) continue;
      const [jsonName] = tagMatch[1].split(",");
      if (!jsonName || jsonName === "-") continue;
      fields.push(jsonName);
    }
    structs.set(name, fields);
    match = re.exec(goSource);
  }
  return structs;
}

function parseTsInterfaces(tsSource) {
  const interfaces = new Map();
  const re = /^export\s+interface\s+(\w+)(?:\s+extends\s+[^{]+)?\s*\{/gm;
  let match = re.exec(tsSource);
  while (match !== null) {
    const name = match[1];
    const openBraceIdx = match.index + match[0].length - 1;
    const body = extractBlock(tsSource, openBraceIdx);
    const fields = new Set();
    let nestedDepth = 0;
    for (const rawLine of body.split("\n")) {
      const stripped = rawLine.replace(/\/\/.*$/, "").trim();
      if (!stripped) continue;
      if (nestedDepth === 0) {
        const propMatch = stripped.match(/^([A-Za-z_][A-Za-z0-9_]*)\??\s*:/);
        if (propMatch) fields.add(propMatch[1]);
      }
      for (const ch of stripped) {
        if (ch === "{") nestedDepth++;
        else if (ch === "}") nestedDepth = Math.max(0, nestedDepth - 1);
      }
    }
    interfaces.set(name, fields);
    match = re.exec(tsSource);
  }
  return interfaces;
}

const goSource = readFileSync(goDtoPath, "utf8");
const tsSource = readFileSync(tsTypesPath, "utf8");

const goStructs = parseGoDTOStructs(goSource);
const tsInterfaces = parseTsInterfaces(tsSource);

const failures = [];
let checkedFields = 0;

// 1. Ensure no new exported *DTO struct in server/dto.go goes unmapped.
for (const goName of goStructs.keys()) {
  if (!Object.hasOwn(DTO_MAP, goName)) {
    failures.push(`Unmapped Go DTO struct in server/dto.go: ${goName}`);
  }
}

// 2. Verify every mapped Go DTO struct and every non-omitted JSON field exists in TS.
for (const [goName, tsName] of Object.entries(DTO_MAP)) {
  const goFields = goStructs.get(goName);
  if (!goFields) {
    failures.push(`Mapped Go DTO struct missing from server/dto.go: ${goName}`);
    continue;
  }
  const tsFields = tsInterfaces.get(tsName);
  if (!tsFields) {
    failures.push(`Mapped TS interface missing from web/src/lib/types.ts: ${tsName} (for ${goName})`);
    continue;
  }
  for (const field of goFields) {
    checkedFields++;
    if (!tsFields.has(field)) {
      failures.push(`Drift: ${goName} json:"${field}" is missing from TS interface ${tsName}`);
    }
  }
}

if (failures.length > 0) {
  console.error("[check-dto-contract] FAILED:");
  for (const item of failures) {
    console.error(`  - ${item}`);
  }
  process.exit(1);
}

console.log(
  JSON.stringify({
    status: "PASS",
    checkedDTOs: Object.keys(DTO_MAP).length,
    checkedFields,
  }),
);
