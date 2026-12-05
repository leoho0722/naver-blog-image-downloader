// lkai-helpers.sh 的單元測試（node:test）
//
// 做法：在暫存資料夾放一個假的 lkai（bash script）並把它放在 PATH 最前面，再用 bash 載入
// lkai-helpers.sh、呼叫裡面的函式，檢查呼叫了幾次 lkai、帶了哪些引數，以及寫出的檔案與輸出。
//
// 執行方式：node --test .github/scripts/lkai-helpers.test.mjs
// 想用其他 bash 執行（例如 macOS 內建的 3.2）：LKAI_TEST_BASH=/bin/bash node --test .github/scripts/lkai-helpers.test.mjs

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, it } from 'node:test';
import { fileURLToPath } from 'node:url';

// 要用來執行測試的 bash；沒指定就用 PATH 上的 bash。
const BASH = process.env.LKAI_TEST_BASH || 'bash';

// 被測試的 lkai-helpers.sh 的絕對路徑。
const HELPERS_PATH = path.join(path.dirname(fileURLToPath(import.meta.url)), 'lkai-helpers.sh');

// 主要供應商與模型。
const PRIMARY_PROVIDER = 'anthropic';
const PRIMARY_MODEL = 'claude-opus-5-5';
const PRIMARY_LABEL = `${PRIMARY_PROVIDER} / ${PRIMARY_MODEL}`;

// fallback 的供應商與模型。
const FALLBACK_PROVIDER = 'codex';
const FALLBACK_MODEL = 'gpt-6.2-astra';
const FALLBACK_LABEL = `${FALLBACK_PROVIDER} / ${FALLBACK_MODEL}`;

// 啟用 fallback 時要放進環境變數的設定。
const FALLBACK_ENV = {
  LKAI_FALLBACK_PROVIDER: FALLBACK_PROVIDER,
  LKAI_FALLBACK_MODEL: FALLBACK_MODEL,
};

// 呼叫端（例如 PR AI 審查的 review_chunk）會加在 lkai 後面的選項。
const CALLER_OPTIONS = '--max-output-tokens 32000 --timeout 300';

// run_lkai 在說明行裡寫的內容：主要供應商失敗，改用 fallback。
function fallbackNote(primaryExitCode) {
  return `主要供應商 ${PRIMARY_LABEL} 失敗（退出碼 ${primaryExitCode}），改用 fallback ${FALLBACK_LABEL} 重送`;
}

// 假的 lkai：把完整引數寫一行到 $FAKE_LKAI_LOG，依 --provider 決定行為。
//   - 退出碼從環境變數 FAKE_LKAI_EXIT_<供應商> 讀，沒設定就是 0
//   - stdout 印「answer from <供應商>/<模型>」
//   - stderr 預設印「stderr from <供應商>」；FAKE_LKAI_STDERR_MODE 是 no-newline 時結尾不換行，是 none 時不印
// 注意：這段 script 放在 JS 的樣板字串裡，所以不能出現 ${ 與反斜線。
const FAKE_LKAI = `#!/usr/bin/env bash
echo "$*" >>"$FAKE_LKAI_LOG"
provider=""
model=""
while [ $# -gt 0 ]; do
  case "$1" in
    --provider) provider="$2"; shift 2 ;;
    --model) model="$2"; shift 2 ;;
    *) shift ;;
  esac
done
echo "answer from $provider/$model"
case "$FAKE_LKAI_STDERR_MODE" in
  none) ;;
  no-newline) echo -n "stderr from $provider" >&2 ;;
  *) echo "stderr from $provider" >&2 ;;
esac
code="$(printenv "FAKE_LKAI_EXIT_$provider")"
[ -n "$code" ] || code=0
exit "$code"
`;

// 目前這個案例用的暫存資料夾與檔案路徑（beforeEach 建立、afterEach 刪除）。
let ctx;

// 建立暫存資料夾：放假 lkai、提示詞檔、呼叫記錄與輸出檔的位置。
function createContext() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lkai-helpers-test-'));
  const binDir = path.join(dir, 'bin');
  fs.mkdirSync(binDir);
  const lkaiPath = path.join(binDir, 'lkai');
  fs.writeFileSync(lkaiPath, FAKE_LKAI);
  fs.chmodSync(lkaiPath, 0o755);
  const promptFile = path.join(dir, 'prompt.md');
  fs.writeFileSync(promptFile, '請審查這段 diff\n');
  return {
    dir,
    binDir,
    promptFile,
    outputFile: path.join(dir, 'answer.out'),
    logFile: path.join(dir, 'lkai-calls.log'),
  };
}

