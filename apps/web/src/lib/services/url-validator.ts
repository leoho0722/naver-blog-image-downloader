/**
 * 判斷一段文字是不是「單篇 Naver Blog 文章」的網址。
 *
 * 規則以 `photo-jobs` spec 的「Photo jobs accept only single Naver blog article URLs」為準，
 * 網頁、Go 後端與 Python 後端用的是同一套：網頁端先檢查，使用者貼錯時馬上看得到提示。
 * 網頁端不能放行後端會拒絕的網址，也不能擋下後端接受的網址；
 * 三邊是否一致，由測試逐筆比對共用案例 contracts/job/blog_urls.json。
 *
 * 這裡刻意不用瀏覽器內建的 URL 解析器：它會悄悄改寫網址
 * （例如把 `\` 當成 `/`、先算掉 `.` 與 `..`、把全形字元換成半形主機名稱），
 * 檢查的就變成「改寫後」的網址，而不是使用者實際送出的那串文字。
 * 所以改成直接切原始字串，切法和 Go 的 url.Parse 一致。
 */

/** 網址（去掉前後空白後）最多可以有幾個位元組，以 UTF-8 計算，和 Go 後端的上限相同。 */
const MAX_URL_BYTES = 2048;

/**
 * 判斷「單一個字元」是不是空白，用來去掉網址前後的空白。
 *
 * 範圍刻意和 Go 的 strings.TrimSpace 一模一樣：Tab、換行等控制空白（U+0009 到 U+000D）、
 * 一般空格、U+0085、U+00A0、U+1680、U+2000 到 U+200A、U+2028、U+2029、U+202F、U+205F、U+3000。
 * 不直接用 String.prototype.trim()，因為它多去掉了 U+FEFF（位元組順序記號），
 * 少去掉了 U+0085；多去掉的字元會讓網頁端放行後端拒絕的網址。
 */
const WHITESPACE_CHARACTER =
  /^[\t-\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]$/;

/** 網址裡不能出現的字元：反斜線，以及控制字元 U+0000 到 U+001F、U+007F。 */
const FORBIDDEN_CHARACTER = /[\u0000-\u001f\u007f\\]/;

/** 找出「後面沒有接兩個十六進位數字」的 `%`，有找到就代表跳脫寫法不完整。 */
const BROKEN_PERCENT_ESCAPE = /%(?![0-9A-Fa-f]{2})/;

/**
 * 網址開頭必須是 `https://`，大小寫不拘。
 *
 * 刻意只用 `i` 而不用 `u` 旗標：不帶 `u` 的比對只把 ASCII 的 A 到 Z 當成小寫，
 * 不會像帶 `u` 時讓 `ſ`（U+017F）比對成 `s`，`httpſ://` 這種偽裝寫法才擋得掉。
 */
const HTTPS_PREFIX = /^https:\/\//i;

/** `https://` 的長度，用來把開頭切掉，剩下的才是主機、路徑、查詢與片段。 */
const HTTPS_PREFIX_LENGTH = "https://".length;

/**
 * 主機必須剛好是 `blog.naver.com` 或 `m.blog.naver.com`，大小寫不拘（同樣不帶 `u` 旗標）。
 * 帳號密碼（`@`）、連接埠（`:`）、`%`、結尾的 `.`、全形字元等其他寫法都不會比對成功。
 */
const ARTICLE_HOST = /^(?:m\.)?blog\.naver\.com$/i;

/** 路徑裡不能出現被編碼的斜線（%2F）或反斜線（%5C），大小寫不拘，避免偷渡多一層路徑。 */
const ENCODED_SEPARATOR = /%2f|%5c/i;

/**
 * 部落格 ID 的格式：開頭是任何語言的文字或數字，後面可以接文字、數字、`_`、`-`，總共最多 64 個字元。
 *
 * 必須帶 `u` 旗標才能用 `\p{L}`、`\p{N}`，也才會把一個字（包含罕用字）算成一個字元；
 * 這個比對沒有 `i`，所以不會有大小寫折疊的問題。
 */
const BLOG_ID_PATTERN = /^[\p{L}\p{N}][\p{L}\p{N}_-]{0,63}$/u;

/** 文章編號的格式：1 到 20 位的 ASCII 數字（只寫 `[0-9]`，不用會因環境而異的 `\d`）。 */
const LOG_NO_PATTERN = /^[0-9]{1,20}$/;

/** 文章編號至少要有一位不是 0，全部是 0 不算文章編號。 */
const NON_ZERO_DIGIT = /[1-9]/;

/** 查詢字串裡的 `+`，表單編碼規則下代表空白。 */
const PLUS_SIGN = /\+/g;

/** 路徑結尾的一個 `/`（只會比對到最後一個）。 */
const TRAILING_SLASH = /\/$/;

/** 從網址取出、準備交給格式檢查的兩個識別資料。 */
interface ArticleIds {
  /** 從網址取出的部落格 ID，格式還沒檢查。 */
  blogId: string;
  /** 從網址取出的文章編號（網址參數名稱為 logNo），格式還沒檢查。 */
  logNo: string;
}

