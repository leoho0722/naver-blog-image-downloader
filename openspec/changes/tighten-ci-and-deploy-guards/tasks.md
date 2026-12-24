## 1. CI 檢查與自動修正

- [x] 1.1 實作 spec 需求「CI 的檢查結果反映觸發的 commit 與格式問題」，依設計「格式不符時檢查 job 一律失敗，修正 job 以 !cancelled() 接續」與「Web CI 檢查觸發的 commit，格式問題在 main 端時要先合併 main」：
  - 四個檢查 job 發現格式問題時一律失敗；四個修正 job 在檢查 job 失敗後仍會執行，run 被取消時不執行。
  - 檢查 job 的失敗訊息只有一則，寫明：本 repo 的 PR 會自動修正並推回，等新的 run；其他情況在本機執行格式化指令後重新提交。Web 再加「修正 job 沒有推回時，先把 `main` 合併到 PR 分支」。
  - Infra CI 與 Web CI 有 workflow 層級的 `concurrency`，只有 PR 的舊 run 會被取消。
  - Web CI 的 `build-and-test` 取觸發的 commit，並從 `exemptCIJobs` 移到 `requiredCheckJobs`。
  - 先改看守測試，再改 workflow。測試標上「本 repo 的 PR 格式不符時檢查失敗，修正推回後通過」與它的範例「四個有自動修正的 CI」、「PR 有新的推送時取消舊的 run」、「推送到 main 的 run 不會被取消」。
  - 驗證：新的看守在修改 workflow 之前失敗、之後通過；`infra/contract` 的 `go test -race -count=1 ./workflows` 通過。
- [x] 1.2 [after: 1.1] 實作 spec 需求「自動修正只推回預期範圍的格式修正」，依設計「修正 job 以明確的範圍暫存，其他變更一律失敗」：
  - 四個修正 job 只推回已在版控裡、屬於範圍的檔案；有範圍以外、新增或刪除的檔案時失敗並列出檔案，不推回。
  - 以臨時 repo 執行四個 job 的腳本，涵蓋情境「改到預期以外的檔案時不推回」與範例「各修正 job 的範圍」的每一列。
  - 驗證：同 1.1。

## 2. 版號交叉比對

- [x] 2.1 [after: 1.2] 修改既有需求「Web CD deploys GitHub Pages only for a new web version」與「Backend CD reads the backend version consistently」對應的兩個交叉比對步驟，依設計「Web 版號以標準函式庫的 python3 數頂層的 version」：
  - Web 頂層的 `version` 不是剛好一個、檔案不是合法的 JSON，或版號結尾有換行時，在建置網站之前失敗。
  - 後端的版號結尾有換行時失敗。
  - `web-cd.yml` 檔頭與這個步驟的註解補上用 `python3 -I -c` 數頂層的 `version`，並說明它同樣不安裝套件、不執行 repo 裡的檔案。
  - `web_cd_test.go` 為四個還沒有標註的 Web 範例補上標註：「A page fix merged before the web release」、兩個「A page change without a bump after web-v1.8.2」與「Web 1.8.2 after web-v1.8.1」。沒有測試真的執行到的，補行為測試。
  - 以真正的 `python3` 與 `node` 執行腳本，涵蓋範例「Reading the web version」新增的三列與「pyproject versions」新增的一列。
  - 驗證：拿掉個數檢查或換行處理時，新案例失敗；`infra/contract` 的 `go test -race -count=1 ./workflows` 通過。

## 3. 部署

- [x] 3.1 [after: 2.1] 修改既有需求「Platform CD deploys the shared infrastructure through CloudFormation」，依設計「Platform CD 的路徑按檔案列出，並看守沒有漏列」：
  - 略過說明對四個檔案各自說明有沒有變更；Release Notes 的路徑是七個檔案。
  - 測試涵蓋「Skip an unchanged platform version」與範例「逐份說明 platform-v1.0.0 之後哪個檔案有變更」的每一列；在 `infra/platform` 新增檔案卻漏列時，看守測試失敗。
  - 驗證：`infra/contract` 的 `go test -race -count=1 ./workflows` 通過。
- [x] 3.2 [after: 3.1] 實作 spec 需求「部署前確認正式 stack 已經存在」，並修改既有需求「Test environment deploys on demand」，依設計「部署前以 describe-stacks 確認 stack 存在」：
  - stack 不存在、只有變更集或讀不到狀態時，正式與測試部署都在登入 ECR 之前失敗，錯誤訊息指出 stack。
  - 以假的 `aws` 執行步驟，涵蓋情境「正式 stack 不存在時不部署」、「測試 stack 不存在時停止」與兩張範例表的每一列。
  - 驗證：同 3.1；主機上 `actionlint` 對所有 workflow 通過。

## 4. 文件與 spec 文字

