// review.mjs 與 `ai-review.mjs synthesis-prompt`／`build-review` 的測試。

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

import { buildModelLabel, buildReview, COMMENT_MARKER, loadChunkResults, REVIEW_MARKER, ReviewError, runMarker } from './review.mjs';

// ai-review.mjs（命令列進入點）的絕對路徑
const CLI = join(dirname(fileURLToPath(import.meta.url)), 'ai-review.mjs');
// 測試用的 PR head SHA（40 個字元）
const HEAD = 'a'.repeat(40);
// 測試用的 run 識別字串
const RUN_ID = '123-1';
// 主要供應商與模型（run_lkai 寫在 .used 的格式）
const PRIMARY_LABEL = 'anthropic / claude-opus-5-5';
// fallback 的供應商與模型（run_lkai 寫在 .used 的格式）
const FALLBACK_LABEL = 'codex / gpt-6.2-astra';

/**
 * 產生一份 plan：每段的檔案都是 reviewed，可留言行是 1–20。
 *
 * @param {string[][]} chunkFiles 每段的檔案
 * @param {Array<object>} [extraFiles] 其他分類的檔案
 */
function makePlan(chunkFiles, extraFiles = []) {
  const files = [];
  const commentable = {};
  const chunks = chunkFiles.map((paths, i) => {
    for (const path of paths) {
      files.push({ path, oldPath: null, status: 'modified', category: 'reviewed', lines: 10, chunk: i + 1, truncated: false });
      commentable[path] = [[1, 20]];
    }
    return { index: i + 1, files: paths, lines: paths.length * 10 };
  });
  return {
    baseSha: 'b'.repeat(40),
    headSha: HEAD,
    gitattributesChanged: false,
    maxChunkLines: 6000,
    files: [...files, ...extraFiles],
    chunks,
    commentable,
  };
}

/** 包成模型的回答格式 */
const answer = (value) => `\`\`\`json\n${JSON.stringify(value)}\n\`\`\`\n`;

const finding = (path, line, severity = 'warning', title = '標題', body = '說明') => ({ path, line, severity, title, body });

/**
 * 在暫存資料夾寫出各段的 lkai 結果，執行 callback 後刪除。
 *
 * @param {Array<{ status: string | null, out: string }>} chunks status 為 null 表示沒有結果檔
 * @param {(dir: string) => void} callback
 */
