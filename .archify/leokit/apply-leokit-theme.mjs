#!/usr/bin/env node
/*
 * 把 LeoKit 樣式層套用到 archify 產生的架構圖 HTML。
 *
 * 用法：
 *   node .archify/leokit/apply-leokit-theme.mjs <html>...
 *
 * 做的事（對每個指定的 HTML）：
 *   1. 讀檔。
 *   2. 確認 HTML 裡 archify classic 的兩個顏色區塊（暗色與亮色）都有預期的變數；缺少時代表 archify 的輸出
 *      可能改版了，樣式層會失效，所以印出是哪個區塊缺少哪些變數並結束（結束代碼非 0），不寫入任何檔案。
 *      預期的變數、比對的範圍與例外，見下方「關於必要變數的檢查」。
 *   3. 讀同資料夾的 leokit-theme.css（執行一開始就讀，必要變數也是從它推算出來的）。
 *   4. 若 HTML 已有 <style id="leokit-theme">…</style>，整段取代；沒有就加在 </head> 前。
 *   5. 寫回原檔。
 *   6. 若第 5 步寫入成功或確認已是最新，就把同資料夾的交付紀錄 <檔名>.delivery.json 改名為
 *      <檔名>.delivery.pre-leokit.json；沒有交付紀錄就不做事。原因見下方「關於交付紀錄」。
 *
 * 特性：
 *   - 可重複執行：已經套用過的檔案再執行一次，內容完全相同（若內容沒變，連檔案都不會重寫）。
 *   - 全有或全無：同時指定多個檔案時，先全部檢查、算好新內容，都沒問題才開始寫入與改名；
 *     只要有一個檔案有問題，所有檔案都不會被改動，交付紀錄也都不會被改名。
 *   - 只讀寫指定的檔案與同資料夾的 leokit-theme.css，並改名同資料夾的交付紀錄（不改內容）。
 *     不連網，只使用 Node 內建模組。
 *
 * 注意：重新執行 archify 的 finalize 會產生全新的 HTML（不含樣式層），
 *   修正圖之後必須重新執行這個腳本。
 *
 * 關於交付紀錄（archify finalize 產生的 <檔名>.delivery.json）：
 *   - 它是什麼：archify 交付一張圖時，會在 HTML 旁邊寫一份紀錄，裡面記著交付當下 HTML 的指紋（雜湊值）。
 *     之後 archify check 會拿現在的 HTML 和這個指紋比對，對不上就回報 delivery/provenance-mismatch，
 *     意思是「這個檔案已經不是交付時的原樣」。
 *   - 為什麼改名而不刪除：加入樣式層會改動 HTML 的內容，原紀錄的指紋就對不上了。
 *     改名為 <檔名>.delivery.pre-leokit.json 而不刪除，是為了保留紀錄供查閱，它記的是加入樣式層之前的交付內容。
 *     改名後 archify check 找不到舊紀錄，就不會再因為樣式層的改動回報 mismatch。
 *   - 副作用：改名後無法再確認這份 HTML 是交付時的原樣。visual-check --require-provenance 一定要求
 *     找得到交付紀錄，所以之後無法用它。
 *   - 同名的 .delivery.pre-leokit.json 已存在時會被直接取代，只留最近一次改名的紀錄。
 *   - 只有寫入或確認已是最新的 HTML 才會改名；任何檔案檢查失敗時，所有交付紀錄都維持原樣。
 *
 * 關於必要變數的檢查（2026-12-04 review 後加嚴）：
 *   - 為什麼要檢查：樣式層是靠「蓋過 archify 的變數」生效的；archify 改版時若把某個變數改名或移除，
 *     樣式層對那個變數就失效了，但畫面不會報錯，只是外觀悄悄跑掉，所以套用前先擋下來。
 *   - 檢查哪些變數：從同資料夾的 leokit-theme.css 讀出亮色基本規則覆寫的全部變數，
 *     扣掉只有 archify 3.3.x 才有的 --edge-label（NEW_VERSION_ONLY_VARIABLES），共 19 個；
 *     舊版輸出沒有 --edge-label，把它列為必要會讓舊圖無法套用。
 *     樣式檔多覆寫一個變數，這裡就多檢查一個，不需要再手動維護清單。
 *   - 在哪裡檢查：只看 HTML 裡 classic 的兩個「最外層」區塊（不在 @media 之內），選擇器正好是
 *     `:root, [data-theme="dark"]`（暗色）與 `[data-theme="light"]`（亮色）；兩個區塊都要有每個必要變數的定義。
 *     不在整份 HTML 裡找，是因為 signal-flow、blueprint、editorial 與列印的區塊也定義了同名的變數，
 *     classic 的定義被改名時，其他區塊會讓整份搜尋誤以為變數還在。
 *   - 錯誤訊息會指出是哪個區塊缺少哪些變數，或找不到哪個區塊。
 *
 * 關於圖的類型與 archify 版本（2026-12-04 以循序圖 sequence 實測後補充）：
 *   - 這支腳本與樣式檔適用於所有圖的類型（architecture、workflow、sequence…），腳本本身不判斷類型。
 *   - archify 的 classic 變數數量與「圖的類型」無關，而是與 archify 的版本有關：
 *     舊版（2026-10-24 產生的兩張舊圖）是 33 個；archify 3.3.x 的所有類型都是暗色 36 個、亮色 37 個
 *     （多了 --edge-label、--arrow-dashed、--arrow-security，亮色另多 --reader-accent）。
 *     必要變數是樣式檔覆寫的變數中新舊版本都有的共同變數，所以兩種輸出都能通過檢查。
 *   - 新版多出的變數怎麼處理，寫在 leokit-theme.css 的檔頭（--edge-label 改用 LeoKit；
 *     --arrow-dashed、--arrow-security、--reader-accent 屬於分類色，不覆寫）。
 *   - 只有某一種圖的類型才需要的樣式（例如循序圖的泳道底色），寫在 leokit-theme.css 裡，
 *     以「頁面裡有帶該屬性的 svg」（html:has(svg[data-motion-choreography="sequence"])）限定，不需要腳本分辨類型。
 */

