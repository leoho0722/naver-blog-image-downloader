## Summary

從這個 repo 完全移除 LKAIKit：停用 CI 的 PR AI Review，四條發版線的 Release Notes 改為發版時先列出 commit 記錄、發版後以新建立的 `release-notes` skill 改寫，並刪除相關的 action、腳本、設定、金鑰傳遞與文件。

## Motivation

使用者決定移除 LKAIKit。它目前有兩個用途：

- **PR 審查**（`.github/workflows/pr-ai-review.yml`）：常因 API 額度用完而失敗，所以 `AGENTS.md` 早已規定不必等它、也不能把它當成唯一的審查。每個 PR 另外都會執行 `/code-review`，移除後仍有審查。
- **Release Notes**（`.github/actions/generate-release-notes/action.yml`）：AI 失敗時原本就會改列 commit 記錄，發版不依賴 AI 也能完成。

保留它的代價是：發版要用 macOS runner 並現場建置 `lkai`、四個 `LKAI_*` secret 要一路傳過各層 workflow、Codex token 約 10 天就要手動更新，還要接受「在公開 repo 的 CI 使用 Codex token」與「PR 可以修改審查腳本取得金鑰」兩項風險。

## Proposed Solution

- 刪除 PR AI Review 的 workflow 與全部審查腳本，不以其他 AI 審查服務取代；PR 審查只用 `/code-review`。
- Release Notes 由 `release-component.yml` 內的步驟產生，內容是「## 變更記錄」加上 commit 清單，格式和現在 AI 失敗時相同。commit 的範圍、tag 名稱與 Release 標題不變。
- 新增專案 skill `release-notes`（`.claude/skills/release-notes/SKILL.md`）：發版後在本機的 Claude Code 執行，把指定 Release 的 commit 清單改寫成分類好的正體中文 Release Notes，使用者看過草稿並同意後才更新 GitHub Release。
- 發版 job 改在 `ubuntu-latest` 執行，不再接收任何 secret。
- 刪除 `setup-lkai`、`.github/lkai.json`、共用腳本，以及只測試這些腳本的 GitHub Scripts Test workflow。
- 同步更新看守測試、文件、審查與合併規則，以及 GitHub Workflows 架構圖。
- 實作過程中刪除（使用者 2027-01-02 同意）repo 的 `LKAI_ANTHROPIC_API_KEY` 與 `LKAI_CODEX_ACCESS_TOKEN` 兩個 secret。

各元件都不 bump 版號：只改 `.github/`、看守測試與不屬於部署內容的文件。

## Alternatives Considered

- **在 CI 裡執行 `release-notes` skill**：仍要在 repo 保管 AI 金鑰並處理額度與失敗，等於換一個工具保留同樣的負擔，不採用。
- **發版前先寫好 Release Notes 並提交到 repo**：每次 bump 都多一個檔案與檢查，忘記寫就會擋住發版，不採用。
- **使用 GitHub 自動產生的 Release Notes**：它不能依路徑篩選，四條發版線共用一個 repo，會混入其他元件的變更，不採用。
- **只移除 PR 審查、保留 Release Notes 的 LKAIKit**：macOS runner、金鑰與建置步驟都還在，不符合移除的要求，不採用。

## Impact

- Affected specs: `pr-ai-review`（移除全部需求）、`delivery-pipelines`（新增 Release Notes 內容的需求）
- Affected code:
  - Modified:
    - .github/workflows/release-component.yml
    - .github/workflows/deploy-component.yml
    - .github/workflows/backend-cd.yml
    - .github/workflows/backend-go-cd.yml
    - .github/workflows/platform-cd.yml
    - .github/workflows/web-cd.yml
    - .gitattributes
    - infra/contract/workflows/action_pinning_rules_test.go
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/backend_go_cd_test.go
    - infra/contract/workflows/cfn_lint_rules_test.go
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/contract/workflows/release_component_test.go
    - infra/contract/workflows/release_existing_tag_behavior_test.go
    - infra/contract/workflows/release_rerun_behavior_test.go
    - infra/contract/workflows/web_cd_test.go
    - infra/contract/workflows/web_ci_test.go
    - AGENTS.md
    - README.md
    - apps/backend/README.md
    - apps/backend/docs/README_en-US.md
    - docs/SECURITY.md
    - infra/README.md
    - .archify/workflow-naver-github-workflows-20270102-194216/naver-github-workflows.html
  - New:
    - infra/contract/workflows/release_notes_content_behavior_test.go
    - .claude/skills/release-notes/SKILL.md
  - Removed:
    - .github/workflows/pr-ai-review.yml
    - .github/workflows/github-scripts-test.yml
    - .github/actions/generate-release-notes/action.yml
    - .github/actions/setup-lkai/action.yml
    - .github/scripts/ai-review/
    - .github/scripts/lkai-helpers.sh
    - .github/scripts/lkai-helpers.test.mjs
    - .github/scripts/resolve-lkai-config.sh
    - .github/scripts/resolve-lkai-config.test.mjs
    - .github/lkai.json
    - .github/actionlint.yaml