function withResults(chunks, callback) {
  const dir = mkdtempSync(join(tmpdir(), 'ai-review-results-'));
  try {
    chunks.forEach((chunk, i) => {
      writeFileSync(join(dir, `chunk-${i + 1}.out`), chunk.out);
      if (chunk.status !== null) {
        writeFileSync(join(dir, `chunk-${i + 1}.status`), `${chunk.status}\n`);
      }
    });
    callback(dir);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

/**
 * 直接以 buildReview 組出結果。
 * 各段實際作答的組合（.used）以資料帶入：chunkOutputs 每一筆的 used 欄位，不經過檔案；
 * 彙整請求的組合用 options.synthesisUsed；沒有指定的 modelLabel 預設是主要組合，指定 undefined 表示沒有主要組合。
 */
function build(plan, chunkOutputs, options = {}) {
  let output;
  withResults(chunkOutputs, (dir) => {
    output = buildReview({
      plan,
      results: loadChunkResults(plan, dir).map((result, i) => ({ ...result, used: chunkOutputs[i]?.used ?? null })),
      synthesisRaw: options.synthesisRaw ?? null,
      synthesisUsed: options.synthesisUsed ?? null,
      headSha: options.headSha ?? HEAD,
      runId: RUN_ID,
      warnChunks: options.warnChunks,
      modelLabel: Object.hasOwn(options, 'modelLabel') ? options.modelLabel : PRIMARY_LABEL,
    });
  });
  return output;
}

/** 一段成功的結果；used 是這一段實際作答的組合（.used 的內容），沒有記錄時省略 */
const ok = (value, used = null) => ({ status: '0', out: answer(value), used });

/** 取出 review 本文中的標題那一行 */
const headingOf = (review) => review.body.split('\n').find((line) => line.startsWith('### 🤖 LKAIKit Review'));

/** 彙整請求的合格回答 */
const synthesisAnswer = answer({ summary: '彙整', conclusion: '結論' });

// spectra-scenario: pr-ai-review / Single chunk skips synthesis
test('只有一段時不送彙整請求，直接使用那一段的總評，並發出 inline comment', () => {
  const plan = makePlan([['apps/web/src/a.ts']]);
  const chunk = ok({ summary: '只有一段的總評', verdict: 'changes_suggested', findings: [finding('apps/web/src/a.ts', 5)] });

  withResults([chunk], (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, JSON.stringify(plan));
    const prompt = join(dir, 'synthesis.md');
    const result = spawnSync(process.execPath, [CLI, 'synthesis-prompt', '--plan', planPath, '--results', dir, '--out', prompt], {
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(existsSync(prompt), false);
  });

  const { review, outcome } = build(plan, [chunk]);
  assert.ok(review.body.startsWith(`${REVIEW_MARKER}\n${runMarker(RUN_ID)}`));
  assert.match(review.body, /只有一段的總評/);
  assert.match(review.body, /整體結論：🟡 有建議修正的問題/);
  assert.equal(review.commit_id, HEAD);
  assert.equal(review.event, 'COMMENT');
  assert.equal(review.comments.length, 1);
  assert.deepEqual(
    { path: review.comments[0].path, line: review.comments[0].line, side: review.comments[0].side },
    { path: 'apps/web/src/a.ts', line: 5, side: 'RIGHT' },
  );
  assert.ok(review.comments[0].body.endsWith(COMMENT_MARKER));
  assert.equal(outcome.verdict, 'changes_suggested');
  assert.deepEqual(outcome.failedChunks, []);
  assert.deepEqual(outcome.warnings, []);
});

// spectra-scenario: pr-ai-review / Synthesis failure falls back to chunk summaries
test('兩段以上但彙整失敗時，改列各段總評並記錄警告', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const chunks = [
    ok({ summary: '第一段總評', verdict: 'no_concerns', findings: [] }),
    ok({ summary: '第二段總評', verdict: 'no_concerns', findings: [] }),
  ];
  const { review, outcome } = build(plan, chunks, { synthesisRaw: '這不是 JSON' });
  assert.match(review.body, /- 第 1 段：第一段總評\n- 第 2 段：第二段總評/);
  assert.ok(outcome.warnings.some((warning) => warning.includes('彙整總評失敗')));
  assert.equal(outcome.verdict, 'no_concerns');
  assert.deepEqual(outcome.failedChunks, []);
});

test('兩段以上且彙整成功時，使用彙整的總評與結論；彙整提示詞附上程式計算的結論', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const chunks = [
    ok({ summary: '第一段總評', verdict: 'blocker', findings: [finding('a.ts', 3, 'blocker', '嚴重問題')] }),
    ok({ summary: '第二段總評', verdict: 'no_concerns', findings: [] }),
  ];
  withResults(chunks, (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, JSON.stringify(plan));
    const prompt = join(dir, 'synthesis.md');
    const result = spawnSync(process.execPath, [CLI, 'synthesis-prompt', '--plan', planPath, '--results', dir, '--out', prompt], {
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
    const text = readFileSync(prompt, 'utf8');
    assert.match(text, /程式計算的整體結論：🔴 有阻擋合併的問題/);
    assert.match(text, /🔴 阻擋合併｜嚴重問題（a\.ts:3）/);
    assert.doesNotMatch(text, /\|\+/); // 不附程式碼
  });

  const { review, outcome } = build(plan, chunks, {
    synthesisRaw: answer({ summary: '彙整後的總評', conclusion: '請先修正阻擋問題' }),
  });
  assert.match(review.body, /#### 總評\n\n彙整後的總評/);
  assert.match(review.body, /#### 最終結論\n\n請先修正阻擋問題/);
  assert.equal(outcome.verdict, 'blocker');
});

// spectra-scenario: pr-ai-review / One chunk fails
test('三段中一段失敗：列出失敗段落與檔案，結論為審查不完整，該段檔案的舊討論串保留', () => {
  const plan = makePlan([['a.ts'], ['b.ts', 'b.test.ts'], ['c.ts']]);
  plan.previousThreads = [{ ref: 'P1', id: 'T-b', path: 'b.ts', filePath: 'b.ts', line: 1, comment: 'x', chunk: 2, disposition: 'ask' }];
  const chunks = [
    ok({ summary: '一', verdict: 'no_concerns', findings: [finding('a.ts', 2)] }),
    { status: '1', out: '' },
    ok({ summary: '三', verdict: 'no_concerns', findings: [] }),
  ];
  const { review, outcome } = build(plan, chunks, { synthesisRaw: answer({ summary: '彙整', conclusion: '結論' }) });
  assert.deepEqual(outcome.failedChunks, [2]);
  assert.equal(outcome.verdict, 'incomplete');
  assert.match(review.body, /整體結論：⚠️ 審查不完整/);
  assert.match(review.body, /#### 審查失敗的段落\n\n- 第 2 段（`b\.ts`、`b\.test\.ts`）：lkai 執行失敗（退出碼 1）/);
  // 失敗段落上的舊討論串維持不動
  assert.deepEqual(outcome.threadActions, []);
  assert.equal(outcome.threadSummary.kept, 1);
  // 成功段落的意見照常發布
  assert.equal(review.comments.length, 1);

  // 有 🔴 意見時，結論仍是阻擋合併
  const withBlocker = build(plan, [ok({ summary: '一', verdict: 'blocker', findings: [finding('a.ts', 2, 'blocker')] }), chunks[1], chunks[2]]);
  assert.equal(withBlocker.outcome.verdict, 'blocker');
});

// spectra-scenario: pr-ai-review / Answer without a valid JSON block fails the chunk
test('回答不是合格的 JSON：該段失敗，原始回答放進摺疊區塊；回答不完整也視為失敗', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review, outcome } = build(plan, [
    { status: '0', out: '我忘了輸出 JSON </details> 還有 ```' },
    { status: '2', out: '```json\n{"summary": "被截斷' },
  ]);
  assert.deepEqual(outcome.failedChunks, [1, 2]);
  assert.match(review.body, /第 1 段（`a\.ts`）：回答格式不合格/);
  assert.match(review.body, /第 2 段（`b\.ts`）：回答不完整/);
  assert.match(review.body, /<summary>第 1 段的原始回答<\/summary>/);
  assert.match(review.body, /&lt;\/details> 還有/);
  assert.match(review.body, /\n````\n我忘了輸出 JSON/);
});

test('所有段落都失敗：總評說明沒有有效結果，結論為審查不完整', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review, outcome } = build(plan, [
    { status: '1', out: '' },
    { status: null, out: '' },
  ]);
  assert.equal(outcome.verdict, 'incomplete');
  assert.deepEqual(outcome.failedChunks, [1, 2]);
  assert.match(review.body, /沒有任何段落取得有效的審查結果/);
  assert.match(review.body, /第 2 段（`b\.ts`）：沒有這一段的執行結果/);
});

// spectra-scenario: pr-ai-review / Head commit mismatch stops publication
test('head SHA 與規劃不一致時不產出 review，命令列以 1 結束', () => {
  const plan = makePlan([['a.ts']]);
  const chunk = ok({ summary: 's', verdict: 'no_concerns', findings: [] });
  assert.throws(() => build(plan, [chunk], { headSha: 'c'.repeat(40) }), ReviewError);

  withResults([chunk], (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, JSON.stringify(plan));
    const out = join(dir, 'review');
    const result = spawnSync(
      process.execPath,
      [CLI, 'build-review', '--plan', planPath, '--results', dir, '--head-sha', 'c'.repeat(40), '--run-id', RUN_ID, '--out', out],
      { encoding: 'utf8' },
    );
    assert.equal(result.status, 1);
    assert.match(result.stderr, /head SHA/);
    assert.equal(existsSync(join(out, 'outcome.json')), false);
    assert.equal(existsSync(join(out, 'review.json')), false);
  });
});

