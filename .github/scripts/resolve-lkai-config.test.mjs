// resolve-lkai-config.sh 的單元測試（node:test）
//
// 執行方式：node --test .github/scripts/resolve-lkai-config.test.mjs
//
// 預設用 PATH 上的 bash 執行 script；環境變數 LKAI_TEST_BASH 可以指定其他 bash。
// macOS runner（xcode-27）的 bash 是 3.2，要驗證相容性時改用 macOS 內建的 bash：
//   LKAI_TEST_BASH=/bin/bash node --test .github/scripts/resolve-lkai-config.test.mjs

import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, it } from 'node:test';
import { fileURLToPath } from 'node:url';

// 執行 script 用的 bash 執行檔：LKAI_TEST_BASH 有設定就用它，否則用 PATH 上的 bash。
const BASH = process.env.LKAI_TEST_BASH || 'bash';

// 被測試的 script 的絕對路徑，由這個測試檔的位置推算。
const SCRIPT_PATH = fileURLToPath(new URL('./resolve-lkai-config.sh', import.meta.url));

// repo 實際使用的設定檔 .github/lkai.json 的絕對路徑。
const REPO_CONFIG_PATH = fileURLToPath(new URL('../lkai.json', import.meta.url));

// 主要模型不合法的各種寫法（說明, 值），主要模型與 fallback 模型共用。
// 這些值之後會寫進 GITHUB_OUTPUT 與 workflow 訊息，所以空白、換行、特殊符號與非 ASCII 字元都要擋下。
const INVALID_MODEL_NAMES = [
  ['含空白', 'claude opus'],
  ['含換行', 'claude-opus-5-5\nmalicious=1'],
  ['結尾是換行', 'claude-opus-5-5\n'],
  ['含 $', 'claude-$HOME'],
  ['含分號', 'claude;opus'],
  ['含斜線', 'claude/opus'],
  ['含引號', 'claude"opus'],
  ['含中文', '模型'],
  ['含 NUL 字元', 'claude\u0000opus'],
  ['空字串', ''],
];

// 不是字串的各種值（說明, 值），model 必須是字串。
const NON_STRING_VALUES = [
  ['數字', 123],
  ['布林值', true],
  ['陣列', ['claude-opus-5-5']],
  ['物件', { name: 'claude-opus-5-5' }],
];

// baseConfig()：回傳一份和 repo 的 .github/lkai.json 內容相同的設定（每次都是新的物件，各案例可以直接修改）。
function baseConfig() {
  return {
    default: { provider: 'anthropic', model: 'claude-sonnet-5-5' },
    review: { provider: 'anthropic', model: 'claude-opus-5-5' },
    fallback: {
      provider: 'codex',
      models: {
        'claude-opus-5-5': 'gpt-6.2-astra',
        'claude-sonnet-5-5': 'gpt-6.2-sol',
      },
    },
  };
}

// runScript(args)：以 bash 執行 script，回傳 { status, stdout, stderr }。
// bash 本身啟動失敗（例如找不到執行檔）時直接丟出錯誤，避免被誤判成 script 失敗。
function runScript(args) {
  const result = spawnSync(BASH, [SCRIPT_PATH, ...args], { encoding: 'utf8' });
  if (result.error) {
    throw result.error;
  }
  return { status: result.status, stdout: result.stdout, stderr: result.stderr };
}

// withTempDir(callback)：建立暫存資料夾，執行 callback(資料夾路徑)，結束後不論成功失敗都刪除資料夾。
function withTempDir(callback) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'lkai-config-'));
  try {
    return callback(dir);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
}

// runWithConfig(config, profile)：把 config 寫成暫存設定檔後執行 script。
// config 是物件時寫成 JSON；是字串時原樣寫入（用來測試不合法的 JSON）。
function runWithConfig(config, profile) {
  return withTempDir((dir) => {
    const configPath = path.join(dir, 'lkai.json');
    fs.writeFileSync(configPath, typeof config === 'string' ? config : JSON.stringify(config));
    return runScript([configPath, profile]);
  });
}

// assertResolved(result, expected)：確認成功：退出碼 0、stderr 沒有內容，
// stdout 剛好是四行 provider、model、fallback_provider、fallback_model。
function assertResolved(result, { provider, model, fallbackProvider, fallbackModel }) {
  assert.equal(result.status, 0, `預期成功，stderr：${result.stderr}`);
  assert.equal(result.stderr, '');
  assert.equal(
    result.stdout,
    `provider=${provider}\nmodel=${model}\nfallback_provider=${fallbackProvider}\nfallback_model=${fallbackModel}\n`,
  );
}

