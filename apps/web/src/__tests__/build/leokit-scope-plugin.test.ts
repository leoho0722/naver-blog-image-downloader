import { preprocessCSS, resolveConfig } from "vite";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { createLeoKitScopePlugin } from "../../../leokit-scope-plugin";

/*
 * 這個測試用 Vite 的 preprocessCSS 跑 PostCSS：postcss 不是本專案的直接相依，
 * 測試檔不能直接 import；改走 Vite 的 CSS 處理流程，同時也驗證外掛放進 vite 設定後真的會被執行。
 * 輸入的 CSS 都是一行一條規則的小片段，不需要真的安裝 LeoKit。
 */

/** LeoKit 套件 package.json 的 name，期望值刻意寫死，不從產品程式引用 */
const LEOKIT_NAME = "@leoho0722/leokit";

/** 另一個不是 LeoKit 的套件名稱，用來驗證別人的樣式檔不會被改寫 */
const OTHER_PACKAGE_NAME = "other-ui-kit";

/** 範圍選擇器，期望值刻意寫死，不從產品程式引用，產品常數被改掉時測試會失敗 */
const SCOPE_SELECTOR = ".leokit-blog-controls";

/** 連結本機 LeoKit 原始碼時，樣式檔的實際路徑：在 node_modules 之外 */
const LINKED_STYLESHEET_PATH = "/tmp/LeoKit/web/dist/leokit.css";

/** 連結本機 LeoKit 原始碼時，另一個樣式檔（token）的實際路徑，與上面同一個目錄 */
const LINKED_TOKENS_PATH = "/tmp/LeoKit/web/dist/tokens.css";

/** 連結本機 LeoKit 原始碼時，專案根目錄的 package.json 路徑（dist 目錄裡沒有 package.json） */
const LINKED_PACKAGE_JSON_PATH = "/tmp/LeoKit/web/package.json";

/** 一般安裝（pnpm 或 npm 裝進 node_modules）時，樣式檔的路徑：在 node_modules 之內 */
const INSTALLED_STYLESHEET_PATH =
  "/tmp/app/node_modules/@leoho0722/leokit/dist/leokit.css";

/** 一般安裝時，LeoKit 套件 package.json 的路徑 */
const INSTALLED_PACKAGE_JSON_PATH =
  "/tmp/app/node_modules/@leoho0722/leokit/package.json";

/** 放在 LeoKit 專案底下、但自己是另一個套件的樣式檔路徑 */
const NESTED_STYLESHEET_PATH = "/tmp/LeoKit/web/vendor/other-ui-kit/styles.css";

/** 連結本機 LeoKit 時，磁碟上存在的 package.json：只有專案根目錄那一份，名稱是 LeoKit */
const LINKED_NAMES = new Map([[LINKED_PACKAGE_JSON_PATH, LEOKIT_NAME]]);

/** 一般安裝時，磁碟上存在的 package.json：LeoKit 套件目錄那一份 */
const INSTALLED_NAMES = new Map([[INSTALLED_PACKAGE_JSON_PATH, LEOKIT_NAME]]);

/** 內層目錄是另一個套件、外層才是 LeoKit 時，磁碟上存在的 package.json */
const NESTED_NAMES = new Map([
  [LINKED_PACKAGE_JSON_PATH, LEOKIT_NAME],
  ["/tmp/LeoKit/web/vendor/other-ui-kit/package.json", OTHER_PACKAGE_NAME],
]);

/** 單純的一條規則，用在只關心「有沒有被改寫」的測試 */
const SIMPLE_CSS = ".lk-btn { color: red; }";

/** 單純那條規則被限定範圍後應有的樣子 */
const SIMPLE_SCOPED_CSS = ".leokit-blog-controls .lk-btn { color: red; }";

/** 模擬 LeoKit 樣式檔：token（:root 與主題選擇器）、通用 class、元件 class、巢狀規則、包在 @media 裡的規則 */
const LEOKIT_INPUT_CSS = [
  ':root, [data-theme="light"] { --brand: #1e5fcc; }',
  ".label { font-size: 14px; }",
  ".lk-btn { color: red; }",
  ".lk-card { color: red; &:hover { color: blue; } .lk-title { margin: 0; } }",
  "@media (min-width: 600px) { .lk-btn { padding: 4px; } }",
].join("\n");