// 在 bash 裡先載入 lkai-helpers.sh 再執行 body。
//   body    要執行的 bash 內容；可用 $PROMPT（提示詞檔）、$OUT（輸出檔）與 $DIR（暫存資料夾）
//   env     要額外設定的環境變數，會蓋掉預設值
// 回傳 { stdout, stderr, status }。
function runHelpers(body, { env = {} } = {}) {
  const childEnv = { ...process.env };
  // 清掉外面可能帶進來的設定（尤其是 CI 上的 GITHUB_ACTIONS=true 會讓 print_untrusted_text 加上 ::stop-commands::）
  for (const key of Object.keys(childEnv)) {
    if (key.startsWith('LKAI_') || key.startsWith('FAKE_LKAI_') || key === 'GITHUB_ACTIONS') {
      delete childEnv[key];
    }
  }
  Object.assign(childEnv, {
    PATH: `${ctx.binDir}${path.delimiter}${process.env.PATH}`,
    HELPERS: HELPERS_PATH,
    PROMPT: ctx.promptFile,
    OUT: ctx.outputFile,
    DIR: ctx.dir,
    FAKE_LKAI_LOG: ctx.logFile,
    LKAI_PROVIDER: PRIMARY_PROVIDER,
    LKAI_MODEL: PRIMARY_MODEL,
    ...env,
  });
  const result = spawnSync(BASH, ['-c', `source "$HELPERS"\n${body}`, 'bash'], {
    env: childEnv,
    encoding: 'utf8',
  });
  assert.equal(result.error, undefined, `無法執行 bash：${result.error}`);
  return { stdout: result.stdout, stderr: result.stderr, status: result.status };
}

// 執行 run_lkai，把它自己的 stdout 與 stderr 分別導到檔案，讓測試分得出「run_lkai 的輸出」和「測試印的 status」。
// 回傳 { status（run_lkai 的回傳值）, runStdout, runStderr, outerStdout, outerStderr }。
function runRunLkai({ env = {}, options = CALLER_OPTIONS } = {}) {
  const result = runHelpers(
    [
      `run_lkai "$PROMPT" "$OUT" ${options} >"$DIR/run.stdout" 2>"$DIR/run.stderr"`,
      'echo "status=$?"',
    ].join('\n'),
    { env },
  );
  return {
    status: parseStatus(result.stdout),
    runStdout: fs.readFileSync(path.join(ctx.dir, 'run.stdout'), 'utf8'),
    runStderr: fs.readFileSync(path.join(ctx.dir, 'run.stderr'), 'utf8'),
    outerStdout: result.stdout,
    outerStderr: result.stderr,
  };
}

// 從 bash 的 stdout 取出測試自己印的「status=N」。
function parseStatus(stdout) {
  const match = /^status=(\d+)$/m.exec(stdout);
  assert.ok(match, `找不到 status=N：${JSON.stringify(stdout)}`);
  return Number(match[1]);
}

// 讀出假 lkai 的呼叫記錄，每次呼叫一行；從沒被呼叫過時是空陣列。
function readCalls() {
  if (!fs.existsSync(ctx.logFile)) return [];
  return fs.readFileSync(ctx.logFile, 'utf8').split('\n').filter((line) => line !== '');
}

// 讀出 run_lkai 寫的檔案內容：回答、訊息（.err）與實際作答的組合（.used）。
function readOutputs() {
  return {
    answer: fs.readFileSync(ctx.outputFile, 'utf8'),
    err: fs.readFileSync(`${ctx.outputFile}.err`, 'utf8'),
    used: fs.readFileSync(`${ctx.outputFile}.used`, 'utf8'),
  };
}

// 組出預期的 lkai 引數（一行）：提示詞檔與輸出語言固定，供應商、模型與其他選項可指定。
function expectedArgs(provider, model, options = CALLER_OPTIONS) {
  return `--provider ${provider} --model ${model} --prompt-file ${ctx.promptFile} --output-language zh-TW ${options}`;
}

// 預期的 lkai 回答：假 lkai 印的 stdout。
function expectedAnswer(provider, model) {
  return `answer from ${provider}/${model}\n`;
}

beforeEach(() => {
  ctx = createContext();
});

afterEach(() => {
  fs.rmSync(ctx.dir, { recursive: true, force: true });
});