// assertFailed(result, ...fragments)：確認失敗：退出碼 1、stdout 沒有任何內容，
// stderr 剛好一行、以 ::error:: 開頭，而且包含每一段 fragments 文字。
function assertFailed(result, ...fragments) {
  assert.equal(result.status, 1, `預期失敗（退出碼 1），stdout：${result.stdout}，stderr：${result.stderr}`);
  assert.equal(result.stdout, '');
  assert.ok(result.stderr.startsWith('::error::'), `stderr 沒有以 ::error:: 開頭：${result.stderr}`);
  const lines = result.stderr.split('\n');
  assert.equal(lines.length, 2, `stderr 應該剛好一行：${result.stderr}`);
  assert.equal(lines[1], '');
  for (const fragment of fragments) {
    assert.ok(result.stderr.includes(fragment), `stderr 沒有包含「${fragment}」：${result.stderr}`);
  }
}

describe('resolve-lkai-config.sh 解析用途設定', () => {
  it('review 只覆寫 model 時，provider 沿用 default', () => {
    const config = baseConfig();
    config.default = { provider: 'openai', model: 'gpt-default' };
    config.review = { model: 'claude-opus-5-5' };

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'openai',
      model: 'claude-opus-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-astra',
    });
  });

  it('review 同時覆寫 provider 與 model 時，兩個都以 review 為準', () => {
    const config = baseConfig();
    config.default = { provider: 'openai', model: 'gpt-default' };

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-astra',
    });
  });

  it('用途是 default 時就是 default 本身', () => {
    const config = baseConfig();
    config.review = { provider: 'openai', model: 'gpt-review' };

    assertResolved(runWithConfig(config, 'default'), {
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-sol',
    });
  });

  it('沒有 default 時，用途自己寫齊 provider 與 model 也可以', () => {
    const config = baseConfig();
    delete config.default;

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-astra',
    });
  });

  it('codex 可以當主要供應商', () => {
    const config = baseConfig();
    config.review = { provider: 'codex', model: 'gpt-6.2-astra' };
    config.fallback.models['gpt-6.2-astra'] = 'gpt-6.2-sol';

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'codex',
      model: 'gpt-6.2-astra',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-sol',
    });
  });

  it('模型名稱可以含英文字母、數字、點、底線與連字號', () => {
    const config = baseConfig();
    config.review = { provider: 'openai', model: 'Gpt_6.2-Astra' };
    config.fallback.models = { 'Gpt_6.2-Astra': 'Fallback_1.0-x' };

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'openai',
      model: 'Gpt_6.2-Astra',
      fallbackProvider: 'codex',
      fallbackModel: 'Fallback_1.0-x',
    });
  });
});

