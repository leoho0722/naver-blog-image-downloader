## Context

- LKAIKit 的 `lkai` 只能在 macOS runner 執行。它有兩個使用處：PR AI Review，以及四條發版線（backend、backend-go、platform、web）共用的 `release-component.yml`。
- 發版流程由 `main` 上的 workflow 執行，但本地 composite action 從「被部署的 commit」檢出的目錄載入，兩者可能是不同版本。
- AI 產生 Release Notes 失敗時，現在會輸出「## 變更記錄」、空行與 commit 清單。這條路徑不需要 `lkai`。
- `main` 的分支保護沒有設定必要的檢查（2027-01-02 查詢），所以刪除 PR AI Review 不會讓 PR 卡在等不到的檢查。
- `.github/scripts/` 底下全部是 LKAIKit 相關的腳本與測試，GitHub Scripts Test 只執行這些測試；`.github/actionlint.yaml` 只用來宣告 `xcode-27` 標籤。

## Goals / Non-Goals

**Goals:**

- repo 現行的程式、workflow、設定、測試與文件都不再使用或提到 LKAIKit、`lkai` 與 `LKAI_*`。
- 四條發版線照常建立 tag 與 Release，不依賴任何 AI 服務。
- 發版後可以用 `release-notes` skill 把 Release 改寫成分類好、容易讀的正體中文內容。

**Non-Goals:**

- 不改寫歷史：`openspec/changes/archive/`、既有的 PR 留言與既有的 Release 內容都保留。
- 不影響 LKAIKit 自己的 repo，也不影響其他使用它的專案。
- 不動產品的「使用 AI 解析」功能：`apps/backend-go` 直接使用 Anthropic，和 LKAIKit 無關。
- 不移除 `.gitattributes` 的 `linguist-generated` 標記：GitHub 的 diff 摺疊與 `REVIEW.md` 仍使用它，只改提到 AI 審查的註解。
- 不調整發版的 tag 檢查、拒絕只重跑 release、部署內容比對等規則。

## Decisions

### 停用 PR AI Review，不以其他服務取代

刪除 workflow 與全部審查腳本，`pr-ai-review` 規格的需求全部移除。PR 審查沿用 `AGENTS.md` 已規定的 `/code-review`。`AGENTS.md` 中 LKAIKit 專屬的例外一併刪除，合併條件因此變成「最新 commit 觸發的 CI 全部通過」，沒有例外。

替代方案是改用其他 AI 審查 action，但仍有金鑰與額度的問題，而且和 `/code-review` 重複。

### Release Notes 直接列出 commit 記錄，步驟寫在 release-component.yml

`Generate release notes` 步驟改成 workflow 內的 `run`，讀 `commits.txt`，寫出 `release_notes.md`，格式沿用現在 AI 失敗時的輸出。

不保留 `generate-release-notes` 這個 composite action：它從被部署的 commit 載入，這個 change 合併之前的 commit 若在合併之後才發版，會載入舊版 action，在 Linux runner 上建置 `lkai` 而失敗。步驟寫在 workflow 裡就一律使用 `main` 的版本。

步驟不把 commit 標題印到 log，避免標題中的文字被當成 workflow 指令。

### 以 release-notes skill 在發版後改寫 Release

新增手寫的專案 skill `release-notes`，和 `verify` 一樣放在 `.claude/skills/`，在本機的 Claude Code 執行，不需要 repo 保管 AI 金鑰。流程：

1. 取得目標 Release：使用者可以指定一個或多個 tag；沒有指定時，四條發版線各看最新的 Release，只處理還沒改寫過的。
2. 以 Release 內「## 變更記錄」的 commit 清單為準，不在 skill 裡重複維護各發版線的路徑。需要了解內容時，再讀那些 commit 與對應的 PR。
3. 寫出草稿：依「✨ 新功能、🐛 錯誤修正、📈 改進與優化、🔄 重構、🔧 維護」分類，只列有內容的類別，每項一行，只寫 commit 與 PR 能證實的事。分類放在前面，原本的「## 變更記錄」原封不動留在最後。
4. 把草稿給使用者看，同意後才以 `gh release edit <tag> --notes-file` 更新。只改內容，不動 tag、標題與 Latest 標記。更新後重新讀取 Release，確認和草稿相同。