test('命令列 build-review 寫出六個檔案', () => {
  const plan = makePlan([['a.ts']]);
  withResults([ok({ summary: 's', verdict: 'no_concerns', findings: [finding('a.ts', 99)] })], (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, JSON.stringify(plan));
    const out = join(dir, 'review');
    const result = spawnSync(
      process.execPath,
      [CLI, 'build-review', '--plan', planPath, '--results', dir, '--head-sha', HEAD, '--run-id', RUN_ID, '--out', out],
      { encoding: 'utf8' },
    );
    assert.equal(result.status, 0, result.stderr);
    for (const name of ['review.json', 'review-body-only.json', 'file-comments.json', 'file-comments-fallback.json', 'summary.md', 'outcome.json']) {
      assert.equal(existsSync(join(out, name)), true, name);
    }
    const review = JSON.parse(readFileSync(join(out, 'review.json'), 'utf8'));
    // 第 99 行不在可留言行內：🟡 改發檔案層級留言，也列在本文
    assert.equal(review.comments.length, 0);
    assert.match(review.body, /#### 無法標在程式碼行上的意見[\s\S]*`a\.ts:99`/);
    const fileComments = JSON.parse(readFileSync(join(out, 'file-comments.json'), 'utf8'));
    assert.deepEqual(fileComments.map((comment) => comment.path), ['a.ts']);
    const fallback = JSON.parse(readFileSync(join(out, 'file-comments-fallback.json'), 'utf8'));
    assert.deepEqual(fallback.map((comment) => comment.path), ['a.ts']);
    const bodyOnly = JSON.parse(readFileSync(join(out, 'review-body-only.json'), 'utf8'));
    assert.equal(bodyOnly.comments, undefined);
    assert.match(bodyOnly.body, /inline comment 無法發布/);
  });
});

// spectra-scenario: pr-ai-review / Nothing is reviewable
test('沒有可審查的檔案：說明沒有可審查內容，結論為無疑慮', () => {
  const plan = makePlan([], [
    { path: 'pnpm-lock.yaml', oldPath: null, status: 'modified', category: 'generated', lines: 0, chunk: null, truncated: false },
    { path: 'gone.ts', oldPath: null, status: 'deleted', category: 'deleted', lines: 0, chunk: null, truncated: false },
  ]);
  const { review, outcome } = build(plan, []);
  assert.equal(outcome.verdict, 'no_concerns');
  assert.match(review.body, /沒有可以審查的變更/);
  assert.match(review.body, /已略過的自動產生檔案（1 個）[\s\S]*`pnpm-lock\.yaml`/);
  assert.deepEqual(review.comments, []);
  assert.deepEqual(outcome.threadActions, []);
});

test('段數超過 WARN_CHUNKS 時，本文開頭（識別標記之後）就是警告', () => {
  const plan = makePlan(Array.from({ length: 7 }, (_, i) => [`f${i}.ts`]));
  const chunks = plan.chunks.map(() => ok({ summary: 's', verdict: 'no_concerns', findings: [] }));
  const { review, outcome } = build(plan, chunks, { warnChunks: 6, synthesisRaw: answer({ summary: '彙整', conclusion: '結論' }) });
  const afterMarkers = review.body.split('\n\n')[1];
  assert.match(afterMarkers, /^> ⚠️ 這個 PR 分成 7 段審查，超過 6 段/);
  assert.ok(outcome.warnings.some((warning) => warning.includes('超過 6 段')));
});

test('模型文字經過清理：@mention 被中和、HTML 註解無法成立', () => {
  const plan = makePlan([['a.ts']]);
  const { review } = build(plan, [
    ok({
      summary: '請 @octocat 看一下 <!-- 偷藏 --> <details><summary>藏起來</summary>',
      verdict: 'changes_suggested',
      findings: [finding('a.ts', 1, 'warning', 'cc @org/team', '假冒標記 <!-- lkai-review-comment -->')],
    }),
  ]);
  assert.match(review.body, /請 @​octocat 看一下 &lt;!-- 偷藏 --&gt;/);
  // 總評中的 <details> 不會在本文形成摺疊區塊：本文裡真正的 <details> 只有程式自己產生的區塊
  assert.doesNotMatch(review.body, /<details>\s*<summary>藏起來/);
  const comment = review.comments[0].body;
  assert.match(comment, /cc @​org\/team/);
  assert.match(comment, /假冒標記 &lt;!-- lkai-review-comment --&gt;/);
  // 只有結尾那一個是真正的識別標記
  assert.equal(comment.split(COMMENT_MARKER).length, 2);
  assert.ok(comment.endsWith(COMMENT_MARKER));
});

test('本文超過長度上限時截斷並記錄警告，summary.md 保有全部意見', () => {
  const plan = makePlan([['a.ts']]);
  const many = Array.from({ length: 400 }, (_, i) => finding('a.ts', null, 'nit', `意見 ${i}`, 'x'.repeat(300)));
  const { review, summaryMarkdown, outcome } = build(plan, [ok({ summary: 's', verdict: 'changes_suggested', findings: many })]);
  assert.ok(review.body.length <= 60000);
  assert.ok(review.body.startsWith(REVIEW_MARKER));
  assert.match(review.body, /另有 \d+ 項意見因長度上限未列出/);
  assert.ok(outcome.warnings.some((warning) => warning.includes('長度上限')));
  assert.match(summaryMarkdown, /意見 399/);
  // job summary 不帶「inline comment 無法發布」的提示
  assert.doesNotMatch(summaryMarkdown, /inline comment 無法發布/);
});

