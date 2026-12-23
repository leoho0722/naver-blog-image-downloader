## Problem

CI 與部署的 workflow 有幾處會讓問題被放過，或在部署到一半才失敗：

1. **PR 的格式問題會顯示成通過**（#197）。本 repo 的 PR 格式不符時，檢查 job 維持綠燈，等修正 job 推回修正。修正 job 被取消時，只看得到一個已取消的 job，看不出格式不符；修不掉時只有修正 job 是紅燈，檢查 job 仍是綠燈。
2. **修正 job 可能推回不相干的檔案**（#197）。推回前執行 `git add -A -- .`，格式化工具或安裝步驟改到的任何檔案都會一起進到修正 commit。
3. **Web CI 檢查的不是合併後的內容**（#196）。它取出 PR 分支本身，其他 CI 的必要檢查都取觸發這次 CI 的 commit。
4. **同一個 PR 連續推送時，Infra CI 與 Web CI 的舊 run 不會取消**（#197），結果會互相蓋過，也多用執行時間。
5. **兩種版號寫法會騙過交叉比對**（#197、PR #193 的建議）。`apps/web/package.json` 頂層有兩個 `version` 時步驟照樣放行；`pyproject.toml` 的版號結尾多一個換行時也是。
6. **stack 不存在時部署到一半才失敗**（#197）。`aws cloudformation deploy` 遇到不存在的 stack 會直接建立一個：
   - 測試環境會多出一個沒有 CORS、名稱自動產生的 bucket，後面的 stack 接著失敗；測試的 API Gateway 不存在時，則會多出一個沒有 CORS 的新 API，部署還會顯示成功。
   - 正式的 API Gateway 會變成一個網址不同的新 API。
7. **Platform CD 的略過說明分不出是哪一份模板有變更**（#197）。notice 以整個 `infra/platform` 資料夾計算。

另外，主 spec 有幾處文字和實作不同（#139、#197）：元件規格與共用規格對「tag 在較新的 commit」的 warning 要求相反；三個情境缺少前提；部署前的內容檢查把比對的時間點寫成「取得 AWS 憑證之前」；任務服務與打包服務的函式被節流時由 API Gateway 回 503，沒有寫進 spec。

## Root Cause

- 格式檢查 job 最後一步的條件多接了「不是 PR，或 PR 來自 fork」；這個寫法假設修正 job 一定會跑完，而且修得掉。
- 推回步驟以資料夾為單位暫存，沒有比對暫存了什麼。
- Web CI 的 checkout 指定了 `ref: head_ref`，也沒有 workflow 層級的 `concurrency`；Infra CI 同樣沒有 `concurrency`。
- 兩個交叉比對步驟都只比「讀到的值」：JSON 解析器對重複的鍵只留最後一個，shell 的 `$( )` 會去掉結尾的換行。
- 部署步驟沒有先查 stack 是否存在。
- `platform-cd.yml` 的 `skip_notice_paths` 把兩份模板寫成同一個資料夾。
- spec 的文字在 #138、#214 等改動之後沒有一起更新。

## Proposed Solution

每一項都直接改掉原因：

- **格式檢查**：四個檢查 job（Backend、Backend Go、Infra、Web）發現格式問題就失敗，不分觸發方式。修正 job 加上 `!cancelled()`，檢查失敗後仍會執行。
- **修正範圍**：推回之前只暫存已在版控裡、屬於範圍的檔案，有其他變更就失敗並列出檔案。
- **Web CI**：刪掉 checkout 的 `ref`；Infra CI 與 Web CI 加上和其他 CI 相同的 `concurrency`。
- **版號比對**：Web 先數頂層 `version` 的個數，不是剛好一個就失敗；兩個步驟比對時都保留結尾的換行。
- **stack 檢查**：正式與測試部署在推送映像之前先確認 stack 存在。
- **Platform CD 的說明**：略過說明與 Release Notes 的路徑按檔案列出。
- **spec 文字**：改成和實作相同，實作不變。

對開發的影響：本 repo 的 PR 格式不符時會先看到紅燈，修正推回後由新的 run 變綠。目前沒有設必要檢查，不會擋合併。

**版號**：四條發版線都不升，只改 `.github/`、看守測試、spec 與不屬於部署內容的文件。

## Success Criteria

- `infra/contract` 的 `go test -race -count=1 ./...` 全部通過，其中包含每一項新行為的測試；主機上 `actionlint` 通過。
- 合併前在 PR 上推一個格式不符的 commit：檢查 job 失敗、修正 job 執行並推回修正、新的 run 通過。
- `spectra validate tighten-ci-and-deploy-guards` 通過。
- 合併之後，四條發版線的 CD 都不部署。

## Impact

- Affected specs: delivery-pipelines, infrastructure-environments, backend-ai-photo-parser
- Affected code:
  - Modified: .github/workflows/backend-ci.yml, .github/workflows/backend-go-ci.yml, .github/workflows/infra-ci.yml, .github/workflows/web-ci.yml, .github/workflows/web-cd.yml, .github/workflows/platform-cd.yml, .github/workflows/deploy-component.yml, .github/workflows/deploy-test.yml, infra/contract/workflows/autofix_rules_test.go, infra/contract/workflows/backend_ci_test.go, infra/contract/workflows/backend_go_ci_test.go, infra/contract/workflows/infra_ci_test.go, infra/contract/workflows/web_ci_test.go, infra/contract/workflows/web_cd_test.go, infra/contract/workflows/permission_rules_test.go, infra/contract/workflows/push_verification_rules_test.go, infra/contract/workflows/required_checks_rules_test.go, infra/contract/workflows/version_cross_check_behavior_test.go, infra/contract/workflows/platform_cd_test.go, infra/contract/workflows/content_check_behavior_test.go, infra/contract/workflows/skip_steps_behavior_test.go, infra/contract/workflows/deploy_component_test.go, infra/contract/workflows/deploy_test_test.go, infra/contract/workflows/main_snapshot_behavior_test.go, infra/contract/workflows/image_inputs_behavior_test.go, infra/contract/workflows/platform_cd_behavior_test.go, infra/contract/workflows/helpers_test.go, README.md, infra/README.md, apps/backend/README.md, apps/backend/docs/README_en-US.md, apps/web/CLAUDE.md
  - New: infra/contract/workflows/autofix_scope_behavior_test.go, infra/contract/workflows/web_version_cross_check_behavior_test.go, infra/contract/workflows/stack_exists_behavior_test.go, infra/contract/workflows/web_release_gate_behavior_test.go
  - Removed: none
- 部署：不部署任何元件。
- 關聯 issue：#139、#196、#197。
