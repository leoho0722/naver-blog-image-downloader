import { describe, expect, it } from "vitest";

import en from "../../../lib/i18n/messages/en.json";
import ja from "../../../lib/i18n/messages/ja.json";
import ko from "../../../lib/i18n/messages/ko.json";
import zhTW from "../../../lib/i18n/messages/zh-TW.json";

/**
 * Privacy 多語系 key 對齊檢查
 *
 * 目的：隱私政策在四語系之間的 key 結構必須完全一致，
 * 任何語系缺 key 都會讓使用者看到 raw key 或 fallback 語系文字。
 * 另外 sections 陣列的長度與 id 順序必須完全相同，避免跨語系對照錯位。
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

/** 取出某個 namespace（例如 privacy）底下的所有鍵 */
function keysUnder(obj: Locale, namespace: string): string[] {
  return flattenKeys(obj).filter(
    (k) => k === namespace || k.startsWith(`${namespace}.`),
  );
}

/** 隱私政策翻譯裡的一個段落 */
interface PrivacySection {
  /** 段落的識別碼，四個語系的順序必須相同 */
  id: string;
  /** 段落標題 */
  title: string;
  /** 段落內文：一段文字，或分成多段的文字清單 */
  body: string | string[];
}

/** 取出某個語系隱私政策的段落清單 */
function getSections(locale: Locale): PrivacySection[] {
  const privacy = locale.privacy as { sections: PrivacySection[] };
  return privacy.sections;
}

describe("i18n privacy 四語系 key 對齊", () => {
  const locales = {
    "zh-TW": zhTW as unknown as Locale,
    en: en as unknown as Locale,
    ja: ja as unknown as Locale,
    ko: ko as unknown as Locale,
  };

  it("privacy namespace 在四語系之間完全一致（忽略 sections 內部 body 陣列差異）", () => {
    // sections 本身是陣列，flattenKeys 會把它當葉節點；
    // 扁平化時會忽略 body 陣列內部差異，這裡只需比對「非 sections 子樹」的 key 集合
    // 以及 contact.* 等物件子樹即可。
    const buildNonSectionKeys = (loc: Locale) =>
      new Set(
        keysUnder(loc, "privacy").filter(
          (k) => !k.startsWith("privacy.sections"),
        ),
      );

    const reference = buildNonSectionKeys(locales["zh-TW"]);
    expect(reference.size).toBeGreaterThan(0);

    for (const [locale, content] of Object.entries(locales)) {
      const current = buildNonSectionKeys(content);
      const missing = [...reference].filter((k) => !current.has(k));
      const extra = [...current].filter((k) => !reference.has(k));

      expect(
        missing,
        `locale "${locale}" 缺少以下 "privacy" key: ${missing.join(", ")}`,
      ).toEqual([]);
      expect(
        extra,
        `locale "${locale}" 多出以下 "privacy" key: ${extra.join(", ")}`,
      ).toEqual([]);
    }
  });

  it("privacy.sections 陣列長度四語系相同", () => {
    const reference = getSections(locales["zh-TW"]).length;
    expect(reference).toBeGreaterThan(0);

    for (const [locale, content] of Object.entries(locales)) {
      const length = getSections(content).length;
      expect(length, `locale "${locale}" sections 長度不符`).toBe(reference);
    }
  });

  it("privacy.sections 各 index 的 id 四語系完全一致", () => {
    const referenceIds = getSections(locales["zh-TW"]).map((s) => s.id);

    for (const [locale, content] of Object.entries(locales)) {
      const ids = getSections(content).map((s) => s.id);
      expect(ids, `locale "${locale}" sections id 順序或值不符 zh-TW`).toEqual(
        referenceIds,
      );
    }
  });

  it("每個 section 都有 title 且 body 為字串或字串陣列", () => {
    for (const [locale, content] of Object.entries(locales)) {
      const sections = getSections(content);
      for (const [index, section] of sections.entries()) {
        expect(
          typeof section.title === "string" && section.title.length > 0,
          `locale "${locale}" sections[${index}] (id=${section.id}) title 不是非空字串`,
        ).toBe(true);

        const bodyValid =
          typeof section.body === "string"
            ? section.body.length > 0
            : Array.isArray(section.body) &&
              section.body.every((p) => typeof p === "string" && p.length > 0);
        expect(
          bodyValid,
          `locale "${locale}" sections[${index}] (id=${section.id}) body 必須為非空字串或非空字串陣列`,
        ).toBe(true);
      }
    }
  });
});

