/**
 * Country flag SVGs (assets/flags/3x2, MIT country-flag-icons). Every flag is its own lazy chunk
 * fetched the first time a page shows it; the markup is then cached for the session.
 */
const FLAG_LOADERS = import.meta.glob<string>("../assets/flags/3x2/*.svg", { query: "?raw", import: "default" });

const loaders = new Map(
  Object.entries(FLAG_LOADERS).map(([path, load]) => [path.slice(path.lastIndexOf("/") + 1, -".svg".length), load]),
);
const cache = new Map<string, string>();

/** Whether a flag exists for this upper-case alpha-2 code. */
export function hasFlag(code: string): boolean {
  return loaders.has(code);
}

/** The flag markup when it was already loaded. */
export function cachedFlag(code: string): string | undefined {
  return cache.get(code);
}

/** Loads (once) the flag markup for an upper-case alpha-2 code; null when there is none. */
export async function loadFlag(code: string): Promise<string | null> {
  const hit = cache.get(code);
  if (hit) return hit;
  const load = loaders.get(code);
  if (!load) return null;
  const markup = await load();
  cache.set(code, markup);
  return markup;
}