describe('run_lkai：主要供應商有回答', () => {
  it('主要成功：只呼叫一次、回傳 0、輸出是主要的回答、.used 是主要組合', () => {
    const result = runRunLkai({ env: FALLBACK_ENV });

    assert.equal(result.status, 0);
    assert.deepEqual(readCalls(), [expectedArgs(PRIMARY_PROVIDER, PRIMARY_MODEL)]);
    const { answer, err, used } = readOutputs();
    assert.equal(answer, expectedAnswer(PRIMARY_PROVIDER, PRIMARY_MODEL));
    assert.equal(err, 'stderr from anthropic\n');
    assert.equal(used, `${PRIMARY_LABEL}\n`);
  });

  // spectra-scenario: pr-ai-review / Incomplete answer is not retried
  it('主要退出碼 2（回答不完整）：不重送、回傳 2、.used 是主要組合', () => {
    const result = runRunLkai({ env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '2' } });

    assert.equal(result.status, 2);
    assert.equal(readCalls().length, 1);
    const { answer, err, used } = readOutputs();
    assert.equal(answer, expectedAnswer(PRIMARY_PROVIDER, PRIMARY_MODEL));
    assert.equal(err, 'stderr from anthropic\n');
    assert.equal(used, `${PRIMARY_LABEL}\n`);
  });
});

describe('run_lkai：主要供應商沒有回答時改用 fallback', () => {
  // spectra-scenario: pr-ai-review / Primary failure is answered by the fallback model
  // spectra-scenario: pr-ai-review / Primary failure is answered by the fallback model / Anthropic credits are exhausted
  it('主要退出碼 1、fallback 成功：以 fallback 與相同的其他引數重送，回傳 0，.err 依序是主要訊息、說明行、fallback 訊息', () => {
    const result = runRunLkai({ env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1' } });

    assert.equal(result.status, 0);
    // 第二次的供應商與模型是 fallback 的，其他引數（提示詞檔、輸出語言、呼叫端的選項）和第一次相同
    assert.deepEqual(readCalls(), [
      expectedArgs(PRIMARY_PROVIDER, PRIMARY_MODEL),
      expectedArgs(FALLBACK_PROVIDER, FALLBACK_MODEL),
    ]);
    const { answer, err, used } = readOutputs();
    assert.equal(answer, expectedAnswer(FALLBACK_PROVIDER, FALLBACK_MODEL));
    assert.equal(used, `${FALLBACK_LABEL}\n`);
    assert.equal(err, `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex\n`);
  });

  it('主要退出碼 64（例如 token 已到期）：一樣改用 fallback', () => {
    const result = runRunLkai({ env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '64' } });

    assert.equal(result.status, 0);
    assert.deepEqual(readCalls(), [
      expectedArgs(PRIMARY_PROVIDER, PRIMARY_MODEL),
      expectedArgs(FALLBACK_PROVIDER, FALLBACK_MODEL),
    ]);
    const { answer, err, used } = readOutputs();
    assert.equal(answer, expectedAnswer(FALLBACK_PROVIDER, FALLBACK_MODEL));
    assert.equal(used, `${FALLBACK_LABEL}\n`);
    assert.equal(err, `stderr from anthropic\n${fallbackNote(64)}\nstderr from codex\n`);
  });

  it('主要退出碼是其他非 0、非 2 的值（例如 3、127）：也改用 fallback', () => {
    for (const code of ['3', '127']) {
      fs.rmSync(ctx.logFile, { force: true });
      const result = runRunLkai({ env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: code } });

      assert.equal(result.status, 0, `退出碼 ${code}`);
      assert.equal(readCalls().length, 2, `退出碼 ${code}`);
      assert.equal(readOutputs().err, `stderr from anthropic\n${fallbackNote(code)}\nstderr from codex\n`, `退出碼 ${code}`);
    }
  });

  // spectra-scenario: pr-ai-review / Both attempts fail
  it('主要退出碼 1、fallback 退出碼 64：回傳 64，.err 含兩次訊息與說明行，不再嘗試其他供應商', () => {
    const result = runRunLkai({
      env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1', FAKE_LKAI_EXIT_codex: '64' },
    });

    assert.equal(result.status, 64);
    assert.equal(readCalls().length, 2);
    const { answer, err, used } = readOutputs();
    assert.equal(answer, expectedAnswer(FALLBACK_PROVIDER, FALLBACK_MODEL));
    assert.equal(used, `${FALLBACK_LABEL}\n`);
    assert.equal(err, `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex\n`);
  });

  it('主要的訊息不是以換行結尾：先補換行，說明行才會獨立成一行', () => {
    const result = runRunLkai({
      env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1', FAKE_LKAI_STDERR_MODE: 'no-newline' },
    });

    assert.equal(result.status, 0);
    // 假 lkai 兩次都不換行，所以結尾也不會有換行
    assert.equal(readOutputs().err, `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex`);
  });

  it('主要沒有任何訊息：不會多出空行，.err 從說明行開始', () => {
    const result = runRunLkai({
      env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1', FAKE_LKAI_STDERR_MODE: 'none' },
    });

    assert.equal(result.status, 0);
    assert.equal(readOutputs().err, `${fallbackNote(1)}\n`);
  });
});