import { existsSync, renameSync } from 'node:fs';
import { readFile, writeFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';

/** 樣式層 <style> 標籤的 id；整段取代時就靠這個 id 找到上一次加入的區塊。 */
const STYLE_ID = 'leokit-theme';

/** 樣式檔的完整路徑：與這支腳本放在同一個資料夾。 */
const THEME_CSS_PATH = fileURLToPath(new URL('./leokit-theme.css', import.meta.url));

/** 交付紀錄的檔名後綴：archify finalize 在 HTML 旁產生的 `<檔名>.delivery.json`，裡面記著交付當下 HTML 的指紋。 */
const DELIVERY_RECORD_SUFFIX = '.delivery.json';

/** 改名後的交付紀錄檔名後綴：`<檔名>.delivery.pre-leokit.json`，表示這份紀錄只對應加入樣式層之前的 HTML。 */
const PRE_LEOKIT_RECORD_SUFFIX = '.delivery.pre-leokit.json';

/** 去掉 HTML 副檔名用的比對式：.html 與 .htm 都算、不分大小寫，和 archify finalize 決定紀錄檔名的規則相同。 */
const HTML_EXTENSION_PATTERN = /\.html?$/i;

/**
 * 樣式檔中「亮色基本規則」的選擇器（空白已整理成單一空格）。
 * 腳本從這條規則讀出樣式檔覆寫了哪些變數，據此決定 HTML 裡必須有哪些變數；
 * 所以 leokit-theme.css 的亮色基本規則若改了選擇器，這裡也要一起改。
 */
const LIGHT_RULE_SELECTOR = '[data-theme="light"]:is(:not([data-preset]), [data-preset="classic"])';

/**
 * 只有 archify 3.3.x 才有的變數：樣式檔有覆寫，但舊版 archify 的輸出沒有，所以不列入必要變數。
 * 目前只有 --edge-label（訊息與邊的文字色，舊版輸出沒有這個變數）；
 * 其餘樣式檔覆寫的變數，新舊版 archify 都有。
 * 其他只有新版才有的變數（--arrow-dashed、--arrow-security、--reader-accent）樣式檔沒有覆寫，不需要列在這裡。
 */
const NEW_VERSION_ONLY_VARIABLES = ['--edge-label'];

/** archify classic 暗色區塊（也是預設主題）的選擇器；比對時空白已整理成單一空格，所以換行與縮排不影響。 */
const ARCHIFY_DARK_SELECTOR = ':root, [data-theme="dark"]';

/** archify classic 亮色區塊的選擇器。 */
const ARCHIFY_LIGHT_SELECTOR = '[data-theme="light"]';

/** 結束代碼：處理過程有任何錯誤（檔案問題、缺少變數、找不到 </head> 等）。 */
const EXIT_FAILURE = 1;

/** 結束代碼：沒有指定任何 HTML 檔案（用法錯誤）。 */
const EXIT_USAGE = 2;

/**
 * 比對 HTML 中已存在的樣式層區塊：從 <style id="leokit-theme"> 到最近的 </style>。
 * 帶 g 旗標，供 replace 一次處理所有符合的區塊；判斷「有沒有」時用 search()，不要用 test() 或 exec()（g 旗標會記住上次比對的位置）。
 */
const EXISTING_BLOCK_PATTERN = new RegExp(
  `<style\\s+id=["']${STYLE_ID}["'][^>]*>[\\s\\S]*?</style\\s*>`,
  'gi',
);

/** 比對 HTML 的 </head> 結束標籤（不分大小寫，允許標籤內多餘的空白）。 */
const HEAD_END_PATTERN = /<\/head\s*>/i;

/** 比對 HTML 中的 <style> 標籤（含屬性），取出標籤裡的 CSS 文字；不分大小寫。帶 g 旗標，供 matchAll 使用。 */
const STYLE_ELEMENT_PATTERN = /<style\b[^>]*>([\s\S]*?)<\/style\s*>/gi;

/** 比對 CSS 註解（含跨行）。 */
const CSS_COMMENT_PATTERN = /\/\*[\s\S]*?\*\//g;

/** 比對區塊內的變數定義：變數名稱後面接冒號；名稱前面必須是行首、空白、分號或左大括號，才不會誤認別的字串。帶 g 旗標，供 matchAll 使用。 */
const VARIABLE_DEFINITION_PATTERN = /(?:^|[\s;{])(--[a-zA-Z0-9-]+)\s*:/g;

/**
 * 以樣式檔的內容組出完整的 <style> 區塊。
 * @param {string} css 樣式檔的文字
 * @returns {string} 帶有固定 id 的 <style>…</style> 字串（不含前後的縮排與換行）
 */
function buildStyleBlock(css) {
  return `<style id="${STYLE_ID}">\n${css.trim()}\n  </style>`;
}

/**
 * 把選擇器的空白整理成固定寫法：連續空白變成一個空格，逗號後面固定一個空格。
 * archify 把暗色選擇器寫成兩行（`:root,` 換行縮排 `[data-theme="dark"]`），整理後才能與常數比對。
 * @param {string} selector 原本的選擇器文字
 * @returns {string} 整理後的選擇器
 */
function normalizeSelector(selector) {
  return selector.trim().replace(/\s+/g, ' ').replace(/\s*,\s*/g, ', ');
}

/**
 * 把一段 CSS 文字拆成「帶大括號的區塊」清單，記下每個區塊的選擇器（或 @ 規則的開頭）、內容與巢狀深度。
 * 這不是完整的 CSS 解析器，只處理 archify 與樣式檔用到的寫法：
 * 先去掉註解，再逐字掃描大括號，字串（引號）內的大括號不算；
 * @media 之類的區塊也是一個區塊，裡面的規則深度加一，所以可以用深度分辨「最外層」與「在 @media 裡」。
 * @param {string} css CSS 文字
 * @returns {{selector: string, body: string, depth: number}[]} 區塊清單，順序為「結束」的先後；
 *   各欄位：selector 是整理過空白的選擇器；body 是大括號內的文字（不含大括號）；depth 是巢狀深度，最外層為 0
 */
function parseCssBlocks(css) {
  const text = css.replace(CSS_COMMENT_PATTERN, '');
  const blocks = [];
  /** 還沒遇到結束大括號的區塊；每筆記著它的選擇器文字與內容的起點。 */
  const openBlocks = [];
  /** 目前這段選擇器文字的起點：上一個大括號或分號之後。 */
  let preludeStart = 0;
  /** 正在字串（引號）裡時，記著是哪一種引號；不在字串裡時為空字串。 */
  let quote = '';
  for (let index = 0; index < text.length; index += 1) {
    const char = text[index];
    if (quote !== '') {
      if (char === '\\') {
        index += 1;
      } else if (char === quote) {
        quote = '';
      }
      continue;
    }
    if (char === '"' || char === "'") {
      quote = char;
    } else if (char === '{') {
      openBlocks.push({ prelude: text.slice(preludeStart, index), bodyStart: index + 1 });
      preludeStart = index + 1;
    } else if (char === '}') {
      const opened = openBlocks.pop();
      if (opened) {
        blocks.push({
          selector: normalizeSelector(opened.prelude),
          body: text.slice(opened.bodyStart, index),
          depth: openBlocks.length,
        });
      }
      preludeStart = index + 1;
    } else if (char === ';' && openBlocks.length === 0) {
      // 最外層的 @import、@charset 之類沒有大括號的規則，結束後下一段選擇器才從這裡之後算起
      preludeStart = index + 1;
    }
  }
  return blocks;
}

/**
 * 找出一段 CSS 區塊內容中有定義的變數名稱。
 * 判斷方式：找「變數名稱後面接冒號」的寫法，例如 `--panel: …`；
 * 單純被 var(--panel) 引用不算定義，`--panel-border:` 也不會被誤認成 `--panel:`。
 * @param {string} body 區塊內容（已去掉註解）
 * @returns {Set<string>} 有定義的變數名稱
 */
function collectDefinedVariables(body) {
  return new Set(Array.from(body.matchAll(VARIABLE_DEFINITION_PATTERN), (match) => match[1]));
}

/**
 * 從樣式檔算出「HTML 裡 classic 區塊必須有」的變數：亮色基本規則覆寫的全部變數，扣掉只有新版 archify 才有的。
 * @param {string} css 樣式檔的文字
 * @returns {string[]} 必要變數名稱，依樣式檔中出現的順序、不重複
 * @throws {Error} 樣式檔找不到亮色基本規則，或規則裡一個變數都沒有時，錯誤訊息為正體中文
 */
function deriveRequiredVariables(css) {
  const lightRule = parseCssBlocks(css).find((block) => block.selector === LIGHT_RULE_SELECTOR);
  if (!lightRule) {
    throw new Error(
      `leokit-theme.css 找不到亮色基本規則（選擇器 ${LIGHT_RULE_SELECTOR}），無法推算必要變數；` +
        '若樣式檔的選擇器改了，請同步修改這支腳本的 LIGHT_RULE_SELECTOR。',
    );
  }
  const required = Array.from(collectDefinedVariables(lightRule.body)).filter(
    (name) => !NEW_VERSION_ONLY_VARIABLES.includes(name),
  );
  if (required.length === 0) {
    throw new Error('leokit-theme.css 的亮色基本規則沒有任何變數定義，無法推算必要變數。');
  }
  return required;
}

/**
 * 檢查 HTML 裡 archify classic 的暗色與亮色區塊，找出缺少的必要變數。
 * 只看最外層（不在 @media 之內）、選擇器正好是 ARCHIFY_DARK_SELECTOR 或 ARCHIFY_LIGHT_SELECTOR 的區塊；
 * 同一個選擇器若有多個最外層區塊，把它們的定義合起來看（瀏覽器也會合併）。
 * @param {string} html 要檢查的 HTML（呼叫前必須先移除既有的樣式層，否則樣式層自己的定義會讓檢查失去意義）
 * @param {string[]} requiredVariables 必要變數名稱
 * @returns {string[]} 問題說明，一個區塊一條；全部都有時為空陣列
 */
function findMissingVariables(html, requiredVariables) {
  const blocks = Array.from(html.matchAll(STYLE_ELEMENT_PATTERN), (match) => parseCssBlocks(match[1])).flat();
  const targets = [
    { label: '暗色', selector: ARCHIFY_DARK_SELECTOR },
    { label: '亮色', selector: ARCHIFY_LIGHT_SELECTOR },
  ];

  const problems = [];
  for (const { label, selector } of targets) {
    const matched = blocks.filter((block) => block.depth === 0 && block.selector === selector);
    if (matched.length === 0) {
      problems.push(`找不到 classic ${label}區塊（最外層、選擇器為 ${selector}）`);
      continue;
    }
    const defined = new Set(matched.flatMap((block) => Array.from(collectDefinedVariables(block.body))));
    const missing = requiredVariables.filter((name) => !defined.has(name));
    if (missing.length > 0) {
      problems.push(`classic ${label}區塊（${selector}）缺少變數：${missing.join('、')}`);
    }
  }
  return problems;
}

/**
 * 把樣式層加進一份 HTML，回傳新的 HTML 內容；不碰檔案系統，方便重複驗證。
 * 規則：已有 <style id="leokit-theme"> 就整段取代（第一個取代成新區塊，多餘的重複區塊移除）；
 * 沒有就加在 </head> 前。
 * @param {string} html 原本的 HTML
 * @param {string} css 樣式檔的文字
 * @param {string[]} requiredVariables HTML 的 classic 暗色與亮色區塊都必須有的變數名稱
 * @returns {string} 加入（或取代）樣式層之後的 HTML
 * @throws {Error} 缺少預期的變數、樣式檔內含 </style>、或找不到 </head> 時，錯誤訊息為正體中文
 */
function applyTheme(html, css, requiredVariables) {
  // 先把既有的樣式層拿掉再檢查變數：樣式層本身也定義了這些變數，不拿掉會讓缺少變數的 HTML 誤判為正常
  const baseHtml = html.replace(EXISTING_BLOCK_PATTERN, '');
  const problems = findMissingVariables(baseHtml, requiredVariables);
  if (problems.length > 0) {
    throw new Error(
      `${problems.join('；')}。` +
        'archify 的輸出可能已改版（變數改名或移除），樣式層可能不再有效；' +
        '請先對照新版 archify 的變數清單，更新 leokit-theme.css 與這支腳本，再重新套用。',
    );
  }

  // 樣式檔若含 </style>，會讓區塊提早結束、後面的內容變成頁面文字，必須擋下
  if (/<\/style/i.test(css)) {
    throw new Error('leokit-theme.css 內含 </style>，會讓樣式區塊提早結束，請移除後再試。');
  }

  const block = buildStyleBlock(css);

  // 用 search 判斷有沒有既有區塊：它不受 g 旗標與比對位置影響
  if (html.search(EXISTING_BLOCK_PATTERN) !== -1) {
    let replaced = false;
    return html.replace(EXISTING_BLOCK_PATTERN, () => {
      // 用函式回傳新內容，避免 CSS 裡的 $ 被當成取代語法
      if (replaced) return '';
      replaced = true;
      return block;
    });
  }

  const headEnd = HEAD_END_PATTERN.exec(html);
  if (!headEnd) {
    throw new Error('找不到 </head>，無法決定樣式層要加在哪裡；這個檔案可能不是 archify 產生的 HTML。');
  }
  // 用切片組字串，不用 replace，同樣是為了避免 $ 被當成取代語法
  return `${html.slice(0, headEnd.index)}  ${block}\n${html.slice(headEnd.index)}`;
}

/**
 * 讀取一個 HTML 並算出套用樣式層後的內容，但還不寫入。
 * @param {string} filePath HTML 檔案路徑
 * @param {string} css 樣式檔的文字
 * @param {string[]} requiredVariables 必要變數名稱
 * @returns {Promise<{filePath: string, original: string, updated: string}>} 原內容與新內容
 * @throws {Error} 讀檔失敗或套用規則不符時，錯誤訊息為正體中文
 */
async function prepareFile(filePath, css, requiredVariables) {
  let original;
  try {
    original = await readFile(filePath, 'utf8');
  } catch (error) {
    if (error.code === 'ENOENT') {
      throw new Error('檔案不存在。');
    }
    throw new Error(`無法讀取檔案（${error.code ?? error.message}）。`);
  }
  return { filePath, original, updated: applyTheme(original, css, requiredVariables) };
}

/**
 * 算出一個 HTML 旁邊的交付紀錄路徑：現行的紀錄，以及改名後的路徑。
 * 先去掉 .html（或 .htm）副檔名，再接上紀錄的後綴，所以兩個路徑都在同一個資料夾。
 * @param {string} filePath HTML 檔案路徑
 * @returns {{current: string, preLeokit: string}} 兩個交付紀錄路徑，各欄位的說明寫在回傳的程式碼旁
 */
function deliveryRecordPaths(filePath) {
  const stemPath = filePath.replace(HTML_EXTENSION_PATTERN, '');
  return {
    /** 現行的交付紀錄路徑：`<檔名>.delivery.json`。 */
    current: `${stemPath}${DELIVERY_RECORD_SUFFIX}`,
    /** 改名後的交付紀錄路徑：`<檔名>.delivery.pre-leokit.json`。 */
    preLeokit: `${stemPath}${PRE_LEOKIT_RECORD_SUFFIX}`,
  };
}

/**
 * 若同資料夾有交付紀錄，就把它改名為 `<檔名>.delivery.pre-leokit.json`；沒有就什麼都不做。
 * 已存在的 pre-leokit 紀錄會被直接取代：在 POSIX 系統上 rename 會覆蓋同名的目標檔，所以不需要先刪除。
 * @param {string} filePath 已寫入或確認已是最新的 HTML 檔案路徑
 * @returns {string | null} 改名後的路徑；找不到交付紀錄時為 null
 * @throws {Error} 改名失敗（例如權限不足）時丟出系統錯誤，由呼叫端印出訊息
 */
function renameDeliveryRecord(filePath) {
  const { current, preLeokit } = deliveryRecordPaths(filePath);
  // 沒有現行紀錄（例如舊圖的副本旁本來就沒有這個檔案）就不做事
  if (!existsSync(current)) {
    return null;
  }
  renameSync(current, preLeokit);
  return preLeokit;
}

/**
 * 主流程：讀樣式檔、檢查所有指定的 HTML、都沒問題才全部寫入。
 * 結果以 process.exitCode 表示：0 成功；1 有檔案或樣式檔的問題；2 沒有指定檔案。
 * @param {string[]} filePaths 命令列指定的 HTML 檔案路徑
 */
async function main(filePaths) {
  if (filePaths.length === 0) {
    console.error('用法：node .archify/leokit/apply-leokit-theme.mjs <html>...');
    console.error('請至少指定一個 archify 輸出的 HTML 檔案。');
    process.exitCode = EXIT_USAGE;
    return;
  }

  let css;
  try {
    css = await readFile(THEME_CSS_PATH, 'utf8');
  } catch (error) {
    console.error(`無法讀取樣式檔 ${THEME_CSS_PATH}（${error.code ?? error.message}）。`);
    process.exitCode = EXIT_FAILURE;
    return;
  }

  // 必要變數從樣式檔推算；推算失敗（樣式檔被改壞）時一個檔案都不處理
  let requiredVariables;
  try {
    requiredVariables = deriveRequiredVariables(css);
  } catch (error) {
    console.error(`錯誤：${THEME_CSS_PATH}\n  ${error.message}`);
    process.exitCode = EXIT_FAILURE;
    return;
  }

  // 第一階段：逐一檢查並算出新內容，不寫入；錯誤先收集起來，一次全部列出
  const prepared = [];
  let failed = false;
  for (const filePath of filePaths) {
    try {
      prepared.push(await prepareFile(filePath, css, requiredVariables));
    } catch (error) {
      failed = true;
      console.error(`錯誤：${filePath}\n  ${error.message}`);
    }
  }
  if (failed) {
    console.error('有檔案不符合條件，所有檔案都沒有被修改。');
    process.exitCode = EXIT_FAILURE;
    return;
  }

  // 第二階段：全部檢查通過，才開始寫入；內容沒變的檔案不重寫
  for (const { filePath, original, updated } of prepared) {
    if (updated === original) {
      console.log(`已是最新：${filePath}`);
    } else {
      try {
        await writeFile(filePath, updated, 'utf8');
        console.log(`已套用 LeoKit 樣式層：${filePath}`);
      } catch (error) {
        console.error(`錯誤：${filePath}\n  寫入失敗（${error.code ?? error.message}）。`);
        process.exitCode = EXIT_FAILURE;
        // 寫入失敗的 HTML 沒有改變，它的交付紀錄留在原地、不改名
        continue;
      }
    }

    // 寫入成功或確認已是最新，才把同資料夾的交付紀錄改名；改名失敗只回報錯誤，不回頭改 HTML
    try {
      const renamedTo = renameDeliveryRecord(filePath);
      if (renamedTo !== null) {
        console.log(`已將交付紀錄改名為 ${renamedTo}（樣式層改變了 HTML，原紀錄只對應加入樣式層前的內容）`);
      }
    } catch (error) {
      console.error(`錯誤：${filePath}\n  交付紀錄改名失敗（${error.code ?? error.message}）。`);
      process.exitCode = EXIT_FAILURE;
    }
  }
}

await main(process.argv.slice(2));
