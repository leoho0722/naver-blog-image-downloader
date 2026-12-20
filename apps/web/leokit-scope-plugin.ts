import type { CSSOptions } from "vite";

/*
 * LeoKit 樣式範圍外掛（PostCSS 外掛）
 *
 * LeoKit 的樣式檔（tokens.css、leokit.css）原本是寫給「整個頁面」用的：
 * 色彩等 token 放在 :root，還定義了 .body、.label 這類很通用的 class。
 * 網站只有「網址輸入框」區塊用 LeoKit，所以這個外掛在建置時，把 LeoKit 的每一條規則
 * 都加上 .leokit-blog-controls 前綴，讓 LeoKit 的樣式只作用在該區塊的容器之內，
 * 頁首、首頁說明、相簿等其他畫面的字型與配色不會被影響。
 *
 * 判斷「這個樣式檔是不是 LeoKit 的」看的是它所屬套件的名稱，而不是檔案路徑：
 * 用 pnpm link／file:／workspace 連到本機 LeoKit 原始碼時，樣式檔的實際位置
 * 在 node_modules 之外（例如 .../LeoKit/web/dist/tokens.css），靠路徑判斷會漏掉，
 * 整個網站就會被 LeoKit 的樣式蓋過，而且建置不會報任何錯。
 *
 * 這個模組本身不讀檔案：讀 package.json 的動作由呼叫端注入（見 PackageNameReader），
 * 原因有兩個：一是方便單元測試用假資料取代真正的磁碟；
 * 二是本專案的 TypeScript 設定沒有 Node 的型別宣告，而這個模組會被測試引用而一併做型別檢查。
 */

/** LeoKit 套件 package.json 裡的 name；判斷樣式檔是否屬於 LeoKit 的唯一依據 */
export const LEOKIT_PACKAGE_NAME = "@leoho0722/leokit";

/** 加在 LeoKit 每條最外層規則前面的範圍選擇器，也就是網址輸入框區塊的容器 class */
export const LEOKIT_SCOPE_SELECTOR = ".leokit-blog-controls";

/** 這個 PostCSS 外掛的名稱，PostCSS 與 Vite 會把它顯示在錯誤訊息裡 */
export const LEOKIT_SCOPE_PLUGIN_NAME = "scope-leokit-blog-controls-styles";

/**
 * 讀取某個 package.json 的套件名稱。
 *
 * 參數是 package.json 的完整路徑（用「/」分隔）。
 * 檔案不存在，或檔案裡沒有字串型態的 name（例如 dist 目錄裡只寫了 type 的 package.json）時
 * 回傳 undefined，外掛就會繼續往上一層目錄找。
 */
export type PackageNameReader = (packageJsonPath: string) => string | undefined;

/** 建立外掛時的選項 */
export type LeoKitScopePluginOptions = {
  /** 讀取 package.json 套件名稱的函式；由呼叫端提供，外掛本身不碰檔案系統 */
  readPackageName: PackageNameReader;
};

/**
 * vite 設定裡 css.postcss 的選項型別（拿掉字串與 undefined 的寫法，只留物件寫法）。
 * 本專案沒有把 postcss 列為直接相依，所以 PostCSS 的型別一律從 vite 的設定型別取得
 */
type PostcssOptions = Exclude<CSSOptions["postcss"], string | undefined>;

/** vite 設定的 css.postcss.plugins 陣列裡，單一外掛的型別 */
type PostcssPlugin = NonNullable<PostcssOptions["plugins"]>[number];

/** 規則往上找父層時，每一層節點用到的欄位（PostCSS 的 Container 與 Document 都符合） */
type AncestorNode = {
  /** 節點種類：root 是檔案最外層、rule 是一般規則、atrule 是 @media 這類 at 規則 */
  type: string;
  /** at 規則的名稱（不含 @），例如 media、keyframes；其他節點沒有這個欄位 */
  name?: unknown;
  /** 再上一層的節點；到最外層就沒有 */
  parent?: AncestorNode | undefined;
};

/** 單一 LeoKit 樣式檔在這次處理裡的規則統計 */
type RuleCounts = {
  /** 走訪到幾條規則（含巢狀規則與 @keyframes 裡的 from／to 步驟） */
  seen: number;
  /** 其中實際加上範圍前綴的規則數 */
  scoped: number;
};