// spectra-scenario: pr-ai-review / Configuration without fallback keeps a single attempt
describe('run_lkai：沒有啟用 fallback 時只送一次', () => {
  const cases = [
    ['兩個 fallback 變數都是空字串', { LKAI_FALLBACK_PROVIDER: '', LKAI_FALLBACK_MODEL: '' }],
    ['兩個 fallback 變數都沒有設定', {}],
    ['只有 LKAI_FALLBACK_PROVIDER 有值', { LKAI_FALLBACK_PROVIDER: FALLBACK_PROVIDER }],
    ['只有 LKAI_FALLBACK_MODEL 有值', { LKAI_FALLBACK_MODEL: FALLBACK_MODEL }],
    ['LKAI_FALLBACK_PROVIDER 有值、LKAI_FALLBACK_MODEL 是空字串', { LKAI_FALLBACK_PROVIDER: FALLBACK_PROVIDER, LKAI_FALLBACK_MODEL: '' }],
  ];
  for (const [name, fallbackEnv] of cases) {
    it(`${name}：主要退出碼 1 時只呼叫一次、回傳 1，沒有說明行`, () => {
      const result = runRunLkai({ env: { ...fallbackEnv, FAKE_LKAI_EXIT_anthropic: '1' } });

      assert.equal(result.status, 1);
      assert.deepEqual(readCalls(), [expectedArgs(PRIMARY_PROVIDER, PRIMARY_MODEL)]);
      const { err, used } = readOutputs();
      assert.equal(err, 'stderr from anthropic\n');
      assert.equal(used, `${PRIMARY_LABEL}\n`);
    });
  }
});

