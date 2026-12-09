import "./dom.mjs";
import { act } from "react";

const { createRoot } = await import("react-dom/client");

export function mount(t) {
  const container = document.createElement("main");
  document.body.append(container);
  const root = createRoot(container);
  t.after(async () => {
    await act(async () => root.unmount());
    container.remove();
  });
  return { container, render: (node) => act(async () => root.render(node)) };
}
