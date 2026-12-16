import { describe, expect, it } from "vitest";

import { isValid, normalize } from "../../../lib/services/url-validator";

/** 一筆網址檢查案例，只放資料不放邏輯，之後會搬到 repo 根目錄的 contracts/job 與 Go 後端共用。 */
interface UrlCase {
  /** 要交給 isValid 的網址，原樣照寫（包含前後空白、特殊字元）。 */
  url: string;
  /** 預期結果：true 表示是單篇文章網址，false 表示不是。 */
  want: boolean;
  /** 這筆案例的來源與想說明的事。 */
  note: string;
}

/**
 * 規格「Naver URL validator ported from mobile」的案例表（含 Scenario 的範例），
 * 加上 Go 後端 http_test.go 裡 NormalizeBlogURL 的接受與拒絕案例中，規格表沒有的寫法。
 *
 * Go 測試的案例都是 Go 本來就接受或拒絕的寫法，驗證器和它的結論相同；
 * 驗證器不得接受 Go 拒絕的網址，所以這份表沒有「Go 拒絕、驗證器卻接受」的案例。
 */
const ARTICLE_URL_CASES: UrlCase[] = [
  // ---- 規格案例表 ----
  {
    url: "https://blog.naver.com/user/12345",
    want: true,
    note: "文章路徑",
  },
  {
    url: "https://m.blog.naver.com/user/12345/?from=share#photos",
    want: true,
    note: "行動版主機、結尾斜線、查詢與片段",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345",
    want: true,
    note: "PostView.naver 查詢",
  },
  {
    url: "https://m.blog.naver.com/PostView.nhn?logNo=12345&blogId=user&Redirect=Log",
    want: true,
    note: "PostView.nhn 查詢，順序不同並帶其他參數",
  },
  {
    url: "https://blog.naver.com/user?Redirect=Log&logNo=12345",
    want: true,
    note: "部落格 ID 路徑加 logNo 查詢",
  },
  {
    url: "https://blog.naver.com/user?log%4Eo=12345",
    want: true,
    note: "參數名稱先解碼再比對",
  },
  {
    url: "https://blog.naver.com/my_blog-1?logNo=12345",
    want: true,
    note: "部落格 ID 含底線與連字號",
  },
  {
    url: "HTTPS://BLOG.NAVER.COM/user/12345",
    want: true,
    note: "通訊協定與主機是大寫",
  },
  {
    url: "  https://blog.naver.com/user/12345  ",
    want: true,
    note: "前後有空白",
  },
  {
    url: "https://blog.naver.com/user",
    want: false,
    note: "部落格首頁",
  },
  {
    url: "https://blog.naver.com",
    want: false,
    note: "沒有路徑",
  },
  {
    url: "https://blog.naver.com/user?logNo=1&logNo=2",
    want: false,
    note: "logNo 重複",
  },
  {
    url: "https://blog.naver.com/user?logNo=1&%6CogNo=2",
    want: false,
    note: "編碼過的參數名稱重複了 logNo",
  },
  {
    url: "https://blog.naver.com/user?LOGNO=12345",
    want: false,
    note: "參數名稱分大小寫",
  },
  {
    url: "https://blog.naver.com/user?logNo=123+45",
    want: false,
    note: "查詢裡的 + 解碼成空白",
  },
  {
    url: "https://blog.naver.com/user#?logNo=12345",
    want: false,
    note: "logNo 只出現在片段",
  },
  {
    url: "https://blog.naver.com/user?x=1#&logNo=12345",
    want: false,
    note: "# 之後的 logNo 屬於片段",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=user",
    want: false,
    note: "缺少 logNo",
  },
  {
    url: "https://blog.naver.com/PostView.naver/?blogId=user&logNo=12345",
    want: false,
    note: "PostView 路徑結尾多了斜線",
  },
  {
    url: "https://blog.naver.com/user/000",
    want: false,
    note: "logNo 全是 0",
  },
  {
    url: "https://blog.naver.com/user/12a",
    want: false,
    note: "logNo 不是純數字",
  },
  {
    url: "https://blog.naver.com/a/b/c",
    want: false,
    note: "三段路徑",
  },
  {
    url: "https://blog.naver.com/user/12345//",
    want: false,
    note: "結尾有兩個斜線",
  },
  {
    url: "https://blog.naver.com/x/../user/12345",
    want: false,
    note: ".. 段不會被解析掉",
  },
  {
    url: "https://blog.naver.com/_user/12345",
    want: false,
    note: "部落格 ID 以底線開頭",
  },
  {
    url: "http://blog.naver.com/user/12345",
    want: false,
    note: "不是 HTTPS",
  },
  {
    url: "httpſ://blog.naver.com/user/12345",
    want: false,
    note: "通訊協定裡有非 ASCII 的字母 ſ（U+017F）",
  },
  {
    url: "https:blog.naver.com/user/12345",
    want: false,
    note: "缺少 //",
  },
  {
    url: "https://blog.naver.com:443/user/12345",
    want: false,
    note: "有連接埠",
  },
  {
    url: "https://name@blog.naver.com/user/12345",
    want: false,
    note: "有使用者資訊",
  },
  {
    url: "https://blog.naver.com./user/12345",
    want: false,
    note: "主機結尾多了一個點",
  },
  {
    url: "https://blog%2Enaver.com/user/12345",
    want: false,
    note: "主機裡有 %",
  },
  {
    url: "https://blog．naver.com/user/12345",
    want: false,
    note: "主機裡是全形句點（U+FF0E）",
  },
  {
    url: "https://blog.naver.com/user%2F1/12345",
    want: false,
    note: "路徑裡有被編碼的 /",
  },
  {
    url: "https://blog.naver.com/user/12345#%zz",
    want: false,
    note: "百分比跳脫格式錯誤",
  },
  {
    url: "https://evil.example\\@blog.naver.com/user/12345",
    want: false,
    note: "有反斜線",
  },
  {
    url: `https://blog.naver.com/user/12345?q=${"a".repeat(2100)}`,
    want: false,
    note: "超過 2048 個位元組",
  },

  // ---- 規格 Scenario「Invalid URL rejected」的網址 ----
  {
    url: "https://example.com/page",
    want: false,
    note: "網域不是 Naver Blog",
  },

  // ---- 既有網頁測試的案例 ----
  {
    url: "https://m.blog.naver.com/user/12345",
    want: true,
    note: "既有網頁測試：行動版主機的文章路徑",
  },
  {
    url: "",
    want: false,
    note: "既有網頁測試：空字串（Go 的 NormalizeBlogURL 也拒絕空字串）",
  },
  {
    url: "not a url",
    want: false,
    note: "既有網頁測試：一般文字",
  },

  // ---- 來自 Go 測試（apps/backend-go/http_test.go）的接受案例 ----
  {
    url: "https://blog.naver.com/PostView.naver?blogId=fixture-user&logNo=225000000001&trackingCode=share",
    want: true,
    note: "PostView.naver 帶追蹤參數（來自 Go 測試 CanonicalizesSupportedArticleForms）",
  },
  {
    url: "https://m.blog.naver.com/PostView.naver?blogId=user&logNo=12345",
    want: true,
    note: "行動版 PostView.naver（來自 Go 測試 NormalizesSupportedArticleURLForms「mobile PostView.naver query」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
    want: true,
    note: "桌面版 PostView.nhn（來自 Go 測試 NormalizesSupportedArticleURLForms「PostView.nhn query」）",
  },
  {
    url: "https://m.blog.naver.com/PostView.nhn?blogId=user&logNo=12345",
    want: true,
    note: "行動版 PostView.nhn（來自 Go 測試 AcceptsHostAndQueryVariants「mobile host with PostView.nhn」）",
  },
  {
    url: "https://m.blog.naver.com/user?logNo=12345",
    want: true,
    note: "行動版加 logNo 查詢（來自 Go 測試 AcceptsHostAndQueryVariants「mobile host with logNo query」）",
  },
  {
    url: "https://blog.naver.com/user?logNo=12345&Redirect=Log&from=share",
    want: true,
    note: "logNo 在其他參數之前（來自 Go 測試 AcceptsHostAndQueryVariants「logNo before other query」）",
  },
  {
    url: "https://blog.naver.com/user/?logNo=12345",
    want: true,
    note: "結尾斜線加 logNo 查詢（來自 Go 測試 AcceptsHostAndQueryVariants「trailing slash with logNo query」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345&Redirect=Log",
    want: true,
    note: "PostView.nhn 帶其他參數（來自 Go 測試 AcceptsHostAndQueryVariants「PostView.nhn with other query」）",
  },

  // ---- 來自 Go 測試（apps/backend-go/http_test.go）的拒絕案例 ----
  {
    url: "https://m.blog.naver.com/user",
    want: false,
    note: "行動版部落格首頁（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「mobile blog home」）",
  },
  {
    url: "https://blog.naver.com/user/",
    want: false,
    note: "首頁加結尾斜線（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「blog home with trailing slash」）",
  },
  {
    url: "https://blog.naver.com/user?Redirect=Log",
    want: false,
    note: "只有其他查詢參數（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「blog home with other query only」）",
  },
  {
    url: "https://blog.naver.com/user?logNo=",
    want: false,
    note: "logNo 沒有值（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「logNo query without value」）",
  },
  {
    url: "https://blog.naver.com/user?logNo=abc",
    want: false,
    note: "查詢的 logNo 不是數字（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「non numeric logNo query」）",
  },
  {
    url: "https://blog.naver.com/user?logNo=000",
    want: false,
    note: "查詢的 logNo 全是 0（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「all zero logNo query」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?blogId=user",
    want: false,
    note: "PostView.nhn 缺少 logNo（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.nhn without logNo」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?logNo=12345",
    want: false,
    note: "PostView.nhn 缺少 blogId（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.nhn without blogId」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?blogId=user&blogId=other&logNo=12345",
    want: false,
    note: "blogId 重複（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.nhn repeated blogId」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn?blogId=user&logNo=12345&logNo=12346",
    want: false,
    note: "PostView.nhn 的 logNo 重複（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.nhn repeated logNo」）",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345&logNo=12346",
    want: false,
    note: "PostView.naver 的 logNo 重複（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.naver repeated logNo」）",
  },
  {
    url: "https://blog.naver.com/PostView.nhn/?logNo=12345",
    want: false,
    note: "PostView.nhn 不能當成部落格 ID（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「PostView.nhn is not a blog ID」）",
  },
  {
    url: "https://blog.naver.com/user/12345/extra",
    want: false,
    note: "文章路徑後面多一段（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「extra path segment」）",
  },
  {
    url: "https://example.com/user?logNo=12345",
    want: false,
    note: "不支援的主機加 logNo 查詢（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「unsupported host with logNo query」）",
  },
  {
    url: "https://blog.naver.com.example.com/user?logNo=12345",
    want: false,
    note: "長得像 Naver 的主機（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「lookalike host with logNo query」）",
  },
  {
    url: "https://example.com/PostView.nhn?blogId=user&logNo=12345",
    want: false,
    note: "不支援的主機加 PostView.nhn（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「unsupported host with PostView.nhn」）",
  },
  {
    url: "http://blog.naver.com/user?logNo=12345",
    want: false,
    note: "不是 HTTPS 的 logNo 查詢（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「non HTTPS with logNo query」）",
  },
  {
    url: "https://blog.naver.com:8443/user?logNo=12345",
    want: false,
    note: "有連接埠的 logNo 查詢（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「port with logNo query」）",
  },
  {
    url: "https://blog.naver.com/user%2F12345?logNo=12345",
    want: false,
    note: "部落格 ID 裡有被編碼的斜線（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「encoded slash in blog ID」）",
  },
  {
    url: "https://blog.naver.com/..?logNo=12345",
    want: false,
    note: ".. 當成部落格 ID（來自 Go 測試 RejectsNonArticleAndUnsafeURLShapes「path traversal as blog ID」）",
  },
  {
    url: "https://example.com/fixture-user/225000000001",
    want: false,
    note: "不支援的主機加文章路徑（來自 Go 測試 RejectsInvalidRequest「unsupported host」）",
  },
];

