## Why

只重跑 release（在 run 頁面選「Re-run failed jobs」，只重跑失敗的 release job）時，`release-component.yml` 無法知道這個版號最後實際部署的是哪個 commit，只能從 git 歷史推斷：`main` 已改用新版號時，找出之後仍宣告同一個版號的最後一個 commit，部署內容和這次相同才建立 tag。PR #131 第四到第六輪 LKAIKit 審查與 PR #146 的審查指出，這種推斷在幾種一連串的故障下會判斷錯誤（issue #133）：

1. **還原已合併、但還原沒有部署**：同版號的 A、B 先後成功更新 stack，兩次 release 都失敗；C 把部署內容還原成 A，但 C 的 CD 被取消或還在跑。只重跑 A 的 release 會替 A 建立 tag，C 的 CD 之後看到 tag 就略過，正式環境停在 B，tag 卻指向 A。
2. **較新的 commit 沒有部署**：A 成功更新 stack 但 release 失敗；同版號的 B 改了內容卻在更新 stack 前被取消；C 升版。只重跑 A 的 release 會拿 B 和 A 比對而失敗，但 A 才是最後部署的 commit。
3. **tag 已推送、Release 建立失敗**：重跑 release 時，共用的 `create-release` 直接執行 `git tag`，tag 已存在就失敗；若同版號的 B 改了內容，重跑還會先在內容比對失敗。兩種情況都補不回 Release，現在只能照 `infra/README.md` 的人工流程補建。
4. **Release Notes 的起點可能選到較新的 tag**：`Get commits since last release tag` 從所有同前綴的 tag 選版號最大的。較新版已發布之後才補發舊版時，會選到在 `HEAD` 之後的 tag，Release Notes 變成空的。

這些都不是 #80 造成的（#80 之前只重跑 release 一律建立 tag）。原本的草稿以部署前寫入的 GitHub Deployments 紀錄確認最後部署的 commit；擁有者在 2026-12-20 依 Fable 架構審查改走較簡單的方向：四條發版線都不留紀錄，只重跑 release 一律拒絕，改由「Re-run all jobs」重新通過所有關卡。審查以唯讀查詢統計四條 CD 共 163 次 run，沒有一次只重跑 release；唯一一次 release 失敗也是以「Re-run all jobs」解決。

## What Changes

- **只重跑 release 一律拒絕**：release job 新增步驟 `Refuse a re-run of only the release`，排在 `Get commits since last release tag` 之前，注定被拒絕的重跑不用先跑 LKAI 撰寫 Release Notes。release 的執行次數（`github.run_attempt`）和呼叫端傳入的部署執行次數（`deploy_run_attempt`）不同時，不論 `main` 有沒有換版號都直接失敗，不建立 tag 與 Release。錯誤訊息寫出部署的 commit、那個 run 的網址與部署是第幾次執行，要求改選「Re-run all jobs」：重新跑過版號與部署內容的關卡，通過時那次執行會重新部署相同的內容並建立 tag；`main` 已改用新版號時關卡會失敗，舊版號不會有 tag 與 Release，這是預期的結果。
- **移除以 `HEAD..origin/main` 掃描歷史的推斷**：`Verify deployed content still matches main before release` 只刪掉這段掃描與它用到的兩個執行次數；issue #133 第四輪的兩個建議（沿第一父系掃描、讀不到版號時回報無法確認）隨著掃描移除而不再需要。這個步驟裡「排除原因後重跑」的錯誤訊息從「Re-run failed jobs」改成「Re-run all jobs」，因為只重跑 release 會被前面的步驟拒絕。
- **tag 已存在時只補 Release，而且先於拒絕判斷**：release 在拒絕判斷之前先看遠端的 tag（annotated tag 取它指向的 commit）。tag 指向這次的 commit 而 Release 不存在（404）時，只以 `gh release create --verify-tag` 補建 Release，不移動、不重建 tag，也不做拒絕判斷與內容比對；Release 已存在就不做任何變更並成功；tag 指向其他 commit 就失敗並寫出那個 commit；讀不到遠端 tag 就失敗，排除原因後先確認 tag 是否存在（已存在時選「Re-run failed jobs」，不存在時改選「Re-run all jobs」）；讀不到 Release 時（tag 已確認指向這次的 commit）失敗，排除原因後選「Re-run failed jobs」重新檢查。這樣只重跑 release 仍能補上 Release；「Re-run all jobs」會在部署關卡看到 tag 已存在而略過，永遠補不回 Release。
- **Release Notes 的起點限於 `HEAD` 追溯得到的 tag**：上一個 tag 只從 `git tag --list "<前綴>*" --merged HEAD` 之中選。
- **權限與介面不變**：不新增任何權限，release job 仍只有 `contents: write`；`deploy_run_attempt` 仍是必填的正整數；`deploy-component.yml`、`deploy-pages.yml` 與 `web-cd.yml` 的介面都不變。
- **文件**：`infra/README.md`「Backend CD」與「Web CD」的重跑說明改成「release 失敗而沒有 tag 時選 Re-run all jobs；tag 已存在只缺 Release 時選 Re-run failed jobs」，維持「不要自行補 tag」，不新增「手動推 tag 再重跑 release」的路徑；`release-component.yml` 的檔頭與步驟說明跟著改。