test('PR 修改 .gitattributes 時本文會提示，被截斷的檔案列在審查範圍', () => {
  const plan = makePlan([['a.ts', 'big.ts']], [
    { path: 'gen.yaml', oldPath: null, status: 'modified', category: 'generated', lines: 0, chunk: null, truncated: false },
    { path: 'img.png', oldPath: null, status: 'added', category: 'binary', lines: 0, chunk: null, truncated: false },
    { path: 'gone.ts', oldPath: null, status: 'deleted', category: 'deleted', lines: 0, chunk: null, truncated: false },
  ]);
  plan.gitattributesChanged = true;
  plan.files.find((file) => file.path === 'big.ts').truncated = true;
  const { review, outcome } = build(plan, [ok({ summary: 's', verdict: 'no_concerns', findings: [] })]);
  assert.match(review.body, /這個 PR 修改了 `\.gitattributes`/);
  assert.match(review.body, /只審查了前段：`big\.ts`/);
  assert.deepEqual(outcome.threadActions, []);
});

// spectra-scenario: pr-ai-review / Model text is sanitized
test('落到本文的意見：模型給的 path 放進無法跳出的 code span', () => {
  const plan = makePlan([['a.ts']]);
  const { review } = build(plan, [
    ok({ summary: 's', verdict: 'changes_suggested', findings: [finding('x` @org/team <!-- y', null, 'nit', 't', 'b')] }),
  ]);
  // 路徑含一個反引號，所以用兩個反引號包住；@ 與 <!-- 都在 code span 內，不會生效
  assert.match(review.body, /（``x` @org\/team <!-- y``）/);
  assert.equal(review.comments.length, 0);
});

test('失敗原因中的模型原文會被清理後才放進本文', () => {
  const plan = makePlan([['a.ts']]);
  const { review } = build(plan, [{ status: '0', out: '```json\n@octocat <!-- 偷藏\n```' }]);
  const line = review.body.split('\n').find((text) => text.startsWith('- 第 1 段'));
  assert.ok(line, review.body);
  assert.match(line, /回答格式不合格/);
  assert.doesNotMatch(line, /@octocat/);
  assert.doesNotMatch(line, /<!--/);
});

// spectra-scenario: pr-ai-review / Findings are routed to inline comments or the body / finding routing
test('意見指向其他段的檔案時不發成 inline comment：模型沒看過那個檔案的內容，🟡 改發檔案層級留言', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review, fileComments } = build(
    plan,
    [
      ok({ summary: '一', verdict: 'changes_suggested', findings: [finding('b.ts', 5, 'warning', '猜測的問題'), finding('a.ts', 3)] }),
      ok({ summary: '二', verdict: 'no_concerns', findings: [] }),
    ],
    { synthesisRaw: answer({ summary: '彙整', conclusion: '結論' }) },
  );
  assert.deepEqual(
    review.comments.map((comment) => `${comment.path}:${comment.line}`),
    ['a.ts:3'],
  );
  assert.match(review.body, /猜測的問題\*\*（`b\.ts:5`）/);
  assert.deepEqual(fileComments.map((comment) => comment.path), ['b.ts']);
});

test('標題的換行換成空白，內文未閉合的 code fence 會補上，不會吞掉後面的本文', () => {
  const plan = makePlan([['a.ts']]);
  const { review } = build(plan, [
    ok({
      summary: '總評',
      verdict: 'changes_suggested',
      findings: [finding('a.ts', null, 'nit', '第一行\n第二行', '範例：\n```ts\nconst a = 1;'), finding('a.ts', null, 'nit', '下一項', 'x')],
    }),
  ]);
  assert.match(review.body, /\*\*第一行 第二行\*\*/);
  // 補上的結尾 fence 在下一項意見之前
  const closedAt = review.body.indexOf('const a = 1;\n  ```');
  assert.ok(closedAt > 0, review.body);
  assert.ok(closedAt < review.body.indexOf('下一項'));
});

// spectra-scenario: pr-ai-review / Confirmed fix resolves the thread with a reply
// spectra-scenario: pr-ai-review / Unfixed issue keeps the thread open
// spectra-scenario: pr-ai-review / Thread on a renamed file follows the file / which threads are resolved
test('上一輪的討論串：只有確認已修正與檔案已沒有變更的會收掉，並附上回覆', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const thread = (ref, path, disposition, chunk = null, line = 3) => ({ ref, id: `T-${ref}`, path, filePath: path, line, comment: 'x', chunk, disposition });
  plan.previousThreads = [
    thread('P1', 'a.ts', 'ask', 1),
    thread('P2', 'a.ts', 'ask', 1, 7),
    thread('P3', 'a.ts', 'ask', 1, 9),
    thread('P4', 'b.ts', 'ask', 2),
    thread('P5', 'kept.ts', 'no-longer-changed'),
    thread('P6', 'gone.ts', 'deleted'),
    thread('P7', 'big.ts', 'keep'),
  ];
  const { review, outcome } = build(
    plan,
    [
      ok({
        summary: '一',
        verdict: 'no_concerns',
        findings: [],
        previousThreads: [
          { ref: 'P1', fixed: true, note: '已改用 @octocat 建議的寫法\n<!-- x -->' },
          { ref: 'P2', fixed: false, note: '仍然存在' },
          // P3 沒有判斷；P4 不屬於這一段，判斷會被忽略
          { ref: 'P4', fixed: true, note: '不是這一段的討論串' },
        ],
      }),
      { status: '1', out: '' },
    ],
  );
  assert.deepEqual(
    outcome.threadActions.map((action) => [action.id, action.reason]),
    [
      ['T-P1', 'fixed'],
      ['T-P5', 'no-longer-changed'],
      ['T-P6', 'deleted'],
    ],
  );
  const fixedReply = outcome.threadActions[0].reply;
  assert.match(fixedReply, /^✅ 新一輪 AI 審查（aaaaaaa）確認這個問題已修正：已改用 @\u200Boctocat 建議的寫法 &lt;!-- x --&gt;$/);
  assert.match(outcome.threadActions[1].reply, /沒有可審查的內容（aaaaaaa）/);
  assert.match(outcome.threadActions[2].reply, /已在最新的變更中刪除（aaaaaaa）/);
  assert.deepEqual(outcome.threadSummary, { fixed: 1, notFixed: 2, noLongerChanged: 2, kept: 2, nit: 0 });
  // 仍未收掉的討論串（未修正、沒有判斷、失敗段落、保留）都是 warning，計入整體結論
  assert.equal(outcome.verdict, 'incomplete');
  assert.match(review.body, /#### 上一輪意見的追蹤/);
  assert.match(review.body, /- 確認已修正並收掉：1 則/);
  assert.match(review.body, /- 仍未修正或沒有判斷（維持未 resolve）：2 則（`a\.ts:7`、`a\.ts:9`）/);
  assert.match(review.body, /- 檔案已沒有可審查的變更而收掉：2 則/);
  assert.match(review.body, /- 這一輪沒有重新審查而維持不動：2 則/);
});