- [x] 4.1 [after: 3.2] 文件和新的行為一致，讀者看得懂 PR 的紅燈與部署前檢查：
  - `infra/README.md`：各 CI 的觸發與修正說明、自動修正的範圍、Web CD 的 `version` job、Platform CD 的路徑與「一次 bump 會同時部署兩份平台模板」、stack 存在檢查（模板表、Backend CD 的 deploy 步驟、Backend Go CD、Platform CD、Deploy Test、首次建立 `prod-ai-parser`、測試環境的第一次建立與刪除測試 stack、重新匯入正式的 photo-storage）。
  - 「刪除測試 stack」補上：匯入 `test-photo-storage` 之後，略過「第一次建立」的第 1 步，其餘三個照第 2 到 4 步建立；第 1 步和其他步驟在同一個程式區塊，提醒不要整段執行。
  - 根目錄 `README.md` 的 CD 表：Platform CD 略過時逐一註明的是四個檔案，不是整個 `infra/platform`。
  - 同一份文件提到 #197 限制的地方：三條發版線的部署順序、發版檢查清單，以及其他設計決策的已知限制。
  - `apps/backend/README.md` 與 `apps/backend/docs/README_en-US.md` 的格式檢查與修正說明，`apps/web/CLAUDE.md` 的格式檢查說明。
  - workflow 檔頭與看守測試的註解，不留下「維持通過」「不會自動修正時才失敗」這類舊說法。
  - 驗證：在 `.github`、`infra`、`apps` 與根目錄的 `README.md` 搜尋「平台模板（」「維持通過」「keep this job green」「三個修正 job 也要計入」「include all three auto-fix jobs too」「不會自動修正」「#73 之前」「不檢查 stack」「#197」「分不出是哪份模板」「平台模板資料夾」「以整個 `infra/platform`」，剩下的每一處都仍然正確。
- [x] 4.2 [after: 4.1] 依設計「spec 文字以實作為準」，確認只改 spec 文字的四條需求和實作相同，不改實作：「Backend CD deploys production through CloudFormation」、「Release workflows deploy only the latest content of a version」、「Go releases deploy production through their own workflow」與「函式沒有並行名額時由 API Gateway 回 503」
  - 前三條的 warning 條件、前提與檢查時間點，逐一對照 `deploy-component.yml` 的步驟。
  - 最後一條對照 `infra/README.md` 的排查說明、`apps/backend/README.md` 與 `apps/backend/docs/README_en-US.md`。AI 路由只實測過狀態碼 503，標頭與本文沒有記錄，所以不在這條需求的範圍。
  - `main_snapshot_behavior_test.go` 說明裡的「取得 AWS 憑證之前」改成「重新取得 `main` 之前」。
  - 驗證：`spectra validate tighten-ci-and-deploy-guards` 通過；`infra/contract` 的 `go test -race -count=1 ./...` 通過。
- [x] 4.3 [after: 4.2] 在 PR 上實測修正流程，取得設計「格式不符時檢查 job 一律失敗，修正 job 以 !cancelled() 接續」沒有在 GitHub 上驗證過的部分：
  - 在這個 change 的 PR 分支推一個只有格式不符的 commit，把推送觸發的 run 與推回之後的新 run 的編號，以及第一個 run 裡檢查 job、修正 job 各自的結果記在這個任務下方。三項都符合才算通過：
    1. 第一個 run 的檢查 job 失敗。
    2. 修正 job 在檢查失敗之後確實啟動，PR 分支出現由 App 推回的修正 commit。
    3. 新的 run 檢查 job 通過。
  - 第一個 run 的整體結論是「已取消」，或修正 job 在推回之後才被取消，都算正常。
  - 只有修正 job 被略過，或讀不到檢查 job 的 output 時，才依設計的 Risks 採用備案：先以 `/spectra-ingest` 修改 spec 裡「檢查 job 因其他原因失敗時修正 job 不執行」的規定，一起改 `autofix_rules_test.go`，再重做這個任務。
  - 結果（2026-12-24，PR #234 的 Infra CI；格式不符的 commit 是 a7ff7ce，只在 `web_release_gate_behavior_test.go` 一行的縮排多加兩個空格）：
    - 第一個 run 51395522948：檢查 job（Infra Format Check）失敗，修正 job（Auto-fix infra gofmt）接著啟動並成功推回 96eef96；整體結論是「已取消」，因為推回之後的新 run 取消了還在跑的 Infra Contract Tests，屬於上面列的正常情況。
    - 推回之後的新 run 51395728177：檢查 job 通過，修正 job 被略過，整體結論是成功。96eef96 和加入格式不符之前的 dba7e3f 內容完全相同。
    - 三項都符合，不需要採用備案；其他三個 CI 的修正 job 用相同的條件，由 `autofix_rules_test.go` 看守，沒有各自在 GitHub 上實測。

## 不寫自動化測試的情境

- spectra-exclude: delivery-pipelines / Release a platform version / Take over the imported photo storage stack without changes | 只能在真實環境驗證；證據是 change move-photo-bucket-to-storage-stack 任務 4.6。
- spectra-exclude: delivery-pipelines / 修正 job 被取消時仍看得到格式問題 | GitHub 對已結束的 job 不會再改結果，本 repo 的測試看不到；檢查 job 一律失敗由情境「本 repo 的 PR 格式不符時檢查失敗，修正推回後通過」的測試看守。
- spectra-exclude: infrastructure-environments / Block a test deployment started from a feature branch | 由 GitHub environment 的部署分支規則執行，單元測試無法模擬；證據是 change 01-manage-all-environments-with-cloudformation 任務 6.2 的負向驗收紀錄。
- spectra-exclude: infrastructure-environments / 函式被節流時收到 API Gateway 的 503 | API Gateway 執行期的行為，模板測試看不到；三條資源路由以 change switch-web-to-resource-routes 任務 2.3 的實測紀錄為證據，`POST /api/photos` 依同一種整合推論，沒有實測。
- spectra-exclude: infrastructure-environments / 函式被節流時收到 API Gateway 的 503 / 各路由的函式 | 同上。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