## Non-Goals

- 不改變部署前的版號關卡、部署內容比對與略過時的報告。
- 不留部署紀錄（GitHub Deployments、git ref、Actions artifact 都不用），也不讀 AWS 或 GitHub Pages 的實際狀態：release 不判斷「這個版號最後部署的是哪個 commit」。理由見 design 的替代方案。
- 不讓 `main` 已改用新版號時的舊版號補上 tag：這種情況和 `infra/README.md` 已接受的「舊版號不會有 tag 與 Release」相同。
- 不改 Web 的重跑方式：release 失敗而沒有 tag 時仍要求「Re-run all jobs」。
- 不升版：只改 workflow、合約測試與文件，依 `CLAUDE.md` 的版號規則不升版。

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `delivery-pipelines`: 只重跑 release 時一律拒絕並要求「Re-run all jobs」；tag 已存在而 Release 缺少時只補 Release，而且先於拒絕判斷；Release Notes 的起點限於 `HEAD` 追溯得到的 tag；release 建立 tag 前的比對不再掃描歷史，可重跑的錯誤改成要求「Re-run all jobs」。

## Impact

- Affected specs: delivery-pipelines
- Affected code:
  - Modified:
    - .github/workflows/release-component.yml
    - .github/workflows/web-cd.yml（只改檔頭的重跑說明註解）
    - infra/contract/workflows/release_component_test.go
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/contract/workflows/skip_steps_behavior_test.go
    - infra/README.md
  - New:
    - infra/contract/workflows/release_existing_tag_behavior_test.go
    - infra/contract/workflows/release_rerun_behavior_test.go
    - infra/contract/workflows/release_notes_start_behavior_test.go
  - Removed: none
- 權限：不變。新步驟的 `gh` 以 `GH_TOKEN: ${{ github.token }}` 讀取 Release 與補建 Release，`contents: write` 已足夠（`create-release` 已這樣用）。
- 依賴：`01-share-main-snapshot-in-deploy-gates` 是檔案順序上的依賴，不是語意依賴：01 不改 `release-component.yml`，但兩者都改 `skip_steps_behavior_test.go` 的 `repoFixture`，01 先合併可以避免衝突。`02-cover-missed-deploy-inputs` 是 spec 層級的依賴：兩者都以 MODIFIED 改寫「Release workflows deploy only the latest content of a version」，本 change 的修改只剩交互參照與一句錯誤訊息的改寫，要在 02 合併並封存之後，以主 spec 全文重新套用。
