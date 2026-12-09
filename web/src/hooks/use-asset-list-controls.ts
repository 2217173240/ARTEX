import { useState } from "react";

export function useAssetListControls<T extends string>(initialTab: T) {
  const [tab, setTab] = useState(initialTab);
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(0);
  const [size, setSize] = useState(50);

  function changeTab(next: T) {
    setTab(next);
    setQuery("");
    setPage(0);
  }
  function changeQuery(next: string) {
    if (next === query) return;
    setQuery(next);
    setPage(0);
  }
  function changeSize(next: number) {
    if (next === size) return;
    setSize(next);
    setPage(0);
  }
  return { tab, query, page, size, setPage, changeTab, changeQuery, changeSize };
}
