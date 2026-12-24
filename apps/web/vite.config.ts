import { readFileSync } from "node:fs";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react-swc";
import { defineConfig } from "vite";

import { BROWSER_TARGETS } from "./browser-targets.ts";
import { createLeoKitScopePlugin } from "./leokit-scope-plugin.ts";
import pkg from "./package.json" with { type: "json" };

/**
 * 讀取磁碟上某個 package.json 的套件名稱，交給 LeoKit 樣式範圍外掛判斷樣式檔屬於哪個套件。
 *
 * 檔案不存在或沒有字串型態的 name 時回傳 undefined（外掛會繼續往上一層目錄找）；
 * 其他讀取或解析錯誤（例如權限不足、JSON 格式壞掉）直接丟出，讓建置明確失敗，
 * 不要靜默當成「不是 LeoKit」而讓 LeoKit 樣式漏出去。
 *
 * @param packageJsonPath package.json 的完整路徑
 */
function readPackageNameFromDisk(packageJsonPath: string): string | undefined {
  try {
    const manifest = JSON.parse(readFileSync(packageJsonPath, "utf8")) as {
      name?: unknown;
    };
    return typeof manifest.name === "string" ? manifest.name : undefined;
  } catch (error) {
    if ((error as { code?: string }).code === "ENOENT") {
      return undefined;
    }
    throw error;
  }
}

export default defineConfig({
  base: process.env.VITE_BASE_PATH ?? "/",
  build: {
    // 最低瀏覽器版本，說明見 browser-targets.ts
    target: BROWSER_TARGETS,
  },
  plugins: [react(), tailwindcss()],
  css: {
    postcss: {
      plugins: [
        // LeoKit 的樣式檔是寫給整個頁面用的（token 放在 :root、也有 .body 這類通用 class）。
        // 網址輸入框區塊在所有部署都會載入 LeoKit，這個外掛把 LeoKit 的每條規則限定在
        // .leokit-blog-controls 容器之內，表單以外的畫面不受影響；
        // 以「樣式檔所屬套件的名稱」判斷，連結本機 LeoKit 原始碼時（路徑在 node_modules 之外）也有效。
        createLeoKitScopePlugin({ readPackageName: readPackageNameFromDisk }),
      ],
    },
  },
  define: {
    __APP_VERSION__: JSON.stringify(pkg.version),
  },
  test: {
    globals: true,
    environment: "jsdom",
    setupFiles: ["./src/__tests__/setup.ts"],
    include: ["src/__tests__/**/*.test.{ts,tsx}"],
  },
});
