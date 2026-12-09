import { fileURLToPath } from "node:url";

// The node:test runner can also be invoked from the repository root.
process.env.TSX_TSCONFIG_PATH = fileURLToPath(new URL("../tsconfig.json", import.meta.url));
const { register } = await import("tsx/cjs/api");
export const { require: loadWebModule } = register({ namespace: "web-tests" });

// Each demo handler initializes its mutable data when the module loads.
export function freshWebModules(t) {
  const scope = register({ namespace: crypto.randomUUID() });
  t.after(scope.unregister);
  return scope.require;
}
