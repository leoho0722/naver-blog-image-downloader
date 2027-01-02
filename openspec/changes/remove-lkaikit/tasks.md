## 1. 發版流程

- [x] 1.1 完成「Release Notes 直接列出 commit 記錄」需求，依設計「Release Notes 直接列出 commit 記錄，步驟寫在 release-component.yml」與「發版 job 改用 ubuntu-latest，仍和部署分開」：`release-component.yml` 在 `ubuntu-latest` 以 workflow 內的步驟產生「## 變更記錄」加 commit 清單，並刪除 `generate-release-notes` action；同步更新 `release_component_test.go`、`release_existing_tag_behavior_test.go` 與 `release_rerun_behavior_test.go`，移除只因 macOS 而有的 bash 3.2 與 jq 限制，並更新 `web-cd.yml`、`deploy-component.yml` 中說明 macOS 的註解。驗證：新增的 `release_notes_content_behavior_test.go` 實際執行該步驟，確認內容逐字相符、缺少 commit 清單時失敗；`infra/contract/workflows` 的發版相關測試通過。
- [x] 1.2 [after: 1.1] 依設計「發版流程不再接收任何 secret」，讓 `release-component.yml` 宣告與引用的 secret 都是零個、兩個呼叫端不傳入 secret，`deploy-component.yml` 與三條後端 CD 只保留 `AWS_ACCOUNT_ID`。驗證：更新 `release_component_test.go`、`deploy_component_test.go`、`backend_cd_test.go`、`backend_go_cd_test.go`、`platform_cd_test.go` 與 `web_cd_test.go` 的 secret 斷言並通過，其中一項測試確認四條發版線傳給發版流程的 secret 都是零個。

## 2. 移除 PR 審查與共用檔案

- [x] 2.1 [after: 1.2] 依設計「停用 PR AI Review，不以其他服務取代」，刪除 PR AI Review 與 GitHub Scripts Test 兩個 workflow、`.github/scripts/`、`setup-lkai` action、`.github/lkai.json` 與 `.github/actionlint.yaml`，讓開 PR 時不再觸發 AI 審查；看守測試移除對這些檔案的例外與引用（`action_pinning_rules_test.go`、`web_ci_test.go`、`cfn_lint_rules_test.go`）。驗證：`infra/contract` 全部測試與 `actionlint` 通過。

## 3. release-notes skill

- [x] 3.1 依設計「以 release-notes skill 在發版後改寫 Release」建立 `.claude/skills/release-notes/SKILL.md`，讓 `/release-notes [tag...]` 依 Release 的 commit 清單產生分類好的正體中文草稿，並在使用者同意後才更新 Release；`.gitattributes` 把這個 skill 標為手寫檔案，PR 中正常顯示差異。驗證：以 `backend-v3.2.3` 執行到草稿為止，確認格式符合設計、每一項都對應到清單中的 commit，且 Release 內容沒有改變。

## 4. 文件與規則

- [x] 4.1 [after: 3.1] 更新 `AGENTS.md` 的溝通、程式碼審查、合併與版號各節：審查只剩 `/code-review`，合併前最新 commit 的 CI 必須全部通過、沒有例外，不再提到已刪除的檔案，並寫明發版完成後使用 `release-notes` skill 改寫 Release。驗證：內容審查確認其他規則的意思沒有改變。
- [x] 4.2 [after: 3.1] 更新 `README.md`、`apps/backend/README.md`、`apps/backend/docs/README_en-US.md`、`infra/README.md`、`docs/SECURITY.md` 與 `.gitattributes` 的註解：說明發版時列出 commit 記錄、發版後以 `release-notes` skill 改寫，以及發版不需要金鑰，並移除 PR AI Review、Codex token 與兩項相關風險的說明。驗證：內容審查，並確認指向被刪除段落的連結都已移除。
- [x] 4.3 更新 GitHub Workflows 架構圖，讓圖上沒有 PR AI Review、GitHub Scripts Test 與 LKAIKit，發版節點標示為 `ubuntu-latest`。驗證：在瀏覽器開啟 HTML，以截圖確認亮暗主題都能正常顯示。

## 5. 完成前檢查

- [x] 5.1 [after: 2.1, 4.1, 4.2, 4.3] 確認 repo 現行內容沒有殘留。驗證：在 `openspec/` 以外以不分大小寫的 `git grep` 搜尋 `lkai`、`xcode-27` 與 `ai-review` 都沒有結果；依 `infra/README.md` 執行 `infra/contract` 的 gofmt、`go vet` 與全部測試，以及 `actionlint`，全部通過。

## 6. 刪除 secret

- [x] 6.1 [after: 5.1] 刪除 repo 的 `LKAI_ANTHROPIC_API_KEY` 與 `LKAI_CODEX_ACCESS_TOKEN`。驗證：`gh secret list` 不再列出任何 `LKAI_*`，其他 secret 仍在。