/** 比對 @keyframes 與 @-webkit-keyframes 這類名稱；它們裡面的 from／to／百分比不是選擇器，不能加前綴 */
const KEYFRAMES_AT_RULE_NAME = /(?:^|-)keyframes$/i;

/**
 * 整理 PostCSS 回報的檔案路徑：反斜線換成斜線，並去掉網址式的 ?query 與 #hash 尾巴。
 *
 * @param filePath PostCSS 回報的檔案路徑
 */
function normalizeFilePath(filePath: string): string {
  return filePath.replaceAll("\\", "/").replace(/[?#].*$/, "");
}

/**
 * 取得上一層目錄；已經到最上層（或路徑裡沒有斜線）時回傳 null。
 *
 * @param directory 用「/」分隔的目錄路徑
 */
function parentDirectory(directory: string): string | null {
  const lastSlash = directory.lastIndexOf("/");
  if (lastSlash < 0) {
    return null;
  }
  if (lastSlash === 0) {
    return directory === "/" ? null : "/";
  }
  return directory.slice(0, lastSlash);
}

/**
 * 組出某個目錄底下 package.json 的完整路徑。
 *
 * @param directory 用「/」分隔的目錄路徑
 */
function packageJsonPathOf(directory: string): string {
  return directory === "/" ? "/package.json" : `${directory}/package.json`;
}

/**
 * 建立「判斷檔案是否屬於 LeoKit 套件」的函式。
 *
 * 做法：從檔案所在的目錄開始往上找，第一個有套件名稱的 package.json 就是它所屬的套件；
 * 名稱剛好是 LeoKit 才算。每個目錄的查詢結果會快取，同一個目錄底下的樣式檔只讀一次磁碟。
 *
 * @param readPackageName 讀取 package.json 套件名稱的函式
 */
export function createLeoKitStylesheetMatcher(
  readPackageName: PackageNameReader,
): (filePath: string) => boolean {
  // 各目錄所屬套件的名稱；找不到任何有名稱的 package.json 時記成 null
  const packageNameByDirectory = new Map<string, string | null>();

  // 從某個目錄開始往上找最近的套件名稱，並把沿途每個目錄都記進快取
  function findNearestPackageName(
    startDirectory: string | null,
  ): string | null {
    // 這次往上走過、還沒有答案的目錄；找到答案後一起寫進快取
    const visitedDirectories: string[] = [];
    // 找到的套件名稱；一路找到頂端都沒有就維持 null
    let packageName: string | null = null;
    // 目前檢查到的目錄
    let directory = startDirectory;

    while (directory !== null) {
      const cachedName = packageNameByDirectory.get(directory);
      if (cachedName !== undefined) {
        packageName = cachedName;
        break;
      }

      visitedDirectories.push(directory);
      const name = readPackageName(packageJsonPathOf(directory));
      if (name !== undefined) {
        packageName = name;
        break;
      }
      directory = parentDirectory(directory);
    }

    for (const visitedDirectory of visitedDirectories) {
      packageNameByDirectory.set(visitedDirectory, packageName);
    }
    return packageName;
  }

  return (filePath) =>
    findNearestPackageName(parentDirectory(normalizeFilePath(filePath))) ===
    LEOKIT_PACKAGE_NAME;
}

/**
 * 把單一選擇器改寫成限定在 LeoKit 容器內的版本。
 *
 * - :root 本身換成容器（token 變成只在容器內生效）
 * - :root 開頭的複合選擇器（例如 :root[data-theme="dark"]）把 :root 換成容器
 * - [data-theme=...] 直接接在容器後面，表示「容器本身帶有這個主題屬性」
 * - 其他選擇器在前面加上「容器 + 空白」，表示容器底下的子孫元素
 *
 * @param selector 原本的單一選擇器
 */
function scopeSelector(selector: string): string {
  const normalized = selector.trim();
  if (normalized === ":root") {
    return LEOKIT_SCOPE_SELECTOR;
  }
  if (normalized.startsWith(":root")) {
    return LEOKIT_SCOPE_SELECTOR + normalized.slice(":root".length);
  }
  if (normalized.startsWith("[data-theme=")) {
    return LEOKIT_SCOPE_SELECTOR + normalized;
  }
  return `${LEOKIT_SCOPE_SELECTOR} ${normalized}`;
}

/**
 * 判斷一條規則要不要加前綴：只有「最外層規則」要加。
 *
 * 巢狀規則（寫在另一條規則裡面）的選擇器是相對於外層規則；
 * 外層規則已經加過前綴，這裡再加會變成「容器 → 元件 → 容器 → 子元素」而失效。
 * @keyframes 裡的 from／to／百分比不是選擇器，加了前綴動畫就壞了。
 * 包在 @media、@layer 這類 at 規則裡的規則，照樣要加。
 *
 * @param parent 規則的父節點
 */
function shouldScopeRule(parent: AncestorNode | undefined): boolean {
  let ancestor = parent;
  while (ancestor && ancestor.type !== "root") {
    if (ancestor.type === "rule") {
      return false;
    }
    if (
      ancestor.type === "atrule" &&
      typeof ancestor.name === "string" &&
      KEYFRAMES_AT_RULE_NAME.test(ancestor.name)
    ) {
      return false;
    }
    ancestor = ancestor.parent;
  }
  return true;
}

/**
 * 建立 PostCSS 外掛：把 LeoKit 樣式檔的規則限定在 .leokit-blog-controls 之內。
 *
 * 只處理屬於 LeoKit 套件的樣式檔，其他檔案一律不動。
 * 如果載入了 LeoKit 樣式檔卻沒有改寫任何一條規則，直接讓建置失敗，
 * 避免日後 LeoKit 改了樣式檔格式、外掛悄悄失效，LeoKit 樣式又套到整個網站。
 * 檔案裡只有 @font-face、@property 這類 at 規則（沒有選擇器規則）不會被當成失效。
 *
 * @param options 建立外掛的選項
 */
export function createLeoKitScopePlugin(options: LeoKitScopePluginOptions) {
  // 判斷樣式檔是否屬於 LeoKit 的函式；快取留在這個外掛實例裡
  const isLeoKitStylesheet = createLeoKitStylesheetMatcher(
    options.readPackageName,
  );

  return {
    // 外掛名稱，PostCSS 與 Vite 顯示錯誤訊息時會用到
    postcssPlugin: LEOKIT_SCOPE_PLUGIN_NAME,
    // 每個 CSS 檔（整份語法樹 root）只會被呼叫一次；在這裡走訪所有規則並改寫 LeoKit 的規則
    Once(root) {
      // 各 LeoKit 樣式檔的規則統計；key 是整理過的檔案路徑。
      // 規則可能是用 @import 內嵌進來的，所以每條規則各自看它來自哪個檔案
      const countsByFile = new Map<string, RuleCounts>();

      root.walkRules((rule) => {
        const sourceFile = rule.source?.input.file;
        if (sourceFile === undefined || !isLeoKitStylesheet(sourceFile)) {
          return;
        }

        const fileKey = normalizeFilePath(sourceFile);
        let counts = countsByFile.get(fileKey);
        if (!counts) {
          counts = { seen: 0, scoped: 0 };
          countsByFile.set(fileKey, counts);
        }
        counts.seen += 1;

        if (!shouldScopeRule(rule.parent)) {
          return;
        }
        rule.selectors = rule.selectors.map(scopeSelector);
        counts.scoped += 1;
      });

      for (const [fileKey, counts] of countsByFile) {
        if (counts.scoped === 0) {
          // root.error 產生的是 PostCSS 的語法錯誤，Vite 會把它當成建置失敗並印出檔案位置
          throw root.error(
            `LeoKit 樣式檔「${fileKey}」共有 ${counts.seen} 條規則，` +
              `但沒有任何規則被限定範圍到「${LEOKIT_SCOPE_SELECTOR}」，` +
              "LeoKit 的樣式會因此套用到整個網站。" +
              "請確認 LeoKit 的樣式檔格式有沒有改變，並修正 apps/web/leokit-scope-plugin.ts 的改寫規則。",
          );
        }
      }
    },
  } satisfies PostcssPlugin;
}