/**
 * 上面那段 CSS 被限定範圍後應有的樣子：
 * :root 換成容器、[data-theme] 接在容器後面、其他選擇器加「容器 + 空白」；
 * 巢狀規則（&:hover 與 .lk-title）不重複加前綴；包在 @media 裡的規則照樣加
 */
const LEOKIT_SCOPED_CSS = [
  '.leokit-blog-controls, .leokit-blog-controls[data-theme="light"] { --brand: #1e5fcc; }',
  ".leokit-blog-controls .label { font-size: 14px; }",
  ".leokit-blog-controls .lk-btn { color: red; }",
  ".leokit-blog-controls .lk-card { color: red; &:hover { color: blue; } .lk-title { margin: 0; } }",
  "@media (min-width: 600px) { .leokit-blog-controls .lk-btn { padding: 4px; } }",
].join("\n");

/**
 * 上面那段輸出裡「.leokit-blog-controls」應出現的次數：
 * 第一條規則兩個選擇器各一次，加上其餘四條最外層規則各一次，共 6 次；多於 6 代表有重複前綴
 */
const EXPECTED_PREFIX_COUNT = 6;

/** 一條一般規則加上兩個 @keyframes：規則要加前綴，@keyframes 裡的 from／to 不能加 */
const KEYFRAMES_CSS = [
  ".lk-spinner { animation: lk-spin 1s; }",
  "@keyframes lk-spin { from { opacity: 0; } to { opacity: 1; } }",
  "@-webkit-keyframes lk-spin { to { opacity: 1; } }",
].join("\n");

/** 上面那段 CSS 被限定範圍後應有的樣子：只有 .lk-spinner 那一條加前綴 */
const KEYFRAMES_SCOPED_CSS = [
  ".leokit-blog-controls .lk-spinner { animation: lk-spin 1s; }",
  "@keyframes lk-spin { from { opacity: 0; } to { opacity: 1; } }",
  "@-webkit-keyframes lk-spin { to { opacity: 1; } }",
].join("\n");

/** 只有 @keyframes 的樣式檔：看得到規則（from、to），但沒有任何一條會被加上前綴 */
const KEYFRAMES_ONLY_CSS =
  "@keyframes lk-spin { from { opacity: 0; } to { opacity: 1; } }";

/** 只有 @font-face 與 @property 的樣式檔：這兩種 at 規則沒有選擇器，不需要也不能改寫 */
const AT_RULES_ONLY_CSS = [
  '@font-face { font-family: "LeoKit Sans"; src: local("LeoKit Sans"); }',
  '@property --lk-gap { syntax: "<length>"; inherits: false; initial-value: 0px; }',
].join("\n");

/** 載入了 LeoKit 樣式檔卻沒有改寫任何規則時，錯誤訊息裡必須有的說明 */
const EXPECTED_FAILURE_REASON = "沒有任何規則被限定範圍";

/**
 * 同一個目錄底下兩個樣式檔共用查詢結果時，讀取 package.json 的總次數：
 * dist 目錄一次（不存在）、上一層專案根目錄一次（找到 LeoKit），第二個樣式檔直接用快取
 */
const EXPECTED_READER_CALLS = 2;

/** 建立一個假的 package.json 名稱查詢：只認識傳入的路徑，其他路徑一律回傳 undefined（等同檔案不存在） */
function createFakeReader(packageNames: Map<string, string>) {
  return vi.fn((packageJsonPath: string) => packageNames.get(packageJsonPath));
}

/** 用假的名稱查詢建立 LeoKit 樣式範圍外掛 */
function createPlugin(packageNames: Map<string, string>) {
  return createLeoKitScopePlugin({
    readPackageName: createFakeReader(packageNames),
  });
}

/**
 * 用 Vite 的 CSS 處理流程（內含 PostCSS）處理一段 CSS 文字，回傳處理後的 CSS。
 *
 * @param css 要處理的 CSS 文字
 * @param filePath 假裝這段 CSS 來自哪個檔案；外掛靠它判斷是不是 LeoKit 的樣式檔
 * @param plugin 要放進 vite 設定的 LeoKit 範圍外掛
 */