test('沒有上一輪的討論串時，本文不出現追蹤區塊', () => {
  const plan = makePlan([['a.ts']]);
  const { review, outcome } = build(plan, [ok({ summary: 's', verdict: 'no_concerns', findings: [] })]);
  assert.doesNotMatch(review.body, /上一輪意見的追蹤/);
  assert.deepEqual(outcome.threadActions, []);
  assert.deepEqual(outcome.threadSummary, { fixed: 0, notFixed: 0, noLongerChanged: 0, kept: 0, nit: 0 });
});

// spectra-scenario: pr-ai-review / Findings are routed to inline comments or the body / finding routing
// spectra-scenario: pr-ai-review / Optional suggestions stay in the body
// spectra-scenario: pr-ai-review / Rejected review falls back to a body-only review
// spectra-scenario: pr-ai-review / Lost file-level comment response is not duplicated
test('依嚴重程度分流：🟢 只列在本文，🔴／🟡 不能標在行上時改發檔案層級留言，改發本文版時路徑在 diff 內的 🔴／🟡 都改發', () => {
  const plan = makePlan([['a.ts'], ['b.ts']], [
    { path: 'gen.yaml', oldPath: null, status: 'modified', category: 'generated', lines: 0, chunk: null, truncated: false },
  ]);
  const { review, bodyOnly, fileComments, fallbackFileComments, outcome } = build(
    plan,
    [
      ok({
        summary: '一',
        verdict: 'changes_suggested',
        findings: [
          finding('a.ts', 5, 'warning', '可以標在行上'),
          finding('a.ts', 6, 'nit', '可選的建議'),
          finding('a.ts', null, 'blocker', '整個檔案的問題'),
          finding('gen.yaml', 3, 'warning', '自動產生檔的問題'),
          finding('docs/missing.md', 1, 'blocker', '不在 diff 內'),
        ],
      }),
      ok({ summary: '二', verdict: 'no_concerns', findings: [] }),
    ],
    { synthesisRaw: answer({ summary: '彙整', conclusion: '結論' }) },
  );

  assert.deepEqual(review.comments.map((comment) => `${comment.path}:${comment.line}`), ['a.ts:5']);
  assert.deepEqual(fileComments.map((comment) => comment.path), ['a.ts', 'gen.yaml']);
  assert.match(fileComments[0].body, /^\*\*🔴 阻擋合併｜整個檔案的問題\*\*/);
  // 檔案層級留言在識別標記之前帶著這次 run 的標記；inline comment 不帶
  assert.ok(fileComments.every((comment) => comment.body.endsWith(`\n\n${runMarker(RUN_ID)}\n${COMMENT_MARKER}`)));
  assert.ok(review.comments.every((comment) => !comment.body.includes(runMarker(RUN_ID))));
  // 改發本文版時：inline 的那一則也改發檔案層級留言；不在 diff 內與 🟢 的不發
  assert.deepEqual(
    fallbackFileComments.map((comment) => comment.body.split('\n')[0]),
    ['**🔴 阻擋合併｜整個檔案的問題**', '**🟡 建議修正｜可以標在行上**', '**🟡 建議修正｜自動產生檔的問題**'],
  );
  assert.equal(outcome.fileCommentCount, 2);
  assert.equal(outcome.verdict, 'blocker');

  // 本文：說明三種情況，不在 diff 內的 🔴 標上 ⚠️；inline 的意見不重複列出
  assert.match(review.body, /🔴／🟡 的意見另外以檔案層級留言發布，resolve 前會擋合併。/);
  assert.match(review.body, /🟢 可選優化只列在這裡，不擋合併。/);
  assert.match(review.body, /標示 ⚠️ 的意見找不到對應的檔案，無法留言，不會擋合併，請人工判斷。/);
  assert.match(review.body, /- ⚠️ 🔴 阻擋合併｜\*\*不在 diff 內\*\*（`docs\/missing\.md:1`）/);
  assert.match(review.body, /- 🟢 可選優化｜\*\*可選的建議\*\*（`a\.ts:6`）/);
  assert.doesNotMatch(review.body, /可以標在行上/);
  assert.match(bodyOnly.body, /可以標在行上\*\*（`a\.ts:5`）/);
});

test('只有 🟢 意見時沒有檔案層級留言，本文只說明 🟢 不擋合併，結論為沒有擋合併的問題', () => {
  const plan = makePlan([['a.ts']]);
  const { review, fileComments, fallbackFileComments, outcome } = build(plan, [
    ok({ summary: 's', verdict: 'changes_suggested', findings: [finding('a.ts', 2, 'nit', '小建議')] }),
  ]);
  assert.deepEqual(review.comments, []);
  assert.deepEqual(fileComments, []);
  assert.deepEqual(fallbackFileComments, []);
  assert.equal(outcome.verdict, 'no_concerns');
  assert.match(review.body, /整體結論：🟢 沒有擋合併的問題/);
  assert.match(review.body, /🟢 可選優化只列在這裡，不擋合併。/);
  assert.doesNotMatch(review.body, /檔案層級留言/);
});

