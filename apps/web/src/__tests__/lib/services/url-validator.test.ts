import { describe, expect, it } from "vitest";

import sharedBlogUrlCases from "../../../../../../contracts/job/blog_urls.json";
import { isValid, normalize } from "../../../lib/services/url-validator";

/** 只在網頁端測試的網址案例，預期結果直接寫成 true 或 false。 */
interface UrlCase {
  /** 要交給 isValid 的網址，原樣照寫（包含前後空白、特殊字元）。 */
  url: string;
  /** 預期結果：true 表示是單篇文章網址，false 表示不是。 */
  want: boolean;
  /** 這筆案例的來源與想說明的事。 */
  note: string;
}

/**
 * 共用檔 contracts/job/blog_urls.json 裡的一筆網址案例。
 * Python 後端、Go 後端與網頁的測試都讀同一份檔案，三邊對同一個 input 都必須得到一樣的判斷。
 */
interface SharedBlogUrlCase {
  /** 要交給 isValid 檢查的網址字串，原樣照寫，可能含前後空白或控制字元。 */
  input: string;
  /** 接受時的正規網址；拒絕時是 null。網頁的 isValid 只需要判斷它是不是 null。 */
  normalized: string | null;
  /** 英文短句，說明這筆案例測的是哪一條規則。 */
  note: string;
}

/**
 * 共用的網址案例清單。Vite 會把 JSON 直接轉成物件，所以這裡 import 後就能用，不需要自己讀檔。
 */
const SHARED_BLOG_URL_CASES: SharedBlogUrlCase[] = sharedBlogUrlCases.cases;

/**
 * 只留在網頁端的案例：字串裡有落單的代理字元（U+D800 到 U+DFFF 單獨出現）。
 * 這種字串不放進共用檔，因為經 JSON 傳到 Go 時，Go 會把它換成 U+FFFD，三邊收到的字串就不一樣了。
 */
const WEB_ONLY_CASES: UrlCase[] = [
  {
    url: "https://blog.naver.com/\uD800/12345",
    want: false,
    note: "部落格 ID 是落單的代理字元，不是合法的字元",
  },
];

describe("url-validator", () => {
  describe("isValid", () => {
    it("共用檔至少有一筆案例，避免空檔讓測試空跑", () => {
      expect(SHARED_BLOG_URL_CASES.length).toBeGreaterThan(0);
    });

    // spectra-scenario: web-app-foundation / Valid desktop URL
    // spectra-scenario: web-app-foundation / Invalid URL rejected
    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article
    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article / article URL forms
    // spectra-scenario: web-app-foundation / Check the validator against the shared cases
    // spectra-scenario: photo-jobs / Every implementation agrees on the shared cases
    // spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling
    // spectra-scenario: photo-jobs / Reject a URL that is not a single article or uses an unusual spelling / rejected URLs that an implementation accepted before this rule was shared
    it.each(SHARED_BLOG_URL_CASES)("isValid 與共用檔一致：$note", (item) => {
      expect(isValid(item.input), `網址：${item.input}`).toBe(
        item.normalized !== null,
      );
    });

    it.each(WEB_ONLY_CASES)(
      "isValid 的規則邊界（預期 $want）：$note",
      ({ url, want }) => {
        expect(isValid(url), `網址：${url}`).toBe(want);
      },
    );

    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article
    it("任何字串都不丟例外，包含格式錯誤的 % 跳脫與落單的代理字元", () => {
      const inputs = [
        "",
        "%",
        "\u0000",
        "\uD800",
        "https://",
        "https://%",
        "https://blog.naver.com/%ZZ/12345",
        "https://blog.naver.com/%E0%A4%A/12345",
        "https://blog.naver.com/user?logNo=%E0%A4%A",
        "https://blog.naver.com/user/12345?%=%",
        "https://blog.naver.com/\uDC00/12345",
        "%".repeat(5000),
        `https://blog.naver.com/${"%E0".repeat(500)}`,
        " ".repeat(100_000),
        "a".repeat(1_000_000),
      ];

      for (const input of inputs) {
        expect(() => isValid(input)).not.toThrow();
        expect(isValid(input)).toBe(false);
      }
    });
  });

  describe("normalize", () => {
    // spectra-scenario: web-app-foundation / Valid mobile URL normalized
    it("converts mobile URL to desktop", () => {
      expect(normalize("https://m.blog.naver.com/user/12345")).toBe(
        "https://blog.naver.com/user/12345",
      );
    });

    it("keeps desktop URL unchanged", () => {
      const url = "https://blog.naver.com/user/12345";
      expect(normalize(url)).toBe(url);
    });
  });
});
