## 1. 模板、測試與文件（同一個 PR）

- [x] 1.1 依決策「測試與正式的 Go 函式都保留 10 個並行數」，完成需求「AI 解析函式限制同時執行的數量」：兩個環境的 Go 函式都設定保留並行數 10，沒有預先佈建並行數；`infra/ai-parser.yaml` 開頭的註解改成目前的做法，`apps/backend-go/VERSION` 升到 1.1.2。先把 `infra/contract/aiparser/ai_parser_test.go` 的 `TestAIParserFunctionProperties` 改成要求這個值，標上 `spectra-scenario` 標記並確認先失敗；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與 `apps/backend-go` 的測試通過，主機的 `cfn-lint` 通過。
  - spectra-exclude: backend-ai-photo-parser / 名額用完時提交收到 503 | 由 AWS 拒絕呼叫，測試環境觀察不到；證據是 change 02-launch-ai-parser-in-production 任務 5.4 的演練
- [x] 1.2 [after: 1.1] 依決策「緊急關閉後把保留並行數設回 10」與「AI 費用由路由節流與同時執行上限一起限制」，更新 `infra/README.md`、`apps/backend-go/README.md`、`apps/backend/CLAUDE.md` 與 `apps/backend/README.md`：恢復指令是設回 10，費用防護列出節流、同時執行上限與 Anthropic 用量上限三層，目前的帳戶上限寫 1000，「不設定保留並行數」一節改名並更新所有引用；驗證：以 `git grep` 搜尋「上限只有 10」、「上限 10」、「10 個名額」、「不設定保留並行數」與 `delete-function-concurrency`，剩下的每一處都是帶日期的歷史紀錄、權限清單，或「不要用它恢復」的提醒。
  - spectra-exclude: backend-ai-photo-parser / 緊急關閉後恢復上限 | 只能在真實環境觀察；這次只檢查文件的步驟，不重新演練

## 2. 部署與驗證

- [x] 2.1 [after: 1.2] 取得使用者同意後合併 PR，由 Backend Go CD 部署 1.1.2；驗證：`backend-go-v1.1.2` tag 存在，以 `naver-readonly` 讀到 `prod-ai-parser-go-photo-parser` 的保留並行數是 10，並在正式網站完成一次 AI 解析。
  - 2026-12-25 的結果：Backend Go CD 成功，`backend-go-v1.1.2` tag 與 Release 已建立，正式函式的保留並行數是 10；在正式網站以 AI 解析擷取 23 張照片成功。
  - spectra-exclude: backend-ai-photo-parser / 部署後函式的上限 | 只能在真實環境觀察
- [x] 2.2 [after: 2.1] 取得使用者同意後，以 Deploy Test 把 `main` 部署到測試環境；驗證：workflow 成功，讀到 `test-ai-parser-go-photo-parser` 的保留並行數是 10。
  - 2026-12-25 的結果：Deploy Test 成功，測試函式的保留並行數是 10。