async function processCss(
  css: string,
  filePath: string,
  plugin: ReturnType<typeof createLeoKitScopePlugin>,
): Promise<string> {
  const config = await resolveConfig(
    {
      configFile: false,
      envFile: false,
      logLevel: "silent",
      css: { postcss: { plugins: [plugin] } },
    },
    "build",
  );
  const result = await preprocessCSS(css, filePath, config);
  return result.code;
}

describe("LeoKit 樣式範圍外掛", () => {
  // 先完整跑一次處理流程，把 vite 與 PostCSS 的載入時間算在這裡，避免第一個測試逾時
  beforeAll(async () => {
    const plugin = createLeoKitScopePlugin({
      readPackageName: () => undefined,
    });
    await processCss(SIMPLE_CSS, "/tmp/warm-up.css", plugin);
  }, 30_000);

  // spectra-scenario: web-blog-input / Keep LeoKit styles scoped when LeoKit is linked from source
  it("連結本機 LeoKit 原始碼（樣式檔路徑在 node_modules 之外）時，每條規則仍限定在容器內且沒有重複前綴", async () => {
    const plugin = createPlugin(LINKED_NAMES);

    const output = await processCss(
      LEOKIT_INPUT_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(LEOKIT_SCOPED_CSS);
    const prefixCount = output.split(SCOPE_SELECTOR).length - 1;
    expect(prefixCount).toBe(EXPECTED_PREFIX_COUNT);
  });

  it("一般安裝在 node_modules 裡的 LeoKit 樣式檔同樣會被限定範圍", async () => {
    const plugin = createPlugin(INSTALLED_NAMES);

    const output = await processCss(
      SIMPLE_CSS,
      INSTALLED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(SIMPLE_SCOPED_CSS);
  });

  it("所屬套件不是 LeoKit 的樣式檔不會被改寫", async () => {
    const otherPackages = new Map([
      ["/tmp/LeoKit/web/dist/package.json", OTHER_PACKAGE_NAME],
    ]);
    const plugin = createPlugin(otherPackages);

    const output = await processCss(
      LEOKIT_INPUT_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(LEOKIT_INPUT_CSS);
  });

  it("往上找不到任何 package.json 時不改寫", async () => {
    const plugin = createPlugin(new Map());

    const output = await processCss(
      LEOKIT_INPUT_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(LEOKIT_INPUT_CSS);
  });

  it("以最近的 package.json 為準：內層是別的套件時，即使外層是 LeoKit 也不改寫", async () => {
    const plugin = createPlugin(NESTED_NAMES);

    const output = await processCss(
      LEOKIT_INPUT_CSS,
      NESTED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(LEOKIT_INPUT_CSS);
  });

  it("@keyframes 裡的 from、to 步驟不加前綴，其他規則照常加", async () => {
    const plugin = createPlugin(LINKED_NAMES);

    const output = await processCss(
      KEYFRAMES_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(KEYFRAMES_SCOPED_CSS);
  });

  it("載入了 LeoKit 樣式檔卻沒有改寫任何規則時丟出錯誤，讓建置失敗", async () => {
    const plugin = createPlugin(LINKED_NAMES);

    const failure = processCss(
      KEYFRAMES_ONLY_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    await expect(failure).rejects.toThrow(EXPECTED_FAILURE_REASON);
    await expect(failure).rejects.toThrow(LINKED_STYLESHEET_PATH);
  });

  it("LeoKit 樣式檔裡只有 @font-face 與 @property 時不誤報，內容原樣輸出", async () => {
    const plugin = createPlugin(LINKED_NAMES);

    const output = await processCss(
      AT_RULES_ONLY_CSS,
      LINKED_STYLESHEET_PATH,
      plugin,
    );

    expect(output).toBe(AT_RULES_ONLY_CSS);
  });

  it("同一個目錄底下的樣式檔只會讀一次 package.json", async () => {
    const reader = createFakeReader(LINKED_NAMES);
    const plugin = createLeoKitScopePlugin({ readPackageName: reader });

    await processCss(SIMPLE_CSS, LINKED_STYLESHEET_PATH, plugin);
    await processCss(SIMPLE_CSS, LINKED_TOKENS_PATH, plugin);

    expect(reader).toHaveBeenCalledTimes(EXPECTED_READER_CALLS);
  });
});
