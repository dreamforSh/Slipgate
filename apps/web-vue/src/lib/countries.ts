import { i18n } from "../i18n";

/** Upper-case ISO 3166-1 alpha-2 code, or "" for anything else. */
export function normalizeCountry(code: string | null | undefined): string {
  const cc = (code ?? "").trim().toUpperCase();
  return /^[A-Z]{2}$/.test(cc) ? cc : "";
}

/** Intl spells these out at length ("中国香港特别行政区"); exit lists want the short form. */
const SHORT_NAMES: Record<string, Record<string, string>> = {
  "zh-CN": { HK: "香港", MO: "澳门", TW: "台湾" },
  en: { HK: "Hong Kong", MO: "Macao", TW: "Taiwan" },
};

const displayNames = new Map<string, Intl.DisplayNames | null>();

/** Localized country / region name for an alpha-2 code ("JP" -> "日本"); the code itself when unknown. */
export function countryName(code: string | null | undefined): string {
  const cc = normalizeCountry(code);
  if (!cc) return "";
  const locale = i18n.global.locale.value;
  const short = SHORT_NAMES[locale]?.[cc];
  if (short) return short;
  let names = displayNames.get(locale);
  if (names === undefined) {
    try {
      names = new Intl.DisplayNames([locale], { type: "region" });
    } catch {
      names = null;
    }
    displayNames.set(locale, names);
  }
  try {
    return names?.of(cc) ?? cc;
  } catch {
    return cc;
  }
}