/**
 * 去掉字串前後的空白，空白的定義和 Go 的 strings.TrimSpace 相同（見 WHITESPACE_CHARACTER）。
 *
 * 用索引從兩端往內掃，一趟就結束；不用正規表示式，避免超大輸入讓比對時間暴增。
 *
 * @param text 要去掉前後空白的字串
 */
function trimWhitespace(text: string): string {
  // start 是去掉前面空白之後，第一個保留字元的位置。
  let start = 0;
  // end 是去掉後面空白之後，最後一個保留字元的下一個位置。
  let end = text.length;
  while (start < end && WHITESPACE_CHARACTER.test(text[start])) {
    start += 1;
  }
  while (end > start && WHITESPACE_CHARACTER.test(text[end - 1])) {
    end -= 1;
  }
  return text.slice(start, end);
}

/**
 * 在第一個 separator 把字串切成前後兩半（separator 本身不保留）。
 *
 * 只切第一個，是因為 Go 的 url.Parse 也是這樣切：
 * 第一個 `#` 之後都是片段、第一個 `?` 之後才是查詢、第一個 `/` 之後才是路徑。
 *
 * @param text 要切開的字串
 * @param separator 切開的位置，只有第一次出現的地方有效
 * @returns [前半, 後半]；字串裡沒有 separator 時，後半是 null
 */
function splitAtFirst(
  text: string,
  separator: string,
): [string, string | null] {
  // index 是 separator 第一次出現的位置，沒有時為 -1。
  const index = text.indexOf(separator);
  if (index === -1) {
    return [text, null];
  }
  return [text.slice(0, index), text.slice(index + separator.length)];
}

/**
 * 把百分比跳脫（%XX）解開成原本的文字。
 *
 * 解不開時（跳脫出來的位元組不是合法的 UTF-8）回傳 null，由呼叫端當成無效網址；
 * 這樣不論輸入多奇怪，檢查流程都不會丟出例外。
 *
 * @param text 要解碼的文字
 * @param plusIsSpace 是否先把 `+` 換成空白（查詢字串用 true，路徑用 false，路徑裡的 `+` 維持原樣）
 * @returns 解碼後的文字；無法解碼時為 null
 */
function decodeComponent(text: string, plusIsSpace: boolean): string | null {
  // source 是真正交給解碼的文字；查詢字串要先把 `+` 換成空白，路徑則維持原樣。
  const source = plusIsSpace ? text.replace(PLUS_SIGN, " ") : text;
  try {
    return decodeURIComponent(source);
  } catch {
    return null;
  }
}

/**
 * 把查詢字串整理成「參數名稱 → 這個名稱出現過的所有值」。
 *
 * 做法對應 Go 的 url.ParseQuery：用 `&` 切開、略過空的部分、每部分在第一個 `=` 切成名稱與值，
 * 兩者都以表單編碼規則解碼（`+` 先換成空白，再解百分比跳脫），名稱大小寫視為不同。
 * 解碼是在比對之前做的，所以 `log%4Eo` 與 `logNo` 是同一個名稱。
 *
 * @param query 查詢字串（不含 `?`），沒有查詢時傳空字串
 * @returns 整理後的參數；任何一段無法解碼時為 null
 */
function parseQuery(query: string): Map<string, string[]> | null {
  // parameters 以解碼後的名稱為鍵，依出現順序收集每個名稱的所有值。
  const parameters = new Map<string, string[]>();
  for (const part of query.split("&")) {
    // 空的部分（例如連續的 `&&` 或結尾的 `&`）直接略過。
    if (part === "") {
      continue;
    }
    // 只在第一個 `=` 切開：沒有 `=` 時值是空字串，值裡面的 `=` 屬於值。
    const [rawName, rawValue] = splitAtFirst(part, "=");
    const name = decodeComponent(rawName, true);
    const value = decodeComponent(rawValue ?? "", true);
    if (name === null || value === null) {
      return null;
    }
    // values 是這個名稱目前收集到的值，第一次出現時還沒有。
    const values = parameters.get(name) ?? [];
    values.push(value);
    parameters.set(name, values);
  }
  return parameters;
}

/**
 * 取出某個參數的唯一值；這個名稱沒有出現或出現超過一次都回傳 null。
 *
 * 出現超過一次就不知道該信哪一個，Go 後端同樣視為無效，所以這裡也直接拒絕。
 *
 * @param parameters 整理好的查詢參數
 * @param name 參數名稱（大小寫視為不同）
 */
function onlyValue(
  parameters: Map<string, string[]>,
  name: string,
): string | null {
  // values 是這個名稱出現過的所有值。
  const values = parameters.get(name);
  return values !== undefined && values.length === 1 ? values[0] : null;
}

/**
 * 依三種單篇文章的寫法，取出部落格 ID 與文章編號；都不符合時回傳 null。
 *
 * 其他查詢參數與片段一律忽略，三種寫法如下：
 * - `/{blogId}/{logNo}`，結尾可以多一個 `/`
 * - `/PostView.naver` 或 `/PostView.nhn`，查詢要剛好各有一個 `blogId` 與 `logNo`，順序不拘
 * - `/{blogId}`，結尾可以多一個 `/`，查詢要剛好有一個 `logNo`
 *
 * @param decodedPath 已經解開百分比跳脫的路徑（`+` 沒有動）
 * @param parameters 已經整理好的查詢參數
 */