/** 檢查隱私政策內容時，一個語系需要的資料。 */
interface PrivacyContentCase {
  /** 語系代碼，用來當測試名稱。 */
  locale: string;
  /** 這個語系的翻譯。 */
  messages: Locale;
  /** 這個語系「使用 AI 解析」開關的文字；政策裡要用同一句，使用者才對得起來。 */
  aiParserLabel: string;
  /** 只存在於已停止維護的行動版 App 的說法（匿名裝置識別碼、解除安裝 App、App 設定），政策裡不能出現。 */
  mobileOnlyPhrases: string[];
  /** 這個語系寫明「內容可能在 EU/EEA 以外的地區處理」的片語。 */
  outsideRegionPhrase: string;
  /** 這個語系寫明「沒有開啟 AI 解析就不會傳送」的片語。 */
  notSentWhenOffPhrase: string;
  /** 這個語系寫明「請求會經過離使用者較近的節點」的片語。 */
  nearbyEdgePhrase: string;
  /** 這個語系寫明「節點可能不在後端所在的 AWS 區域」的片語。 */
  edgeOutsideRegionPhrase: string;
  /** 這個語系寫明「擷取與打包仍在維運者選定的 AWS 區域執行」的片語。 */
  processingRegionPhrase: string;
}

/** 四個語系的檢查資料；行動版的說法用完整的片語，避免誤擋現有內容裡正常的字詞。 */
const PRIVACY_CONTENT_CASES: PrivacyContentCase[] = [
  {
    locale: "zh-TW",
    messages: zhTW as unknown as Locale,
    aiParserLabel: zhTW.blogInputAiPhotoParser,
    mobileOnlyPhrases: ["裝置識別碼", "解除安裝", "App 設定"],
    outsideRegionPhrase: "可能在 EU/EEA 以外的地區",
    notSentWhenOffPhrase: "未開啟時不會傳送",
    nearbyEdgePhrase: "經過離您較近的 CloudFront 節點",
    edgeOutsideRegionPhrase: "節點可能不在後端所在的 AWS 區域",
    processingRegionPhrase: "擷取與打包仍在維運者選定的 AWS 區域中執行",
  },
  {
    locale: "en",
    messages: en as unknown as Locale,
    aiParserLabel: en.blogInputAiPhotoParser,
    mobileOnlyPhrases: [
      "device identifier",
      "device ID",
      "uninstall",
      "app settings",
    ],
    outsideRegionPhrase: "may be processed outside the EU/EEA",
    notSentWhenOffPhrase: "nothing is sent when the option is off",
    nearbyEdgePhrase: "pass through a CloudFront edge location near you",
    edgeOutsideRegionPhrase:
      "may be outside the AWS region where the backend runs",
    processingRegionPhrase:
      "Fetching and packaging still run in the AWS region chosen by the project maintainer",
  },
  {
    locale: "ja",
    messages: ja as unknown as Locale,
    aiParserLabel: ja.blogInputAiPhotoParser,
    mobileOnlyPhrases: [
      "デバイス識別子",
      "端末識別子",
      "アンインストール",
      "アプリの設定",
    ],
    outsideRegionPhrase: "EU/EEA 域外（米国を含む）で処理されることがあります",
    notSentWhenOffPhrase: "オフのときは送信されません",
    nearbyEdgePhrase: "お近くの CloudFront のエッジロケーションを経由します",
    edgeOutsideRegionPhrase:
      "バックエンドのある AWS リージョンの外にある場合があります",
    processingRegionPhrase:
      "取得とパッケージ化の処理は、引き続きプロジェクト運営者が選択した AWS リージョンで実行されます",
  },
  {
    locale: "ko",
    messages: ko as unknown as Locale,
    aiParserLabel: ko.blogInputAiPhotoParser,
    mobileOnlyPhrases: ["기기 식별자", "앱을 삭제", "앱 삭제", "앱 설정"],
    outsideRegionPhrase: "EU/EEA 이외의 지역(미국 포함)에서 처리될 수 있습니다",
    notSentWhenOffPhrase: "옵션을 끄면 전송되지 않습니다",
    nearbyEdgePhrase: "가까운 CloudFront 엣지 로케이션을 거칩니다",
    edgeOutsideRegionPhrase: "백엔드가 있는 AWS 리전 밖에 있을 수 있습니다",
    processingRegionPhrase:
      "수집과 패키징은 계속 프로젝트 운영자가 선택한 AWS 리전에서 실행됩니다",
  },
];

/** 規格列出的必要章節。 */
const REQUIRED_SECTION_IDS = [
  "dataCollection",
  "dataUsage",
  "thirdParty",
  "dataTransfer",
  "retention",
  "security",
  "userRights",
  "children",
  "legalBasis",
  "changes",
];

/** Anthropic 資料處理附約全文的網址。 */
const DATA_PROCESSING_ADDENDUM_URL =
  "https://www.anthropic.com/legal/data-processing-addendum";

/** 取出某個語系裡指定的章節；找不到就讓測試直接失敗。 */
function sectionOf(messages: Locale, sectionId: string): PrivacySection {
  const section = getSections(messages).find(({ id }) => id === sectionId);
  if (!section) throw new Error(`找不到章節 ${sectionId}`);
  return section;
}

/** 取出某個語系裡指定章節的內文，一律整理成段落清單。 */
function paragraphsOf(messages: Locale, sectionId: string): string[] {
  const section = sectionOf(messages, sectionId);
  return Array.isArray(section.body) ? section.body : [section.body];
}