// spectra-scenario: pr-ai-review / Earlier optional suggestion is resolved without a judgement
// spectra-scenario: pr-ai-review / Optional suggestions alone keep the verdict clear / overall verdict
test('上一輪的 🟢 討論串直接回覆並收掉；這一輪沒有收掉的 🔴／🟡 討論串計入整體結論', () => {
  const thread = (ref, severity, disposition, chunk = null) => ({
    ref, id: `T-${ref}`, path: 'a.ts', filePath: 'a.ts', line: 3, comment: 'x', severity, chunk, disposition,
  });
  const run = (judgement, severity) => {
    const plan = makePlan([['a.ts']]);
    plan.previousThreads = [thread('P1', 'nit', 'nit'), thread('P2', severity, 'ask', 1)];
    return build(plan, [
      ok({ summary: 's', verdict: 'no_concerns', findings: [finding('a.ts', 2, 'nit')], previousThreads: [{ ref: 'P2', fixed: judgement, note: '說明' }] }),
    ]);
  };

  const notFixed = run(false, 'warning');
  assert.deepEqual(notFixed.outcome.threadActions.map((action) => [action.id, action.reason]), [['T-P1', 'nit']]);
  assert.match(notFixed.outcome.threadActions[0].reply, /^✅ 🟢 可選優化不擋合併，收掉這則討論串（aaaaaaa）/);
  assert.equal(notFixed.outcome.threadSummary.nit, 1);
  assert.match(notFixed.review.body, /- 🟢 可選優化不擋合併而收掉：1 則/);
  assert.equal(notFixed.outcome.verdict, 'changes_suggested');

  assert.equal(run(false, 'blocker').outcome.verdict, 'blocker');
  // 確認已修正的討論串會被收掉，不再計入；只剩 🟢 意見
  const fixed = run(true, 'blocker');
  assert.deepEqual(fixed.outcome.threadActions.map((action) => action.reason), ['nit', 'fixed']);
  assert.equal(fixed.outcome.verdict, 'no_concerns');
});

test('彙整提示詞的整體結論計入仍未收掉的上一輪討論串，並說明有幾則', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  plan.previousThreads = [
    { ref: 'P1', id: 'T-1', path: 'a.ts', filePath: 'a.ts', line: 1, comment: 'x', severity: 'warning', chunk: null, disposition: 'keep' },
  ];
  const chunks = [ok({ summary: '一', verdict: 'no_concerns', findings: [] }), ok({ summary: '二', verdict: 'no_concerns', findings: [] })];
  withResults(chunks, (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, JSON.stringify(plan));
    const prompt = join(dir, 'synthesis.md');
    const result = spawnSync(process.execPath, [CLI, 'synthesis-prompt', '--plan', planPath, '--results', dir, '--out', prompt], {
      encoding: 'utf8',
    });
    assert.equal(result.status, 0, result.stderr);
    const text = readFileSync(prompt, 'utf8');
    assert.match(text, /程式計算的整體結論：🟡 有建議修正的問題/);
    assert.match(text, /另有 1 則上一輪留下、這一輪仍未收掉的 🔴／🟡 意見，已計入整體結論。/);
  });
  const { outcome } = build(plan, chunks, { synthesisRaw: answer({ summary: '彙整', conclusion: '結論' }) });
  assert.equal(outcome.verdict, 'changes_suggested');
});

test('規劃檔不是合法的 JSON 時，命令列以 1 結束並印出可讀的訊息，不印出 stack trace', () => {
  withResults([], (dir) => {
    const planPath = join(dir, 'plan.json');
    writeFileSync(planPath, '{ 壞掉的 JSON');
    for (const args of [
      ['build-review', '--plan', planPath, '--results', dir, '--head-sha', HEAD, '--run-id', RUN_ID, '--out', join(dir, 'review')],
      ['synthesis-prompt', '--plan', planPath, '--results', dir, '--out', join(dir, 'synthesis.md')],
    ]) {
      const result = spawnSync(process.execPath, [CLI, ...args], { encoding: 'utf8' });
      assert.equal(result.status, 1, `${args[0]}：${result.stderr}`);
      assert.match(result.stderr, /規劃檔 .*plan\.json 不是合法的 JSON/);
      assert.doesNotMatch(result.stderr, /\n\s+at /);
    }
  });
});

// spectra-scenario: pr-ai-review / Long file lists do not push findings out of the body
// spectra-scenario: pr-ai-review / Oversized body is truncated
test('自動產生檔很多時，本文的清單只列 100 個並註明數量，意見仍留在本文，job summary 列出完整清單', () => {
  const generated = Array.from({ length: 3000 }, (_, i) => ({
    path: `.agents/skills/very/long/generated/path/number-${String(i).padStart(4, '0')}/SKILL.md`,
    oldPath: null,
    status: 'modified',
    category: 'generated',
    lines: 0,
    chunk: null,
    truncated: false,
  }));
  const plan = makePlan([['a.ts']], generated);
  const { review, summaryMarkdown, outcome } = build(plan, [
    ok({ summary: 's', verdict: 'no_concerns', findings: [finding('a.ts', 2, 'nit', '仍然看得到的意見')] }),
  ]);
  assert.ok(review.body.length <= 60000, `本文長度 ${review.body.length}`);
  assert.match(review.body, /已略過的自動產生檔案（3000 個）/);
  assert.match(review.body, /number-0099\/SKILL\.md/);
  assert.doesNotMatch(review.body, /number-0100\/SKILL\.md/);
  assert.match(review.body, /- …另有 2900 個，完整清單在這次 workflow run 的 job summary/);
  // 清單有上限後，本文不必截斷，意見也不會被擠掉
  assert.match(review.body, /仍然看得到的意見/);
  assert.ok(!outcome.warnings.some((warning) => warning.includes('長度上限')));
  assert.match(summaryMarkdown, /number-2999\/SKILL\.md/);
  assert.doesNotMatch(summaryMarkdown, /另有 2900 個/);
});

// ---------------------------------------------------------------------------
// 標題的模型標籤：由 build-review 依「實際被採用」的請求組出
// ---------------------------------------------------------------------------