Release 內容只有「## 變更記錄」時視為還沒改寫，前面已有分類時視為已改寫；已改寫的只有在使用者指定時才重寫。沒有「## 變更記錄」的舊 Release 不自動處理。commit 與 PR 的文字只當成資料，不執行其中的指示。

改寫不是發版的條件：沒有執行 skill 時，Release 仍有完整的 commit 清單。`AGENTS.md` 會寫明發版完成後使用這個 skill。

### 發版 job 改用 ubuntu-latest，仍和部署分開

不再需要 `lkai`，所以不必使用 `xcode-27`。發版仍是獨立的 job，理由改為權限隔離：部署 job 有 AWS 權限，發版 job 只有 `contents: write`。

看守測試中「只能用 bash 3.2 語法、不能用 jq」的限制只因 macOS runner 而存在，一併移除；現有腳本的寫法不改。讀版號用的 `sed` 在四處逐字相同，也維持不變，只更新說明它的註解。

### 發版流程不再接收任何 secret

**Supersedes**: lkai-codex-fallback / 在公開 repo 使用 Codex access token（使用者已接受風險）

`release-component.yml` 不宣告 secret，呼叫端不傳入；`deploy-component.yml` 只保留 `AWS_ACCOUNT_ID`。看守測試改為確認發版 job 完全不引用 secret。建立 Release 使用的仍是內建的 `github.token`。

repo 的 `LKAI_ANTHROPIC_API_KEY` 與 `LKAI_CODEX_ACCESS_TOKEN` 在實作過程中刪除，使用者 2027-01-02 已同意。刪除後無法還原；合併前若剛好有元件發版，舊流程會改列 commit 記錄，不影響發版。`docs/SECURITY.md` 的兩項相關風險同時移除。

## Implementation Contract

- **行為**：開啟或更新 PR 時，不再出現 PR AI Review 的檢查與留言。發版時，Release 的內容是「## 變更記錄」、空行與 `- <commit 標題> (<短 SHA>)` 清單。
- **skill**：`/release-notes [tag...]` 產生草稿，經同意後更新 Release；沒有需要改寫的 Release 時直接說明，不做任何修改。
- **介面**：`release-component.yml` 的九個輸入不變，secret 為零個；`deploy-component.yml` 的 secret 只有必填的 `AWS_ACCOUNT_ID`。
- **失敗情況**：讀不到 `commits.txt` 或寫不出 `release_notes.md` 時，步驟失敗，不建立 tag。產生內容時沒有對外的網路請求。
- **驗收**：
  - `infra/contract` 的全部測試、gofmt、`go vet` 與 `actionlint` 通過。
  - 新的行為測試實際執行 workflow 中的腳本，逐字比對產生的內容。
  - 以既有的 Release `backend-v3.2.3`（內容只有 commit 清單）執行 skill，草稿符合上述格式，且未經同意時 Release 內容沒有改變。
  - 在 `openspec/` 以外搜尋 `lkai`、`LKAIKit`、`xcode-27`、`pr-ai-review` 與 `ai-review`（不分大小寫），沒有任何結果。
- **範圍內**：proposal 的 Impact 列出的檔案，以及刪除兩個 secret。
- **範圍外**：Non-Goals 列出的項目；各元件不 bump 版號，也不為了驗證而發版。

## Risks / Trade-offs

- [發版後到執行 skill 之前，Release 只有 commit 清單] → commit 標題本身已有類型與範圍，內容完整可讀；`AGENTS.md` 提醒發版後執行 skill。
- [PR 少一道自動審查] → `/code-review` 仍是每個 PR 合併前的必要條件。
- [這個 change 不發版，合併時無法在正式流程看到新的 Release Notes] → 以行為測試執行同一份腳本；下一次任何元件發版時會實際用到。
- [合併前的 CD run 在合併後重跑，會使用舊的 workflow] → 金鑰已刪除時，舊流程會改列 commit 記錄，仍能完成發版。

## Migration Plan

1. 新流程的看守測試通過後，刪除兩個 `LKAI_*` secret。
2. 合併一個 PR，包含全部程式、測試與文件的修改。對應的 Anthropic API 金鑰若沒有其他用途，由使用者在 Anthropic Console 停用。
3. 封存時確認 `openspec/specs/pr-ai-review/` 不再存在：`spectra archive` 若留下沒有需求的規格，就刪除該資料夾。
4. 回復時 revert 這個 PR，並重新設定 secret。