describe('resolve-lkai-config.sh 查出 fallback', () => {
  // spectra-scenario: pr-ai-review / Fallback model is resolved from the primary model
  // spectra-scenario: pr-ai-review / Fallback model is resolved from the primary model / Opus maps to Astra
  it('review 的主要模型 claude-opus-5-5 對應到 fallback 模型 gpt-6.2-astra', () => {
    assertResolved(runWithConfig(baseConfig(), 'review'), {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-astra',
    });
  });

  // spectra-scenario: pr-ai-review / Fallback model is resolved from the primary model
  it('default 的主要模型 claude-sonnet-5-5 對應到 fallback 模型 gpt-6.2-sol', () => {
    assertResolved(runWithConfig(baseConfig(), 'default'), {
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-sol',
    });
  });

  // spectra-scenario: pr-ai-review / Configuration without fallback keeps a single attempt
  it('設定檔沒有 fallback 時，fallback_provider 與 fallback_model 是空字串', () => {
    const config = baseConfig();
    delete config.fallback;

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: '',
      fallbackModel: '',
    });
  });

  // spectra-scenario: pr-ai-review / Missing fallback mapping stops the review
  it('fallback.models 沒有主要模型的對應時失敗，訊息寫出主要模型名稱', () => {
    const config = baseConfig();
    delete config.fallback.models['claude-opus-5-5'];

    assertFailed(runWithConfig(config, 'review'), 'claude-opus-5-5', 'fallback.models');
  });

  it('fallback.models 的對應值是 null 時，視同沒有對應而失敗', () => {
    const config = baseConfig();
    config.fallback.models['claude-opus-5-5'] = null;

    assertFailed(runWithConfig(config, 'review'), 'claude-opus-5-5', 'fallback.models');
  });

  it('fallback 不是物件時失敗', () => {
    const config = baseConfig();
    config.fallback = 'codex';

    assertFailed(runWithConfig(config, 'review'), 'fallback');
  });

  it('fallback 是 null 時失敗（不需要 fallback 時要整段刪除）', () => {
    const config = baseConfig();
    config.fallback = null;

    assertFailed(runWithConfig(config, 'review'), 'fallback');
  });

  it('fallback.models 不是物件時失敗', () => {
    const config = baseConfig();
    config.fallback.models = ['claude-opus-5-5'];

    assertFailed(runWithConfig(config, 'review'), 'fallback.models');
  });

  it('fallback 沒有 models 時失敗', () => {
    const config = baseConfig();
    delete config.fallback.models;

    assertFailed(runWithConfig(config, 'review'), 'fallback.models');
  });

  it('fallback 沒有 provider 時失敗', () => {
    const config = baseConfig();
    delete config.fallback.provider;

    assertFailed(runWithConfig(config, 'review'), 'fallback.provider');
  });

  // spectra-scenario: pr-ai-review / Unsupported provider stops the review
  it('fallback 供應商不在白名單時失敗，訊息含該值', () => {
    const config = baseConfig();
    config.fallback.provider = 'mistral';

    assertFailed(runWithConfig(config, 'review'), 'fallback.provider', 'mistral');
  });

  it('fallback 供應商大小寫不同也不接受', () => {
    const config = baseConfig();
    config.fallback.provider = 'Codex';

    assertFailed(runWithConfig(config, 'review'), 'fallback.provider', 'Codex');
  });

  for (const [label, value] of INVALID_MODEL_NAMES) {
    it(`fallback 模型${label}時失敗`, () => {
      const config = baseConfig();
      config.fallback.models['claude-opus-5-5'] = value;

      assertFailed(runWithConfig(config, 'review'), 'fallback.models', 'claude-opus-5-5');
    });
  }

  for (const [label, value] of NON_STRING_VALUES) {
    it(`fallback 模型是${label}（不是字串）時失敗`, () => {
      const config = baseConfig();
      config.fallback.models['claude-opus-5-5'] = value;

      assertFailed(runWithConfig(config, 'review'), 'fallback.models', '必須是文字');
    });
  }

  // spectra-scenario: pr-ai-review / Fallback identical to the primary pair stops the review
  // spectra-scenario: pr-ai-review / Fallback identical to the primary pair stops the review / Opus mapped to itself
  it('fallback 的供應商與模型都和主要的相同時失敗，訊息含用途名稱與兩者的組合', () => {
    const config = baseConfig();
    config.fallback = { provider: 'anthropic', models: { 'claude-opus-5-5': 'claude-opus-5-5' } };

    assertFailed(runWithConfig(config, 'review'), 'review', 'anthropic / claude-opus-5-5');
  });

  it('fallback 供應商與主要相同、模型不同時成功', () => {
    const config = baseConfig();
    config.fallback = { provider: 'anthropic', models: { 'claude-opus-5-5': 'claude-sonnet-5-5' } };

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: 'anthropic',
      fallbackModel: 'claude-sonnet-5-5',
    });
  });

  it('fallback 模型名稱與主要相同、供應商不同時成功', () => {
    const config = baseConfig();
    config.review = { provider: 'openai', model: 'shared-model' };
    config.fallback = { provider: 'codex', models: { 'shared-model': 'shared-model' } };

    assertResolved(runWithConfig(config, 'review'), {
      provider: 'openai',
      model: 'shared-model',
      fallbackProvider: 'codex',
      fallbackModel: 'shared-model',
    });
  });
});