test('buildModelLabel：依送出順序列出，重複的只列第一次，以「、」串接', () => {
  assert.equal(buildModelLabel([PRIMARY_LABEL], PRIMARY_LABEL), PRIMARY_LABEL);
  assert.equal(buildModelLabel([PRIMARY_LABEL, FALLBACK_LABEL], PRIMARY_LABEL), `${PRIMARY_LABEL}、${FALLBACK_LABEL}`);
  // 順序依送出順序，不是依字母排序
  assert.equal(buildModelLabel([FALLBACK_LABEL, PRIMARY_LABEL], PRIMARY_LABEL), `${FALLBACK_LABEL}、${PRIMARY_LABEL}`);
  // 重複的組合保留第一次出現的位置
  assert.equal(
    buildModelLabel([PRIMARY_LABEL, FALLBACK_LABEL, PRIMARY_LABEL, FALLBACK_LABEL], PRIMARY_LABEL),
    `${PRIMARY_LABEL}、${FALLBACK_LABEL}`,
  );
  // 全部相同只列一個
  assert.equal(buildModelLabel([FALLBACK_LABEL, FALLBACK_LABEL], PRIMARY_LABEL), FALLBACK_LABEL);
});

test('buildModelLabel：略過 null、undefined、空字串與只有空白的項目', () => {
  assert.equal(buildModelLabel([null, FALLBACK_LABEL, undefined, '', '  ', PRIMARY_LABEL], PRIMARY_LABEL), `${FALLBACK_LABEL}、${PRIMARY_LABEL}`);
  // 前後的空白不影響去重
  assert.equal(buildModelLabel([`${FALLBACK_LABEL}\n`, ` ${FALLBACK_LABEL}`], PRIMARY_LABEL), FALLBACK_LABEL);
});

test('buildModelLabel：全部被略過或沒有請求時回傳主要組合；主要組合也沒有時回傳空字串', () => {
  assert.equal(buildModelLabel([null, '', undefined], PRIMARY_LABEL), PRIMARY_LABEL);
  assert.equal(buildModelLabel([], PRIMARY_LABEL), PRIMARY_LABEL);
  assert.equal(buildModelLabel([null, ''], undefined), '');
  assert.equal(buildModelLabel([], undefined), '');
});

// spectra-scenario: pr-ai-review / Primary failure is answered by the fallback model / Anthropic credits are exhausted
test('單段改用 fallback 並取得有效結果：標題是 fallback 的組合，不含主要組合', () => {
  const plan = makePlan([['a.ts']]);
  const { review } = build(plan, [ok({ summary: '總評', verdict: 'no_concerns', findings: [] }, FALLBACK_LABEL)]);

  assert.equal(headingOf(review), `### 🤖 LKAIKit Review（${FALLBACK_LABEL}）`);
  assert.doesNotMatch(headingOf(review), /anthropic/);
});

// spectra-scenario: pr-ai-review / Mixed providers are all named in the heading
// spectra-scenario: pr-ai-review / Mixed providers are all named in the heading / second chunk falls back
test('兩段都有效、第 2 段改用 fallback、彙整被採用：標題依送出順序列出兩個組合，重複的只列一次', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review } = build(
    plan,
    [
      ok({ summary: '一', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
      ok({ summary: '二', verdict: 'no_concerns', findings: [] }, FALLBACK_LABEL),
    ],
    { synthesisRaw: synthesisAnswer, synthesisUsed: PRIMARY_LABEL },
  );

  assert.equal(headingOf(review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}、${FALLBACK_LABEL}）`);
});

// spectra-scenario: pr-ai-review / Mixed providers are all named in the heading
test('被採用的彙整的組合排在各段之後：各段都用主要組合、彙整改用 fallback 時兩個都列出', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review } = build(
    plan,
    [
      ok({ summary: '一', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
      ok({ summary: '二', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
    ],
    { synthesisRaw: synthesisAnswer, synthesisUsed: FALLBACK_LABEL },
  );

  assert.equal(headingOf(review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}、${FALLBACK_LABEL}）`);
});

