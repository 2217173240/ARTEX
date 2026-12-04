const SAME_ORIGIN_IMAGE_PATH = /^\/(?:api|uploads)\//;

/**
 * Returns a normalized same-origin path when a Markdown image URL points to
 * `/api/` or `/uploads/` on the console's own origin; returns `undefined` for
 * external hosts, protocol-relative URLs, backslashes, credentials, encoded
 * path separators, or non-`/api/`/`/uploads/` paths so off-origin beacons are
 * never auto-fetched.
 */
export function sameOriginImageSrc(src: string | undefined, origin: string | undefined): string | undefined {
  if (!src || src.includes("\\")) {
    return undefined;
  }
  const base = origin ?? "http://origin.invalid";
  let url: URL;
  try {
    url = new URL(src, base);
  } catch {
    return undefined;
  }
  if (
    url.origin !== new URL(base).origin ||
    url.username !== "" ||
    url.password !== "" ||
    !SAME_ORIGIN_IMAGE_PATH.test(url.pathname) ||
    /%(?:2f|5c)/i.test(url.pathname)
  ) {
    return undefined;
  }
  return url.pathname + url.search + url.hash;
}

/**
 * Returns `raw` as an `http:` or `https:` URL string safe for clickable links,
 * or `undefined` for dangerous or unparseable schemes (`javascript:`, `data:`,
 * relative fragments, etc.).
 */
export function httpHref(raw: string | undefined): string | undefined {
  if (!raw) {
    return undefined;
  }
  try {
    const url = new URL(raw);
    if (url.protocol === "http:" || url.protocol === "https:") {
      return url.toString();
    }
  } catch {
    return undefined;
  }
  return undefined;
}
