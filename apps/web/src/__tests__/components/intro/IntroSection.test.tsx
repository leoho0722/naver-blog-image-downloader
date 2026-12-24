import { act, render, screen } from "@testing-library/react";
import { createInstance } from "i18next";
import { I18nextProvider, initReactI18next } from "react-i18next";
import { describe, expect, it } from "vitest";

import IntroSection from "../../../components/intro/IntroSection";
import en from "../../../lib/i18n/messages/en.json";
import ja from "../../../lib/i18n/messages/ja.json";
import ko from "../../../lib/i18n/messages/ko.json";
import zhTW from "../../../lib/i18n/messages/zh-TW.json";

/** 四個語系的翻譯內容 */
const MESSAGES = { "zh-TW": zhTW, en, ja, ko };

/** 以指定語系的真實翻譯渲染介紹區塊，回傳 i18n 物件讓測試切換語言 */
async function renderIntroSection(locale: keyof typeof MESSAGES) {
  const i18n = createInstance();
  await i18n.use(initReactI18next).init({
    lng: locale,
    resources: Object.fromEntries(
      Object.entries(MESSAGES).map(([name, translation]) => [
        name,
        { translation },
      ]),
    ),
  });
  render(
    <I18nextProvider i18n={i18n}>
      <IntroSection />
    </I18nextProvider>,
  );
  return i18n;
}

/** 依畫面順序列出指定語系的介紹區塊應該出現的文字 */
function expectedTexts(locale: keyof typeof MESSAGES): string[] {
  const root = MESSAGES[locale].intro.root;
  return [
    root.title,
    root.taglineLine1,
    root.taglineLine2,
    ...[
      root.featureUrl,
      root.featureGrid,
      root.featureBatch,
      root.featureI18n,
    ].flatMap((feature) => [feature.title, feature.desc]),
    root.tech,
  ];
}

/** 確認畫面依序出現這些文字，每一段都在前一段之後 */
function expectTextsInOrder(texts: string[]) {
  let rest = document.body.textContent ?? "";
  for (const text of texts) {
    const index = rest.indexOf(text);
    expect(index, `找不到或順序不對：${text}`).toBeGreaterThanOrEqual(0);
    rest = rest.slice(index + text.length);
  }
}

describe("IntroSection", () => {
  // spectra-scenario: web-landing / Navigate to root renders the landing page
  it("依序顯示標題、兩行說明、四張功能卡與技術說明，標題是第二層", async () => {
    await renderIntroSection("zh-TW");

    expectTextsInOrder(expectedTexts("zh-TW"));
    expect(
      screen.getByRole("heading", { level: 2, name: zhTW.intro.root.title }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
  });

  // spectra-scenario: web-landing / 介紹區塊沒有前往下載器的按鈕
  // spectra-scenario: web-landing / Landing page does not mention the mobile app
  it.each(["zh-TW", "en", "ja", "ko"] as const)(
    "%s 的介紹區塊沒有連結與按鈕，也不提到 App 商店",
    async (locale) => {
      await renderIntroSection(locale);

      expect(screen.queryByRole("link")).not.toBeInTheDocument();
      expect(screen.queryByRole("button")).not.toBeInTheDocument();
      expect(document.body).not.toHaveTextContent(/App Store|Google Play/i);
    },
  );

  // spectra-scenario: web-landing / Language switch updates all landing page text
  it("切換語言後所有文字立即更新", async () => {
    const i18n = await renderIntroSection("zh-TW");

    await act(async () => {
      await i18n.changeLanguage("en");
    });

    expectTextsInOrder(expectedTexts("en"));
    expect(document.body).not.toHaveTextContent(zhTW.intro.root.taglineLine2);
  });
});
