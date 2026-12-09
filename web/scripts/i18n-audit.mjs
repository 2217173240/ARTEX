#!/usr/bin/env node
import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const ts = require("typescript");

const scriptDir = path.dirname(fileURLToPath(import.meta.url));
const root = path.resolve(scriptDir, "../src");
const dictionaryPath = path.join(root, "lib/i18n/en.json");
const dictionary = JSON.parse(fs.readFileSync(dictionaryPath, "utf8"));
const CJK_RE = /[\u4e00-\u9fff]/;

function walk(dir) {
  return fs
    .readdirSync(dir, { withFileTypes: true })
    .flatMap((entry) => (entry.isDirectory() ? walk(path.join(dir, entry.name)) : [path.join(dir, entry.name)]));
}

function isTranslationCall(node, tree) {
  if (!ts.isCallExpression(node)) return false;
  const callee = node.expression.getText(tree);
  return callee === "t" || callee === "uiText" || callee === "tActive" || callee.endsWith(".t");
}

function isInsideTranslationFirstArg(node, tree) {
  let current = node;
  while (current?.parent) {
    if (isTranslationCall(current.parent, tree) && current.parent.arguments[0] === current) {
      return true;
    }
    current = current.parent;
  }
  return false;
}

function isNativeLangOption(node) {
  const parent = node.parent;
  if (!parent || !ts.isJsxElement(parent)) return false;
  const attrs = parent.openingElement.attributes.properties;
  return attrs.some(
    (attr) =>
      ts.isJsxAttribute(attr) &&
      attr.name.text === "lang" &&
      attr.initializer &&
      ts.isStringLiteral(attr.initializer) &&
      /^zh(-CN)?$/i.test(attr.initializer.text),
  );
}

function templateHasCjk(node) {
  if (ts.isNoSubstitutionTemplateLiteral(node)) {
    return CJK_RE.test(node.text);
  }
  if (CJK_RE.test(node.head.text)) return true;
  return node.templateSpans.some((span) => CJK_RE.test(span.literal.text));
}

function extractHardcodedZhLocale(arg) {
  if (!arg) return null;
  if (ts.isStringLiteral(arg) && /^zh(-CN)?$/i.test(arg.text)) {
    return arg.text;
  }
  if (ts.isArrayLiteralExpression(arg)) {
    for (const el of arg.elements) {
      if (ts.isStringLiteral(el) && /^zh(-CN)?$/i.test(el.text)) {
        return el.text;
      }
    }
  }
  return null;
}

function isDateExpression(expr) {
  if (ts.isNewExpression(expr) && ts.isIdentifier(expr.expression) && expr.expression.text === "Date") {
    return true;
  }
  if (ts.isIdentifier(expr) && /(?:^date$|Date$)/.test(expr.text)) {
    return true;
  }
  return false;
}

const missing = [];
const untranslatedMarkup = [];
const untranslatedJsxAttributes = [];
const untranslatedTemplates = [];
const hardcodedLocaleCalls = [];
const englishDictionaryCjk = [];

for (const [key, value] of Object.entries(dictionary)) {
  if (typeof value === "string" && CJK_RE.test(value)) {
    englishDictionaryCjk.push({ key, value });
  }
}

let calls = 0;

