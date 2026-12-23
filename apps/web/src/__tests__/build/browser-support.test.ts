import { build, resolveConfig, type Rolldown } from "vite";
import { describe, expect, it } from "vitest";

/** 網站自己的建置設定檔，路徑從 apps/web 起算。 */
const CONFIG_FILE = "./vite.config.ts";

/** 規格寫明的最低瀏覽器版本；要調整時，spec 與 browser-targets.ts 一起改。 */
const SPECIFIED_BROWSERS = [
  "chrome111",
  "edge111",
  "firefox128",
  "safari16.4",
  "ios16.4",
];

/** 打包一次 index.css 得到的兩份文字。 */
interface StylesheetBuild {
  /** 建置工具讀進來的 CSS，還沒依瀏覽器版本改寫。 */
  source: string;
  /** 網站實際送給瀏覽器的 CSS。 */
  output: string;
}

/**
 * 以網站自己的建置設定檔打包 index.css，回傳改寫前後的 CSS 文字。
 * 只改三件事：指定輸入檔、只在記憶體裡產生而不寫檔，以及加一個只記下原始碼的外掛。
 * 其他設定都照網站的，之後有人改了會影響輸出的設定（例如 cssTarget、cssMinify），這裡也看得到。
 */
async function buildStylesheet(): Promise<StylesheetBuild> {
  let source = "";
  const result = (await build({
    configFile: CONFIG_FILE,
    logLevel: "silent",
    build: { write: false, rolldownOptions: { input: "./src/index.css" } },
    plugins: [
      {
        name: "record-stylesheet-source",
        transform: {
          order: "pre",
          handler(code, id) {
            if (id.endsWith("/src/index.css")) source = code;
          },
        },
      },
    ],
  })) as Rolldown.RolldownOutput;
  const stylesheet = result.output.find((file) =>
    file.fileName.endsWith(".css"),
  );
  if (stylesheet?.type !== "asset") throw new Error("建置結果沒有 CSS");
  return { source, output: String(stylesheet.source) };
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
    const { source, output } = await buildStylesheet();
    const tokens = [
      ...source.matchAll(/(--color-[\w-]+):\s*light-dark\(/g),
    ].map(([, name]) => name);

    // 先確認真的找到 token，避免樣式檔改了寫法之後，這個測試什麼都沒檢查
    expect(tokens).toContain("--color-surface");
    expect(tokens).toContain("--color-primary-glow");
    expect(
      tokens.filter((token) => !new RegExp(`${token}:[^;}\\s]`).test(output)),
    ).toEqual([]);
    expect(output).not.toContain("light-dark(");
  });
});
