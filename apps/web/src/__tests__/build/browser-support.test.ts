import { readFileSync } from "node:fs";

import { build, resolveConfig, type Rolldown } from "vite";
import { describe, expect, it } from "vitest";

/** 網站自己的建置設定檔，路徑從 apps/web 起算。 */
const CONFIG_FILE = "./vite.config.ts";

/** 定義色彩 token 的樣式檔，路徑從 apps/web 起算。 */
const STYLESHEET_FILE = "./src/index.css";

/** 規格寫明的最低瀏覽器版本；要調整時，spec 與 browser-targets.ts 一起改。 */
const SPECIFIED_BROWSERS = [
  "chrome111",
  "edge111",
  "firefox128",
  "safari16.4",
  "ios16.4",
];

/**
 * 以網站自己的建置設定檔打包 index.css，回傳輸出的 CSS 文字。
 * 只改兩件事：指定輸入檔，以及只在記憶體裡產生、不寫檔。
 * 其他設定都照網站的，之後有人改了會影響輸出的設定（例如 cssTarget、cssMinify），這裡也看得到。
 */
async function buildStylesheet(): Promise<string> {
  const result = (await build({
    configFile: CONFIG_FILE,
    logLevel: "silent",
    build: { write: false, rolldownOptions: { input: STYLESHEET_FILE } },
  })) as Rolldown.RolldownOutput;
  const stylesheet = result.output.find((file) =>
    file.fileName.endsWith(".css"),
  );
  if (stylesheet?.type !== "asset") throw new Error("建置結果沒有 CSS");
  return String(stylesheet.source);
}

/** 從樣式檔的原始碼找出所有以 light-dark() 定義的色彩 token 名稱。 */
function colorTokensInSource(): string[] {
  const source = readFileSync(STYLESHEET_FILE, "utf8");
  return [...source.matchAll(/(--color-[\w-]+):\s*light-dark\(/g)].map(
    ([, name]) => name,
  );
}

describe("最低瀏覽器版本", () => {
  it("建置設定明列規格寫明的最低版本，不用 Vite 的預設值", async () => {
    const config = await resolveConfig(
      { configFile: CONFIG_FILE, logLevel: "silent" },
      "build",
    );

    expect(config.build.target).toEqual(SPECIFIED_BROWSERS);
  });

  // spectra-scenario: web-app-foundation / 瀏覽器不支援 light-dark() 時仍有顏色
  it("以網站的建置設定打包出的 CSS 裡，每個色彩 token 都有值，而且不含 light-dark()", async () => {
    const tokens = colorTokensInSource();
    const css = await buildStylesheet();

    // 先確認真的找到 token，避免樣式檔改了寫法之後，這個測試什麼都沒檢查
    expect(tokens).toContain("--color-surface");
    expect(tokens).toContain("--color-primary-glow");
    expect(
      tokens.filter((token) => !new RegExp(`${token}:[^;}\\s]`).test(css)),
    ).toEqual([]);
    expect(css).not.toContain("light-dark(");
  });
});
