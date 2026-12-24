import { describe, expect, it } from "vitest";

import en from "../../../lib/i18n/messages/en.json";
import ja from "../../../lib/i18n/messages/ja.json";
import ko from "../../../lib/i18n/messages/ko.json";
import zhTW from "../../../lib/i18n/messages/zh-TW.json";

/**
 * Intro 與 NotFound 多語系 key 對齊檢查
 *
 * 目的：首頁的介紹區塊與 404 頁面在四語系之間必須 key 結構一致，
 * 任何一個語系缺 key 都會讓使用者看到 raw key 或 fallback 語系文字。
 */

/** 一個語系的翻譯 JSON（巢狀物件） */
type Locale = Record<string, unknown>;

/** 把巢狀的翻譯物件攤平成「a.b.c」形式的鍵清單 */
function flattenKeys(obj: Locale, prefix = ""): string[] {
  const keys: string[] = [];
  for (const [key, value] of Object.entries(obj)) {
    const full = prefix ? `${prefix}.${key}` : key;
    if (value && typeof value === "object" && !Array.isArray(value)) {
      keys.push(...flattenKeys(value as Locale, full));
    } else {
      keys.push(full);
    }
  }
  return keys;
}

/** 取出某個 namespace（例如 intro）底下的所有鍵 */
function keysUnder(obj: Locale, namespace: string): string[] {
  return flattenKeys(obj).filter(
    (k) => k === namespace || k.startsWith(`${namespace}.`),
  );
}

/** 要檢查四語系是否一致的 namespace */
const NAMESPACES = ["intro", "notFound"] as const;

/** 已移除、任何語系都不能再出現的鍵或 namespace */
const REMOVED_KEYS = [
  "intro.root.cta",
  "intro.root.cardAppTitle",
  "intro.root.cardAppDesc",
  "intro.root.cardWebTitle",
  "intro.root.cardWebDesc",
  "intro.root.cardLearnMore",
  "intro.web",
  "intro.mobile",
  "notFound.ctaWebApp",
  "notFound.ctaMobileIntro",
];

describe("i18n intro / notFound 四語系 key 對齊", () => {
  const locales = {
    "zh-TW": zhTW as Locale,
    en: en as Locale,
    ja: ja as Locale,
    ko: ko as Locale,
  };

  // spectra-scenario: web-landing / All four locales carry identical intro key structure / keys removed from every locale
  it.each(REMOVED_KEYS)("四個語系都沒有已移除的 %s", (key) => {
    for (const [locale, content] of Object.entries(locales)) {
      expect(keysUnder(content, key), `locale "${locale}"`).toEqual([]);
      expect(keysUnder(content, "intro.root.title")).toEqual([
        "intro.root.title",
      ]);
    }
  });

  for (const ns of NAMESPACES) {
    // spectra-scenario: web-landing / All four locales carry identical intro key structure
    it(`"${ns}" namespace 在四語系之間完全一致`, () => {
      const reference = new Set(keysUnder(locales["zh-TW"], ns));
      expect(reference.size).toBeGreaterThan(0);

      for (const [locale, content] of Object.entries(locales)) {
        const current = new Set(keysUnder(content, ns));
        const missing = [...reference].filter((k) => !current.has(k));
        const extra = [...current].filter((k) => !reference.has(k));

        expect(
          missing,
          `locale "${locale}" 缺少以下 "${ns}" key: ${missing.join(", ")}`,
        ).toEqual([]);
        expect(
          extra,
          `locale "${locale}" 多出以下 "${ns}" key: ${extra.join(", ")}`,
        ).toEqual([]);
      }
    });
  }
});