test('回答格式不合格的段落不列入標題：就算那一段是 fallback 作答、退出碼也是 0', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);

  // 只有一段，而且它的回答格式不合格：沒有任何有效結果，標題退回主要組合
  const onlyInvalid = build(plan, [
    { status: '0', out: '我忘了輸出 JSON', used: FALLBACK_LABEL },
    { status: '1', out: '', used: null },
  ]);
  assert.equal(headingOf(onlyInvalid.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);

  // 另一段有效時，只列有效那一段的組合；只有一段有效，不會有彙整
  const oneValid = build(plan, [
    ok({ summary: '一', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
    { status: '0', out: '```json\n{"summary": 壞掉\n```', used: FALLBACK_LABEL },
  ]);
  assert.equal(headingOf(oneValid.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
  assert.deepEqual(oneValid.outcome.failedChunks, [2]);
});

test('失敗的段落不列入標題：主要與 fallback 都失敗時，.used 是 fallback 的組合也不列入', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const { review } = build(plan, [
    ok({ summary: '一', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
    // 退出碼 64：兩次嘗試都失敗，.used 記的是最後一次嘗試（fallback）的組合
    { status: '64', out: '', used: FALLBACK_LABEL },
  ]);

  assert.equal(headingOf(review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
});

test('彙整沒有被採用時，彙整的組合不列入標題：解析失敗、沒有彙整結果、或有效段落不到兩段', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const validChunks = [
    ok({ summary: '一', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
    ok({ summary: '二', verdict: 'no_concerns', findings: [] }, PRIMARY_LABEL),
  ];

  // 彙整的回答不是合格的 JSON：改列各段總評，彙整的組合（fallback）不列入
  const unparsable = build(plan, validChunks, { synthesisRaw: '這不是 JSON', synthesisUsed: FALLBACK_LABEL });
  assert.equal(headingOf(unparsable.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
  assert.ok(unparsable.outcome.warnings.some((warning) => warning.includes('彙整總評失敗')));

  // 沒有彙整結果（彙整請求失敗，沒有回答可用），就算還留著 .used 也不列入
  const missing = build(plan, validChunks, { synthesisRaw: null, synthesisUsed: FALLBACK_LABEL });
  assert.equal(headingOf(missing.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);

  // 只有一段有效時不採用彙整（即使有彙整回答），彙整的組合不列入
  const oneValid = build(plan, [validChunks[0], { status: '1', out: '', used: FALLBACK_LABEL }], {
    synthesisRaw: synthesisAnswer,
    synthesisUsed: FALLBACK_LABEL,
  });
  assert.equal(headingOf(oneValid.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
});

test('有效段落或被採用的彙整的 .used 遺失時，只略過那一筆，其他照常列出', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);

  // 第 1 段的 .used 遺失（null）：只列第 2 段與彙整的組合
  const firstMissing = build(
    plan,
    [
      ok({ summary: '一', verdict: 'no_concerns', findings: [] }, null),
      ok({ summary: '二', verdict: 'no_concerns', findings: [] }, FALLBACK_LABEL),
    ],
    { synthesisRaw: synthesisAnswer, synthesisUsed: null },
  );
  assert.equal(headingOf(firstMissing.review), `### 🤖 LKAIKit Review（${FALLBACK_LABEL}）`);

  // 全部遺失：退回主要組合
  const allMissing = build(
    plan,
    [ok({ summary: '一', verdict: 'no_concerns', findings: [] }, null), ok({ summary: '二', verdict: 'no_concerns', findings: [] }, '')],
    { synthesisRaw: synthesisAnswer, synthesisUsed: null },
  );
  assert.equal(headingOf(allMissing.review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
});

test('沒有任何有效結果：標題是主要組合；連主要組合都沒有時標題不帶括號', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const failedChunks = [
    { status: '1', out: '', used: FALLBACK_LABEL },
    { status: '2', out: '```json\n{"summary": "被截斷', used: PRIMARY_LABEL },
  ];
  assert.equal(headingOf(build(plan, failedChunks).review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
  assert.equal(headingOf(build(plan, failedChunks, { modelLabel: undefined }).review), '### 🤖 LKAIKit Review');

  // 沒有可審查的檔案（沒有任何段落）時也一樣
  const noChunks = makePlan([]);
  assert.equal(headingOf(build(noChunks, []).review), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
  assert.equal(headingOf(build(noChunks, [], { modelLabel: undefined }).review), '### 🤖 LKAIKit Review');
});

/**
 * 以命令列執行 build-review，回傳 review 本文中的標題那一行。
 * plan 寫在 dir 底下的 plan.json，各段結果與 .used 也由呼叫端先寫在 dir 底下。
 *
 * @param {string} dir 放 plan 與各段結果的暫存資料夾
 * @param {object} plan plan.json 的內容
 * @param {string[]} extraArgs 要多加的命令列參數（例如 --synthesis、--model-label）
 * @returns {string | undefined}
 */
function buildReviewHeadingByCli(dir, plan, extraArgs) {
  const planPath = join(dir, 'plan.json');
  writeFileSync(planPath, JSON.stringify(plan));
  const out = join(dir, 'review');
  const result = spawnSync(
    process.execPath,
    [CLI, 'build-review', '--plan', planPath, '--results', dir, '--head-sha', HEAD, '--run-id', RUN_ID, ...extraArgs, '--out', out],
    { encoding: 'utf8' },
  );
  assert.equal(result.status, 0, result.stderr);
  return headingOf(JSON.parse(readFileSync(join(out, 'review.json'), 'utf8')));
}

// spectra-scenario: pr-ai-review / Mixed providers are all named in the heading
test('命令列 build-review 讀取各段與彙整的 .used：只取第一行，只列有效的段落，空檔與遺失的略過', () => {
  const plan = makePlan([['a.ts'], ['b.ts'], ['c.ts'], ['d.ts'], ['e.ts']]);
  const valid = ok({ summary: '總評', verdict: 'no_concerns', findings: [] });
  const chunks = [valid, valid, valid, valid, { status: '1', out: '' }];

  withResults(chunks, (dir) => {
    // 第 1 段：多行時只取第一行；第 2 段：fallback；第 3 段：空檔；第 4 段：沒有 .used；第 5 段：失敗（不列入）
    writeFileSync(join(dir, 'chunk-1.out.used'), `${PRIMARY_LABEL}\n${FALLBACK_LABEL}\n`);
    writeFileSync(join(dir, 'chunk-2.out.used'), `${FALLBACK_LABEL}\n`);
    writeFileSync(join(dir, 'chunk-3.out.used'), '');
    writeFileSync(join(dir, 'chunk-5.out.used'), 'openai / gpt-test\n');
    // 彙整結果有被採用，它的 .used 是主要組合（和第 1 段重複，只列一次）
    writeFileSync(join(dir, 'synthesis.out'), synthesisAnswer);
    writeFileSync(join(dir, 'synthesis.out.used'), `${PRIMARY_LABEL}\n`);

    const heading = buildReviewHeadingByCli(dir, plan, ['--synthesis', join(dir, 'synthesis.out'), '--model-label', PRIMARY_LABEL]);
    assert.equal(heading, `### 🤖 LKAIKit Review（${PRIMARY_LABEL}、${FALLBACK_LABEL}）`);
  });
});

test('命令列 build-review：沒有任何可用的 .used 時，標題使用 --model-label；沒有 --model-label 時不帶括號', () => {
  const plan = makePlan([['a.ts'], ['b.ts']]);
  const chunks = [ok({ summary: '一', verdict: 'no_concerns', findings: [] }), ok({ summary: '二', verdict: 'no_concerns', findings: [] })];

  withResults(chunks, (dir) => {
    // 各段與彙整都沒有 .used；彙整的 .used 也遺失
    writeFileSync(join(dir, 'synthesis.out'), synthesisAnswer);
    const synthesisArgs = ['--synthesis', join(dir, 'synthesis.out')];

    assert.equal(buildReviewHeadingByCli(dir, plan, [...synthesisArgs, '--model-label', PRIMARY_LABEL]), `### 🤖 LKAIKit Review（${PRIMARY_LABEL}）`);
    assert.equal(buildReviewHeadingByCli(dir, plan, synthesisArgs), '### 🤖 LKAIKit Review');
  });
});