/**
 * 規格每條規則的邊界案例，補規格案例表與 Go 測試沒有涵蓋的失敗路徑與臨界值。
 *
 * 這份只留在網頁端的測試：有些案例標了「比 Go 嚴格」，代表 Go 後端（依 Go 原始碼判讀）
 * 會接受，但規格要求驗證器拒絕；這些案例不能原樣拿去對 Go 驗證。
 */
const RULE_BOUNDARY_CASES: UrlCase[] = [
  // ---- 前後空白與控制字元 ----
  {
    url: "\n\t https://blog.naver.com/user/12345 \r\n",
    want: true,
    note: "前後有換行與 Tab 也會去掉",
  },
  {
    url: "\u3000https://blog.naver.com/user/12345\u3000",
    want: true,
    note: "前後有全形空白（U+3000）",
  },
  {
    url: "\u0085https://blog.naver.com/user/12345\u0085",
    want: true,
    note: "前後有 U+0085：Go 的 TrimSpace 會去掉它，所以驗證器也要去掉",
  },
  {
    url: "\ufeffhttps://blog.naver.com/user/12345",
    want: false,
    note: "開頭有位元組順序記號（U+FEFF）：Go 不會去掉它，所以不能比 Go 多去掉",
  },
  {
    url: "   ",
    want: false,
    note: "只有空白",
  },
  {
    url: "https://blog.naver.com/user/ 12345",
    want: false,
    note: "路徑中間有空格",
  },
  {
    url: "https://blog.naver.com/user/12345?x=a\tb",
    want: false,
    note: "查詢中間有 Tab（控制字元）",
  },
  {
    url: "https://blog.naver.com/user/12345#a\u007fb",
    want: false,
    note: "片段裡有 U+007F（控制字元）",
  },
  {
    url: "https://blog.naver.com/user/12345#\u0000",
    want: false,
    note: "片段裡有 U+0000（控制字元）",
  },

  // ---- 通訊協定與主機 ----
  {
    url: "HtTpS://BlOg.NaVeR.CoM/user/12345",
    want: true,
    note: "通訊協定與主機大小寫混用",
  },
  {
    url: "https://M.BLOG.NAVER.COM/user/12345",
    want: true,
    note: "行動版主機是大寫",
  },
  {
    url: "https://blog.naver.c\u043em/user/12345",
    want: false,
    note: "主機裡的 o 是西里爾字母（U+043E）",
  },
  {
    url: "https://www.blog.naver.com/user/12345",
    want: false,
    note: "多了 www 的主機",
  },
  {
    url: "https://blog.naver.com.example.com/user/12345",
    want: false,
    note: "主機只是開頭長得像",
  },
  {
    url: "https://xblog.naver.com/user/12345",
    want: false,
    note: "主機前面多了字母",
  },
  {
    url: "https://blog.naver.com@evil.example/user/12345",
    want: false,
    note: "@ 之後才是真正的主機",
  },
  {
    url: "https://evil.example#@blog.naver.com/user/12345",
    want: false,
    note: "主機在 # 之前就結束了",
  },
  {
    url: "https://blog.naver.com?logNo=12345",
    want: false,
    note: "主機之後直接接查詢，沒有路徑",
  },
  {
    url: "https://blog.naver.com#/user/12345",
    want: false,
    note: "主機之後直接接片段，沒有路徑",
  },
  {
    url: "https://blog.naver.com/",
    want: false,
    note: "路徑只有一個斜線",
  },
  {
    url: "https://blog.naver.com/?logNo=12345",
    want: false,
    note: "路徑只有一個斜線，沒有部落格 ID",
  },
  {
    url: "https:///blog.naver.com/user/12345",
    want: false,
    note: "主機是空的",
  },
  {
    url: "//blog.naver.com/user/12345",
    want: false,
    note: "沒有通訊協定",
  },
  {
    url: "https://blog.naver.com:/user/12345",
    want: false,
    note: "空的連接埠（只有冒號）（比 Go 嚴格：Go 的 Port() 是空字串而接受它）",
  },
  {
    url: "https://blog.naver.com/user/12345#@evil.example",
    want: true,
    note: "片段裡的 @ 不影響主機",
  },

  // ---- 路徑 ----
  {
    url: "https://blog.naver.com/user%2f1/12345",
    want: false,
    note: "路徑裡有小寫的 %2f",
  },
  {
    url: "https://blog.naver.com/user%5C1/12345",
    want: false,
    note: "路徑裡有被編碼的反斜線 %5C",
  },
  {
    url: "https://blog.naver.com/user/12345%5c",
    want: false,
    note: "路徑結尾有小寫的 %5c",
  },
  {
    url: "https://blog.naver.com/%75ser/%31%32345",
    want: true,
    note: "路徑先解開百分比跳脫再切段",
  },
  {
    url: "https://blog.naver.com/PostView%2Enaver?blogId=user&logNo=12345",
    want: true,
    note: "路徑解碼後剛好是 /PostView.naver",
  },
  {
    url: "https://blog.naver.com/PostView.NAVER?blogId=user&logNo=12345",
    want: false,
    note: "PostView 的路徑分大小寫",
  },
  {
    url: "https://blog.naver.com/./user/12345",
    want: false,
    note: ". 段不會被解析掉，所以變成三段路徑",
  },
  {
    url: "https://blog.naver.com//user/12345",
    want: false,
    note: "開頭多一個斜線，變成空的一段",
  },
  {
    url: "https://blog.naver.com/user/12345?next=%2Fa%2Fb",
    want: true,
    note: "只有路徑不能有被編碼的斜線，查詢可以",
  },
  {
    url: "https://blog.naver.com/한글%2F12345",
    want: false,
    note: "非 ASCII 的部落格 ID 加 %2F（比 Go 嚴格：Go 重新編碼路徑後就看不到 %2F，會接受它）",
  },
  {
    url: "https://blog.naver.com/%FF/12345",
    want: false,
    note: "路徑的跳脫不是合法的 UTF-8，解不開",
  },
  {
    url: "https://blog.naver.com/user/12345%",
    want: false,
    note: "路徑結尾的 % 後面沒有十六進位數字",
  },
  {
    url: "https://blog.naver.com/user/%4/12345",
    want: false,
    note: "% 後面只有一個十六進位數字",
  },
  {
    url: "https://blog.naver.com/한글블로그/12345",
    want: true,
    note: "部落格 ID 是韓文",
  },
  {
    url: "https://blog.naver.com/%ED%95%9C%EA%B8%80/12345",
    want: true,
    note: "部落格 ID 是百分比編碼的韓文",
  },

  // ---- 查詢與片段 ----
  {
    url: "https://blog.naver.com/user/12345?a=1;b=2",
    want: false,
    note: "查詢有 ;（比 Go 嚴格：文章路徑寫法下 Go 不解析查詢，會接受它）",
  },
  {
    url: "https://blog.naver.com/user/12345#a;b",
    want: true,
    note: "只有查詢不能有 ;，片段可以",
  },
  {
    url: "https://blog.naver.com/user/12345?",
    want: true,
    note: "查詢是空的",
  },
  {
    url: "https://blog.naver.com/user?&&logNo=12345&",
    want: true,
    note: "空的查詢部分會被略過",
  },
  {
    url: "https://blog.naver.com/user?logNo=12345&x=a=b",
    want: true,
    note: "值裡面可以再有 =，只在第一個 = 切開",
  },
  {
    url: "https://blog.naver.com/user?logNo",
    want: false,
    note: "參數沒有 =，值是空字串",
  },
  {
    url: "https://blog.naver.com/user?log+No=12345",
    want: false,
    note: "參數名稱裡的 + 解碼成空白",
  },
  {
    url: "https://blog.naver.com/user?logNo=%31%32%33",
    want: true,
    note: "參數的值先解開百分比跳脫",
  },
  {
    url: "https://blog.naver.com/user?logNo=12345&logNo=12345",
    want: false,
    note: "logNo 重複，就算值相同也拒絕",
  },
  {
    url: "https://blog.naver.com/user?logNo=00012345",
    want: true,
    note: "logNo 開頭有 0，但不是全部都是 0",
  },
  {
    url: "https://blog.naver.com/PostView.naver?BlogId=user&logNo=12345",
    want: false,
    note: "blogId 參數名稱分大小寫",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=user&blogId=user&logNo=12345",
    want: false,
    note: "blogId 重複，就算值相同也拒絕",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=_user&logNo=12345",
    want: false,
    note: "查詢裡的 blogId 以底線開頭",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=us+er&logNo=12345",
    want: false,
    note: "查詢裡的 blogId 有 +，解碼成空白",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=%ED%95%9C%EA%B8%80&logNo=12345",
    want: true,
    note: "查詢裡的 blogId 是百分比編碼的韓文",
  },
  {
    url: "https://blog.naver.com/user/12345?x=%zz",
    want: false,
    note: "查詢裡的百分比跳脫格式錯誤（比 Go 嚴格：文章路徑寫法下 Go 不解析查詢，會接受它）",
  },
  {
    url: "https://blog.naver.com/user/12345?x=%",
    want: false,
    note: "查詢結尾的 % 後面沒有十六進位數字（比 Go 嚴格：同上，Go 不解析查詢）",
  },
  {
    url: "https://blog.naver.com/user/12345?x=%FF",
    want: false,
    note: "查詢的跳脫不是合法的 UTF-8，解不開（比 Go 嚴格：Go 會當成原始位元組而接受）",
  },
  {
    url: "https://blog.naver.com/PostView.naver?blogId=user&logNo=12345&x=%FF",
    want: false,
    note: "PostView 寫法下，其他參數的跳脫不是合法的 UTF-8",
  },
  {
    url: "https://blog.naver.com/user/12345?x=\\y",
    want: false,
    note: "查詢裡有反斜線（比 Go 嚴格：Go 只檢查路徑與主機）",
  },
  {
    url: "https://blog.naver.com/user/12345#a\\b",
    want: false,
    note: "片段裡有反斜線（比 Go 嚴格：Go 只檢查路徑與主機）",
  },

  // ---- 部落格 ID 與文章編號的格式 ----
  {
    url: `https://blog.naver.com/${"a".repeat(64)}/12345`,
    want: true,
    note: "部落格 ID 剛好 64 個字元",
  },
  {
    url: `https://blog.naver.com/${"a".repeat(65)}/12345`,
    want: false,
    note: "部落格 ID 有 65 個字元",
  },
  {
    url: `https://blog.naver.com/${"\u{20000}".repeat(64)}/12345`,
    want: true,
    note: "部落格 ID 是 64 個罕用字（每個字佔兩個 UTF-16 單位），以字元計算沒有超過",
  },
  {
    url: `https://blog.naver.com/${"\u{20000}".repeat(65)}/12345`,
    want: false,
    note: "部落格 ID 是 65 個罕用字",
  },
  {
    url: "https://blog.naver.com/１２３/12345",
    want: true,
    note: "部落格 ID 是全形數字，屬於 Unicode 數字",
  },
  {
    url: "https://blog.naver.com/-user/12345",
    want: false,
    note: "部落格 ID 以連字號開頭",
  },
  {
    url: "https://blog.naver.com/user.name/12345",
    want: false,
    note: "部落格 ID 有句點",
  },
  {
    url: "https://blog.naver.com/us%20er/12345",
    want: false,
    note: "部落格 ID 有空白",
  },
  {
    url: "https://blog.naver.com/\uD800/12345",
    want: false,
    note: "部落格 ID 是落單的代理字元，不是合法的字元",
  },
  {
    url: `https://blog.naver.com/user/${"1".repeat(20)}`,
    want: true,
    note: "logNo 剛好 20 位數字",
  },
  {
    url: `https://blog.naver.com/user/${"1".repeat(21)}`,
    want: false,
    note: "logNo 有 21 位數字",
  },
  {
    url: `https://blog.naver.com/user/${"0".repeat(20)}`,
    want: false,
    note: "logNo 是 20 個 0",
  },
  {
    url: "https://blog.naver.com/user/00012345",
    want: true,
    note: "logNo 開頭有 0，但不是全部都是 0",
  },
  {
    url: "https://blog.naver.com/user/１２３４５",
    want: false,
    note: "logNo 是全形數字，只接受 ASCII 數字",
  },
  {
    url: "https://blog.naver.com/user/%2012345",
    want: false,
    note: "logNo 開頭解碼出一個空白",
  },

  // ---- 長度上限（以 UTF-8 位元組計算，去掉前後空白之後才算） ----
  {
    url: `https://blog.naver.com/user/12345?q=${"a".repeat(2012)}`,
    want: true,
    note: "剛好 2048 個位元組",
  },
  {
    url: `https://blog.naver.com/user/12345?q=${"a".repeat(2013)}`,
    want: false,
    note: "2049 個位元組",
  },
  {
    url: `https://blog.naver.com/user/12345#${"가".repeat(671)}`,
    want: true,
    note: "韓文每個字 3 個位元組，共 2047 個位元組",
  },
  {
    url: `https://blog.naver.com/user/12345#${"가".repeat(672)}`,
    want: false,
    note: "韓文共 2050 個位元組：字元數不到 2048，但位元組超過",
  },
  {
    url: `   https://blog.naver.com/user/12345?q=${"a".repeat(2012)}   `,
    want: true,
    note: "去掉前後空白之後剛好 2048 個位元組",
  },
];

describe("url-validator", () => {
  describe("isValid", () => {
    // spectra-scenario: web-app-foundation / Valid desktop URL
    // spectra-scenario: web-app-foundation / Invalid URL rejected
    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article
    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article / article URL forms
    it.each(ARTICLE_URL_CASES)(
      "isValid 依單篇文章網址規則判斷（預期 $want）：$note",
      ({ url, want }) => {
        expect(isValid(url), `網址：${url}`).toBe(want);
      },
    );

    // spectra-scenario: web-app-foundation / Reject a URL that does not point to a single article
    it.each(RULE_BOUNDARY_CASES)(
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