describe('run_lkai：不印出任何內容', () => {
  it('主要成功：run_lkai 的 stdout 與 stderr 都沒有輸出', () => {
    const result = runRunLkai({ env: FALLBACK_ENV });

    assert.equal(result.runStdout, '');
    assert.equal(result.runStderr, '');
    // 連 bash 本身的 stderr 都沒有多餘的內容，stdout 只有測試自己印的 status
    assert.equal(result.outerStderr, '');
    assert.equal(result.outerStdout, 'status=0\n');
  });

  it('改用 fallback：run_lkai 的 stdout 與 stderr 都沒有輸出', () => {
    const result = runRunLkai({ env: { ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1' } });

    assert.equal(result.runStdout, '');
    assert.equal(result.runStderr, '');
    assert.equal(result.outerStderr, '');
    assert.equal(result.outerStdout, 'status=0\n');
  });
});

describe('run_lkai：access token 不經過引數', () => {
  it('LKAI_CODEX_ACCESS_TOKEN 有設定時，不會出現在 lkai 的引數、輸出檔或 run_lkai 的輸出', () => {
    const token = 'secret-codex-access-token-value';
    const result = runRunLkai({
      env: { ...FALLBACK_ENV, LKAI_CODEX_ACCESS_TOKEN: token, FAKE_LKAI_EXIT_anthropic: '1' },
    });

    assert.equal(result.status, 0);
    for (const call of readCalls()) {
      assert.ok(!call.includes(token), `引數不應含有 token：${call}`);
    }
    const { answer, err, used } = readOutputs();
    for (const text of [answer, err, used, result.runStdout, result.runStderr, result.outerStdout, result.outerStderr]) {
      assert.ok(!text.includes(token));
    }
  });
});

describe('ask_lkai', () => {
  // 執行 ask_lkai：它自己的 stderr 會直接進到 bash 的 stderr，所以不另外導向。
  function runAskLkai(env) {
    const result = runHelpers(
      [`ask_lkai "$PROMPT" "$OUT" ${CALLER_OPTIONS}`, 'echo "status=$?"'].join('\n'),
      { env },
    );
    return { status: parseStatus(result.stdout), stdout: result.stdout, stderr: result.stderr };
  }

  it('主要成功：stderr 只印主要的訊息，回傳 0', () => {
    const result = runAskLkai(FALLBACK_ENV);

    assert.equal(result.status, 0);
    assert.equal(result.stdout, 'status=0\n');
    assert.equal(result.stderr, 'stderr from anthropic\n');
    assert.equal(readCalls().length, 1);
  });

  it('改用 fallback：stderr 印出主要的訊息、說明行與 fallback 的訊息，回傳值與 run_lkai 相同', () => {
    const result = runAskLkai({ ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1' });

    assert.equal(result.status, 0);
    // 內容只印在 stderr，stdout 只有測試自己印的 status
    assert.equal(result.stdout, 'status=0\n');
    assert.equal(result.stderr, `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex\n`);
    assert.equal(readCalls().length, 2);
    assert.equal(readOutputs().used, `${FALLBACK_LABEL}\n`);
  });

  // spectra-scenario: pr-ai-review / Both attempts fail
  it('改用 fallback 後也失敗：回傳 fallback 的退出碼 64，stderr 含兩次訊息與說明行', () => {
    const result = runAskLkai({
      ...FALLBACK_ENV,
      FAKE_LKAI_EXIT_anthropic: '1',
      FAKE_LKAI_EXIT_codex: '64',
    });

    assert.equal(result.status, 64);
    assert.equal(result.stderr, `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex\n`);
  });

  it('主要退出碼 2：不改用 fallback，回傳 2', () => {
    const result = runAskLkai({ ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '2' });

    assert.equal(result.status, 2);
    assert.equal(result.stderr, 'stderr from anthropic\n');
    assert.equal(readCalls().length, 1);
  });

  it('在 GitHub Actions 中：兩次嘗試的訊息與說明行都在同一組 ::stop-commands:: 保護裡', () => {
    const result = runAskLkai({
      ...FALLBACK_ENV,
      FAKE_LKAI_EXIT_anthropic: '1',
      GITHUB_ACTIONS: 'true',
    });

    assert.equal(result.status, 0);
    const match = /^::stop-commands::([0-9a-f]{32})\n([\s\S]*)\n::\1::\n$/.exec(result.stderr);
    assert.ok(match, `stderr 不是被 ::stop-commands:: 包住的一個區塊：${JSON.stringify(result.stderr)}`);
    assert.equal(match[2], `stderr from anthropic\n${fallbackNote(1)}\nstderr from codex`);
  });
});

describe('lkai_fallback_warning', () => {
  // 執行 run_lkai（輸出全部丟掉）後呼叫 lkai_fallback_warning，回傳 bash 的 stdout。
  function warningAfterRun(env) {
    const result = runHelpers(
      [
        `run_lkai "$PROMPT" "$OUT" ${CALLER_OPTIONS} >/dev/null 2>&1`,
        'lkai_fallback_warning "$OUT" "第 1 段"',
        'echo "status=$?"',
      ].join('\n'),
      { env },
    );
    assert.equal(result.stderr, '');
    return result.stdout;
  }

  // spectra-scenario: pr-ai-review / Primary failure is answered by the fallback model
  it('改用 fallback：印出一行 ::warning::，點名請求與 fallback 的組合', () => {
    const stdout = warningAfterRun({ ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '1' });

    assert.equal(stdout, '::warning::第 1 段：主要供應商失敗，改用 fallback（codex / gpt-6.2-astra）\nstatus=0\n');
  });

  it('主要成功：不印', () => {
    const stdout = warningAfterRun(FALLBACK_ENV);

    assert.equal(stdout, 'status=0\n');
  });

  it('主要退出碼 2、沒有改用 fallback：不印', () => {
    const stdout = warningAfterRun({ ...FALLBACK_ENV, FAKE_LKAI_EXIT_anthropic: '2' });

    assert.equal(stdout, 'status=0\n');
  });

  it('.used 不存在：不印、回傳 0', () => {
    const result = runHelpers('lkai_fallback_warning "$DIR/never-written.out" "第 1 段"\necho "status=$?"');

    assert.equal(result.stdout, 'status=0\n');
    assert.equal(result.stderr, '');
  });

  it('.used 是空檔：不印、回傳 0', () => {
    fs.writeFileSync(`${ctx.outputFile}.used`, '');
    const result = runHelpers('lkai_fallback_warning "$OUT" "彙整請求"\necho "status=$?"');

    assert.equal(result.stdout, 'status=0\n');
  });

  it('.used 有多行：只看第一行', () => {
    fs.writeFileSync(`${ctx.outputFile}.used`, `${FALLBACK_LABEL}\n${PRIMARY_LABEL}\n`);
    const result = runHelpers('lkai_fallback_warning "$OUT" "彙整請求"\necho "status=$?"');

    assert.equal(result.stdout, '::warning::彙整請求：主要供應商失敗，改用 fallback（codex / gpt-6.2-astra）\nstatus=0\n');
  });
});
