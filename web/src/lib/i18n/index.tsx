"use client";

import { createContext, type ReactNode, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";

export type Locale = "zh-CN" | "en";
export const LOCALE_STORAGE_KEY = "artex-locale";
let dictionary: Record<string, string> | null = null;
let dictionaryPromise: Promise<Record<string, string>> | null = null;
let activeLocaleState: Locale = "zh-CN";

/** Lazily loads the requested locale dictionary off the default zh-CN critical path. */
export async function loadLocale(locale: Locale): Promise<void> {
  if (locale !== "en" || dictionary !== null) return;
  if (!dictionaryPromise) {
    dictionaryPromise = import("./en.json", { with: { type: "json" } })
      .then((mod) => {
        const loaded: Record<string, string> = mod.default;
        dictionary = loaded;
        return loaded;
      })
      .catch((err) => {
        dictionaryPromise = null;
        throw err;
      });
  }
  await dictionaryPromise;
}

/** Returns the active UI locale tag ("zh-CN" or "en") for date/number formatting outside hooks. */
export function getActiveLocale(): Locale {
  if (typeof document !== "undefined") {
    const lang = document.documentElement?.lang;
    if (lang === "en" || lang === "zh-CN") return lang;
  }
  return activeLocaleState;
}

/** Translates application-owned UI text outside React hooks using the active locale. */
export function tActive(text: string, params?: Record<string, string | number | null | undefined>): string {
  return translate(getActiveLocale(), text, params);
}

/** Only call with application-owned UI text. Evidence and user content stay verbatim. */
export function translate(
  locale: Locale,
  text: string,
  params?: Record<string, string | number | null | undefined>,
): string {
  const translated = locale === "en" ? (dictionary?.[text] ?? text) : text;
  return params
    ? translated.replace(/\{(\w+)\}/g, (match, key: string) =>
        Object.hasOwn(params, key) ? String(params[key]) : match,
      )
    : translated;
}

const I18nContext = createContext({
  locale: "zh-CN" as Locale,
  setLocale: (_locale: Locale) => {
    /* Default context retains Chinese outside the provider. */
  },
  t: (text: string, params?: Record<string, string | number | null | undefined>) => translate("zh-CN", text, params),
});

function applyActiveLocale(next: Locale) {
  activeLocaleState = next;
  if (typeof document !== "undefined" && document.documentElement) {
    document.documentElement.lang = next;
  }
}

export function I18nProvider({ children }: { children: ReactNode }) {
  // The server and initial client render both use Chinese; preferences load after hydration.
  const [locale, updateLocale] = useState<Locale>("zh-CN");
  const requestedLocaleRef = useRef<Locale>("zh-CN");
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    try {
      const stored = localStorage.getItem(LOCALE_STORAGE_KEY);
      // Accept the original fork's Zustand persistence format as well as a plain locale.
      const saved = stored?.startsWith("{") ? JSON.parse(stored).state?.locale : stored;
      const target: Locale | null = saved === "en" ? "en" : saved === "zh-CN" || saved === "zh" ? "zh-CN" : null;
      if (target) {
        requestedLocaleRef.current = target;
        if (target === "en" && dictionary === null) {
          applyActiveLocale("zh-CN");
          void loadLocale("en")
            .then(() => {
              if (mountedRef.current && requestedLocaleRef.current === "en") {
                applyActiveLocale("en");
                updateLocale("en");
              }
            })
            .catch(() => {
              /* Retain Chinese fallback if dictionary chunk fails to load. */
            });
        } else {
          applyActiveLocale(target);
          updateLocale(target);
        }
      } else {
        applyActiveLocale("zh-CN");
      }
    } catch {
      applyActiveLocale("zh-CN");
      // Storage can be unavailable or contain malformed data; retain the default.
    }
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const setLocale = useCallback((next: Locale) => {
    requestedLocaleRef.current = next;
    try {
      localStorage.setItem(LOCALE_STORAGE_KEY, next);
    } catch {
      /* In-memory switching still works. */
    }
    if (next === "en" && dictionary === null) {
      void loadLocale("en")
        .then(() => {
          if (mountedRef.current && requestedLocaleRef.current === "en") {
            applyActiveLocale("en");
            updateLocale("en");
          }
        })
        .catch(() => {
          /* Retain Chinese fallback if dictionary chunk fails to load. */
        });
      return;
    }
    applyActiveLocale(next);
    updateLocale(next);
  }, []);
  const value = useMemo(
    () => ({
      locale,
      setLocale,
      t: (text: string, params?: Record<string, string | number | null | undefined>) => translate(locale, text, params),
    }),
    [locale, setLocale],
  );
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n() {
  return useContext(I18nContext);
}