function extractArticleIds(
  decodedPath: string,
  parameters: Map<string, string[]>,
): ArticleIds | null {
  // PostView 寫法的路徑必須完全相同，結尾不能多 `/`（Go 也是整條路徑直接比對）。
  if (decodedPath === "/PostView.naver" || decodedPath === "/PostView.nhn") {
    const blogId = onlyValue(parameters, "blogId");
    const logNo = onlyValue(parameters, "logNo");
    return blogId === null || logNo === null ? null : { blogId, logNo };
  }

  // 結尾最多去掉一個 `/`；去掉之後路徑仍須以 `/` 開頭，所以只有 `/` 或沒有路徑都會被擋下。
  const articlePath = decodedPath.replace(TRAILING_SLASH, "");
  if (!articlePath.startsWith("/")) {
    return null;
  }
  // segments 是路徑依 `/` 切開的各段（去掉開頭的 `/`）；`.`、`..` 不解析，就是普通的一段。
  const segments = articlePath.slice(1).split("/");
  if (segments.length === 2) {
    return { blogId: segments[0], logNo: segments[1] };
  }
  if (segments.length === 1) {
    // 只有一段時，這一段是部落格 ID，文章編號必須由查詢的 logNo 指出。
    const logNo = onlyValue(parameters, "logNo");
    return logNo === null ? null : { blogId: segments[0], logNo };
  }
  return null;
}

/**
 * 判斷網址是不是單篇 Naver Blog 文章；任何字串都不會丟出例外。
 *
 * 流程依序是：整體字元檢查、切開主機／路徑／查詢／片段、檢查主機與路徑查詢的限制、
 * 取出部落格 ID 與文章編號、檢查兩者的格式。每一步不合格就直接回傳 false。
 *
 * @param url 使用者貼上的網址
 */
export function isValid(url: string): boolean {
  // text 是去掉前後空白的網址，之後所有檢查都針對它（Go 後端也是先去空白再檢查）。
  const text = trimWhitespace(url);

  // UTF-16 的一個單位至少佔 1 個位元組，所以單位數超過上限就一定超過，不必再編碼計算。
  if (
    text.length > MAX_URL_BYTES ||
    new TextEncoder().encode(text).length > MAX_URL_BYTES
  ) {
    return false;
  }
  // 整串網址（包含查詢與片段）都不能有反斜線與控制字元，每個 `%` 後面都要有兩個十六進位數字。
  if (FORBIDDEN_CHARACTER.test(text) || BROKEN_PERCENT_ESCAPE.test(text)) {
    return false;
  }
  if (!HTTPS_PREFIX.test(text)) {
    return false;
  }

  // 依原始字串切開，順序要和 Go 的 url.Parse 相同：先切片段、再切查詢、最後才分主機與路徑。
  // 第一個 `#` 之後都是片段，片段裡的 `?`、`&logNo=…` 都不算查詢，所以片段切掉後不再使用。
  const [beforeFragment] = splitAtFirst(text.slice(HTTPS_PREFIX_LENGTH), "#");
  // 第一個 `?`（必須在 `#` 之前）之後才是查詢，沒有 `?` 時 query 是 null。
  const [beforeQuery, query] = splitAtFirst(beforeFragment, "?");
  // 主機到第一個 `/` 為止；路徑從那個 `/` 開始，沒有 `/` 就是沒有路徑。
  const [host, pathAfterSlash] = splitAtFirst(beforeQuery, "/");
  const path = pathAfterSlash === null ? "" : `/${pathAfterSlash}`;

  if (!ARTICLE_HOST.test(host)) {
    return false;
  }
  // 路徑不能藏被編碼的 `/` 或 `\`；查詢不能有 `;`（Go 對 `;` 的查詢一律回報錯誤）。
  if (ENCODED_SEPARATOR.test(path) || (query !== null && query.includes(";"))) {
    return false;
  }

  // decodedPath 是解開百分比跳脫的路徑，`+` 維持原樣；解不開（不是合法 UTF-8）就拒絕。
  const decodedPath = decodeComponent(path, false);
  // parameters 是整理好的查詢參數，任何一段解不開就拒絕。
  const parameters = parseQuery(query ?? "");
  if (decodedPath === null || parameters === null) {
    return false;
  }

  // ids 是依三種單篇文章的寫法取出的部落格 ID 與文章編號。
  const ids = extractArticleIds(decodedPath, parameters);
  if (ids === null) {
    return false;
  }
  return (
    BLOG_ID_PATTERN.test(ids.blogId) &&
    LOG_NO_PATTERN.test(ids.logNo) &&
    NON_ZERO_DIGIT.test(ids.logNo)
  );
}

/** 把手機版網址（m.blog.naver.com）換成電腦版（blog.naver.com），讓同一篇文章只有一種寫法 */
export function normalize(url: string): string {
  return url.replace("://m.blog.naver.com/", "://blog.naver.com/");
}
