export interface SearchShortcutEventLike {
  key: string;
  metaKey: boolean;
  ctrlKey: boolean;
  defaultPrevented: boolean;
  isComposing?: boolean;
  keyCode?: number;
}

export function isSearchShortcut(e: SearchShortcutEventLike): boolean {
  return e.key === "j" && (e.metaKey || e.ctrlKey) && !e.defaultPrevented && !e.isComposing && e.keyCode !== 229;
}

export function isEditableShortcutTarget(target: EventTarget | null): boolean {
  if (typeof HTMLElement === "undefined" || !(target instanceof HTMLElement)) {
    return false;
  }
  return target.isContentEditable || target.matches("input, textarea, select");
}