for (const filename of walk(root).filter(
  (file) =>
    /\.tsx?$/.test(file) &&
    !file.includes(`${path.sep}mock${path.sep}`) &&
    !file.includes(`${path.sep}i18n${path.sep}`) &&
    !/\.test\.tsx?$/.test(file),
)) {
  const source = fs.readFileSync(filename, "utf8");
  const tree = ts.createSourceFile(
    filename,
    source,
    ts.ScriptTarget.Latest,
    true,
    filename.endsWith(".tsx") ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
  );
  const location = (node) =>
    `${path.relative(root, filename)}:${tree.getLineAndCharacterOfPosition(node.getStart(tree)).line + 1}`;

  function visit(node) {
    // 1. Static t(...) / uiText(...) calls -> key must exist in en.json
    if (isTranslationCall(node, tree) && node.arguments[0]) {
      const arg0 = node.arguments[0];
      if (ts.isStringLiteral(arg0) || ts.isNoSubstitutionTemplateLiteral(arg0)) {
        calls++;
        const key = arg0.text;
        if (CJK_RE.test(key) && !Object.hasOwn(dictionary, key)) {
          missing.push({ location: location(node), key });
        }
      }
    }

    // 2. Untranslated JSX text (allow explicit native autonyms like <option lang="zh-CN">中文</option>)
    if (ts.isJsxText(node) && CJK_RE.test(node.text) && !isNativeLangOption(node)) {
      untranslatedMarkup.push({ location: location(node), text: node.text.trim() });
    }

    // 3. Hardcoded CJK in JSX string attributes (label="...", title="...", placeholder="...", etc.)
    if (ts.isJsxAttribute(node) && node.initializer) {
      const attrName = node.name.getText(tree);
      if (ts.isStringLiteral(node.initializer) && CJK_RE.test(node.initializer.text)) {
        untranslatedJsxAttributes.push({
          location: location(node),
          attribute: attrName,
          text: node.initializer.text,
        });
      } else if (
        ts.isJsxExpression(node.initializer) &&
        node.initializer.expression &&
        (ts.isStringLiteral(node.initializer.expression) ||
          ts.isNoSubstitutionTemplateLiteral(node.initializer.expression)) &&
        CJK_RE.test(node.initializer.expression.text)
      ) {
        untranslatedJsxAttributes.push({
          location: location(node),
          attribute: attrName,
          text: node.initializer.expression.text,
        });
      }
    }

    // 4. Hardcoded CJK in template literal text segments outside t()/uiText()
    if (
      (ts.isTemplateExpression(node) || ts.isNoSubstitutionTemplateLiteral(node)) &&
      !isInsideTranslationFirstArg(node, tree) &&
      templateHasCjk(node)
    ) {
      untranslatedTemplates.push({
        location: location(node),
        text: node.getText(tree).slice(0, 120),
      });
    }

    // 5. Hardcoded locale arguments (.toLocale*("zh-CN"), localeCompare(b, "zh-CN"),
    //    new Intl.*("zh-CN"), array forms ["zh-CN"]), plus bare Date .toLocale*().
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression)) {
      const method = node.expression.name.text;
      if (method === "localeCompare") {
        const zh = extractHardcodedZhLocale(node.arguments[1]);
        if (zh) {
          hardcodedLocaleCalls.push({
            location: location(node),
            method,
            locale: zh,
          });
        }
      } else if (method.startsWith("toLocale")) {
        const zh = extractHardcodedZhLocale(node.arguments[0]);
        if (zh) {
          hardcodedLocaleCalls.push({
            location: location(node),
            method,
            locale: zh,
          });
        } else if (
          node.arguments.length === 0 &&
          (method === "toLocaleDateString" ||
            method === "toLocaleTimeString" ||
            (method === "toLocaleString" && isDateExpression(node.expression.expression)))
        ) {
          hardcodedLocaleCalls.push({
            location: location(node),
            method,
            locale: "(missing active locale argument)",
          });
        }
      }
    }
    if (
      ts.isNewExpression(node) &&
      ts.isPropertyAccessExpression(node.expression) &&
      ts.isIdentifier(node.expression.expression) &&
      node.expression.expression.text === "Intl" &&
      node.arguments &&
      node.arguments.length > 0
    ) {
      const zh = extractHardcodedZhLocale(node.arguments[0]);
      if (zh) {
        hardcodedLocaleCalls.push({
          location: location(node),
          method: `Intl.${node.expression.name.text}`,
          locale: zh,
        });
      }
    }

    ts.forEachChild(node, visit);
  }

  visit(tree);
}

const report = {
  staticTranslationCalls: calls,
  missingDictionaryKeys: missing,
  untranslatedMarkup,
  untranslatedJsxAttributes,
  untranslatedTemplates,
  hardcodedLocaleCalls,
  englishDictionaryCjk,
};

console.log(JSON.stringify(report, null, 2));

const totalViolations =
  missing.length +
  untranslatedMarkup.length +
  untranslatedJsxAttributes.length +
  untranslatedTemplates.length +
  hardcodedLocaleCalls.length +
  englishDictionaryCjk.length;

if (totalViolations > 0) {
  process.exitCode = 1;
}