describe('resolve-lkai-config.sh 檢查主要供應商與模型', () => {
  // spectra-scenario: pr-ai-review / Unsupported provider stops the review
  it('主要供應商不在白名單時失敗，訊息含該值與用途名稱', () => {
    const config = baseConfig();
    config.review.provider = 'mistral';

    assertFailed(runWithConfig(config, 'review'), 'review', 'provider', 'mistral');
  });

  it('主要供應商沒有設定時失敗', () => {
    const config = baseConfig();
    delete config.default.provider;
    delete config.review.provider;

    assertFailed(runWithConfig(config, 'review'), 'review', 'provider');
  });

  it('主要供應商不是字串時失敗', () => {
    const config = baseConfig();
    config.review.provider = 1;

    assertFailed(runWithConfig(config, 'review'), 'review', 'provider');
  });

  for (const [label, value] of INVALID_MODEL_NAMES) {
    it(`主要模型${label}時失敗`, () => {
      const config = baseConfig();
      config.review.model = value;

      assertFailed(runWithConfig(config, 'review'), 'review', 'model');
    });
  }

  for (const [label, value] of NON_STRING_VALUES) {
    it(`主要模型是${label}（不是字串）時失敗`, () => {
      const config = baseConfig();
      config.review.model = value;

      assertFailed(runWithConfig(config, 'review'), 'review', 'model', '必須是文字');
    });
  }

  it('主要模型沒有設定時失敗', () => {
    const config = baseConfig();
    delete config.default.model;
    delete config.review.model;

    assertFailed(runWithConfig(config, 'review'), 'review', 'model');
  });

  it('用途不是物件時失敗', () => {
    const config = baseConfig();
    config.review = 'claude-opus-5-5';

    assertFailed(runWithConfig(config, 'review'), 'review');
  });

  it('default 不是物件時失敗', () => {
    const config = baseConfig();
    config.default = 'anthropic';

    assertFailed(runWithConfig(config, 'review'), 'default');
  });

  // default 寫成 null 或 false 時，即使用途自己寫齊 provider 與 model 也要失敗。
  // 不能因為 jq 的 // 會把 null、false 換成 {} 就放行，否則要等發版解析 default 時才會失敗。
  for (const [label, value] of [['null', null], ['false', false]]) {
    it(`default 是 ${label} 時失敗，即使用途自己寫齊 provider 與 model`, () => {
      const config = baseConfig();
      config.default = value;

      assertFailed(runWithConfig(config, 'review'), 'default', '物件');
    });
  }
});

describe('resolve-lkai-config.sh 檢查用途名稱與設定檔', () => {
  it('用途名稱是 fallback 時失敗（保留給 fallback 設定）', () => {
    assertFailed(runWithConfig(baseConfig(), 'fallback'), 'fallback', '保留');
  });

  it('設定檔沒有這個用途時失敗，訊息含用途名稱', () => {
    assertFailed(runWithConfig(baseConfig(), 'nonexistent'), 'nonexistent');
  });

  it('用途名稱含換行時，錯誤訊息仍然只有一行，不會被當成另一個 workflow command', () => {
    const result = runWithConfig(baseConfig(), 'nope\n::error::fake');

    assertFailed(result, '%0A');
  });

  it('設定檔不存在時失敗', () => {
    const result = withTempDir((dir) => runScript([path.join(dir, 'not-exist.json'), 'review']));

    assertFailed(result, '找不到');
  });

  it('設定檔不是合法的 JSON 時失敗', () => {
    assertFailed(runWithConfig('{ "default": ', 'default'), 'JSON');
  });

  it('設定檔是空檔案時失敗', () => {
    assertFailed(runWithConfig('', 'default'), '物件');
  });

  it('設定檔最外層不是物件時失敗', () => {
    assertFailed(runWithConfig('[]', 'default'), '物件');
  });

  it('引數數量不對時失敗，並說明用法', () => {
    assertFailed(runScript([]), '用法');
    assertFailed(runScript([REPO_CONFIG_PATH]), '用法');
    assertFailed(runScript([REPO_CONFIG_PATH, 'review', 'extra']), '用法');
  });
});

describe('resolve-lkai-config.sh 讀取 repo 的 .github/lkai.json', () => {
  it('review 得到 fallback_model=gpt-6.2-astra', () => {
    const result = runScript([REPO_CONFIG_PATH, 'review']);

    assertResolved(result, {
      provider: 'anthropic',
      model: 'claude-opus-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-astra',
    });
    assert.ok(result.stdout.includes('fallback_model=gpt-6.2-astra\n'));
  });

  it('default 得到 fallback_model=gpt-6.2-sol', () => {
    assertResolved(runScript([REPO_CONFIG_PATH, 'default']), {
      provider: 'anthropic',
      model: 'claude-sonnet-5-5',
      fallbackProvider: 'codex',
      fallbackModel: 'gpt-6.2-sol',
    });
  });
});