describe("隱私政策的必要內容", () => {
  // spectra-scenario: web-privacy-policy / All required section ids present
  it("zh-TW 的章節涵蓋規格列出的每一項", () => {
    const ids = getSections(zhTW as unknown as Locale).map(({ id }) => id);

    expect(ids).toEqual(expect.arrayContaining(REQUIRED_SECTION_IDS));
  });

  // spectra-scenario: web-privacy-policy / No mobile-only data practice is claimed
  it.each(PRIVACY_CONTENT_CASES)(
    "$locale 沒有宣稱只存在於行動版 App 的資料蒐集",
    ({ messages, mobileOnlyPhrases }) => {
      const text = getSections(messages)
        .flatMap(({ id }) => paragraphsOf(messages, id))
        .join("\n")
        .toLowerCase();

      const forbidden = [
        "Firebase",
        "Crashlytics",
        "Firestore",
        ...mobileOnlyPhrases,
      ];
      expect(
        forbidden.filter((phrase) => text.includes(phrase.toLowerCase())),
      ).toEqual([]);
    },
  );

  // spectra-scenario: web-privacy-policy / Third-party list matches the surviving stack
  it.each(PRIVACY_CONTENT_CASES)(
    "$locale 的第三方服務列出 AWS、Naver 與 Anthropic，並寫明 Anthropic 依哪些條款處理資料",
    ({ messages, aiParserLabel }) => {
      const text = paragraphsOf(messages, "thirdParty").join("\n");

      for (const expected of [
        "AWS Lambda",
        "S3",
        "Naver",
        "Anthropic",
        aiParserLabel,
        "Commercial Terms of Service",
        "Data Processing Addendum",
      ]) {
        expect(text).toContain(expected);
      }
      expect(text).not.toContain("Google LLC");
      expect(text).not.toContain("Firebase");
    },
  );

  // spectra-scenario: web-privacy-policy / 資料用途把 Anthropic 的資料處理指到第三方服務章節
  it.each(PRIVACY_CONTENT_CASES)(
    "$locale 的資料用途把 Anthropic 指到第三方服務章節，不讓人以為要看它的隱私政策",
    ({ messages }) => {
      const anthropicParagraphs = paragraphsOf(messages, "dataUsage").filter(
        (paragraph) => paragraph.includes("Anthropic"),
      );

      expect(anthropicParagraphs).toHaveLength(1);
      // 標題要連同引號一起找：這句話的主詞也是「第三方服務」，只找標題文字一定找得到
      const { title } = sectionOf(messages, "thirdParty");
      expect(anthropicParagraphs[0]).toMatch(
        new RegExp(`「${title}」|"${title}"`),
      );
    },
  );

  // spectra-scenario: web-privacy-policy / 寫出傳送到 Anthropic 的保障措施
  it.each(PRIVACY_CONTENT_CASES)(
    "$locale 的跨境資料傳輸分別寫出 Anthropic 與 AWS 的保障措施，各剛好一段",
    ({
      messages,
      aiParserLabel,
      outsideRegionPhrase,
      notSentWhenOffPhrase,
    }) => {
      const paragraphs = paragraphsOf(messages, "dataTransfer");

      const anthropicParagraphs = paragraphs.filter((paragraph) =>
        paragraph.includes(DATA_PROCESSING_ADDENDUM_URL),
      );
      expect(anthropicParagraphs).toHaveLength(1);
      for (const expected of [
        "Anthropic",
        "Data Processing Addendum",
        "Standard Contractual Clauses",
        "SCC",
        aiParserLabel,
        outsideRegionPhrase,
      ]) {
        expect(anthropicParagraphs[0]).toContain(expected);
      }
      expect(paragraphs.join("\n")).toContain(notSentWhenOffPhrase);

      const awsParagraphs = paragraphs.filter((paragraph) =>
        paragraph.includes("Amazon Web Services"),
      );
      expect(awsParagraphs).toHaveLength(1);
      expect(awsParagraphs[0]).toContain("SCC");
      expect(awsParagraphs[0]).not.toContain("Anthropic");
    },
  );

  // spectra-scenario: web-privacy-policy / 說明 CloudFront 的處理地區
  it.each(PRIVACY_CONTENT_CASES)(
    "$locale 寫明網站與 API 經由 CloudFront，以及節點與處理的地區",
    ({
      messages,
      nearbyEdgePhrase,
      edgeOutsideRegionPhrase,
      processingRegionPhrase,
    }) => {
      expect(paragraphsOf(messages, "thirdParty").join("\n")).toContain(
        "Amazon CloudFront",
      );

      const edgeParagraphs = paragraphsOf(messages, "dataTransfer").filter(
        (paragraph) => paragraph.includes("CloudFront"),
      );
      expect(edgeParagraphs).toHaveLength(1);
      for (const expected of [
        nearbyEdgePhrase,
        edgeOutsideRegionPhrase,
        processingRegionPhrase,
      ]) {
        expect(edgeParagraphs[0]).toContain(expected);
      }
    },
  );
});
