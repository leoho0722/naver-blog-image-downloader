## Problem

部署前的關卡（gate，部署前要通過的檢查）會先比對版號、再比對部署內容，但兩次比對看到的 `main` 可能不是同一個快照（某一刻 `main` 指向的 commit）。兩步之間 `main` 若改用新版號：

- **新版號只改了版號檔**（例如平台只改 `infra/platform/VERSION`，它不在平台的部署內容裡）：版號步驟看到舊版號而放行，內容步驟看到新 `main`、內容相同也放行，照常部署舊版號。
- **新版號同時改了部署內容**：內容步驟失敗，錯誤訊息卻寫成「`main` 上同一個版號已經有較新的部署內容」，和實際情況（`main` 已改用新版號）不符，維運者會照錯的指示處理。

兩步之間只隔幾秒，兩種結果都不會讓正式環境停在舊內容（前者由排隊中的新版號 run 立刻覆蓋，後者由新版號 run 部署），但判斷依據不一致，錯誤訊息也不可信。這是 issue #132，來自 PR #131 第三輪 LKAIKit 審查，`block-stale-same-version-release` 的 design 在 Risks 把它移到後續處理。

## Root Cause

每個比對步驟各自 `git fetch` 一次 `origin/main`，再各自讀 `origin/main`：

- `.github/workflows/deploy-component.yml` 的 build job：`Verify commit is on main` 取得一次；`Extract version and check release tag` 的 `git fetch --tags --force` 依 checkout 設定的預設 refspec 也會更新 `origin/main`；`Verify deployed content matches main` 又取得一次。
- 同一個檔案的 deploy job：`Verify version is still declared on main` 與 `Verify deployed content still matches main` 各取得一次。
- `.github/workflows/web-cd.yml` 的 version job：版號步驟與內容步驟和 build job 逐字相同，問題也相同。

版號與內容各自對「當下」的 `main` 驗證，而不是對同一個 SHA 驗證。`.github/workflows/release-component.yml` 的 release job 已經只取得一次、版號與內容都讀同一個 `origin/main`，沒有這個問題。

## Proposed Solution

每個關卡的版號檢查與內容檢查共用版號步驟那一次取得的 `main` 快照（`Verify commit is on main` 另外取得一次 `main`，只用來確認 commit 位於 `main`），記下取得的 commit SHA，版號與部署內容都對這個 SHA 驗證：

- build job 與 Web CD 的 version job：版號步驟以一次 `git fetch` 同時取得 `main` 與所有 tag，以 `git rev-parse` 記下 `main` 的 SHA，從這個 SHA 讀版號，並以步驟輸出 `main_sha` 交給內容步驟；內容步驟不再 fetch，改和這個 SHA 比對。
- deploy job：版號步驟比照辦理（只取得 `main`），加上 `id: version` 並輸出 `main_sha`；內容步驟改用它。build job 與 deploy job 的內容步驟維持逐字相同，Web CD 的 version job 與 build job 也維持逐字相同。
- 補上行為測試：在版號步驟與內容步驟之間讓 `main` 前進（只改版號檔，或同時改部署內容），內容步驟仍以版號步驟記下的 SHA 比對，不會照新 `main` 判斷；AWS 線的新版號由 deploy job 的版號關卡以正確的訊息擋下，Web 則照既有規則由 release 替部署的版號發版。
- 看守測試認版號位置的常數拆成兩個：版號步驟讀快照，略過時的 `Warn if main's version is unreleased` 繼續讀 `origin/main`。

這樣版號與內容永遠以同一個快照判斷，兩步之間 `main` 前進不再造成不一致的結果，問題從根本消失，不是只改訊息。

## Success Criteria

- `infra/contract/workflows` 的行為測試：版號步驟與內容步驟之間 `main` 只改版號檔時，內容步驟以版號步驟記下的 SHA 比對並通過，不讀新的 `main`；`main` 同時改用新版號與新內容時，內容步驟不輸出「同一個版號已經有較新的部署內容」的錯誤。
- Web CD 的 version job 在兩步之間 `main` 改用新版號又改了部署內容時，內容步驟以記下的 SHA 比對並通過。
- 看守測試（guard test，以解析 workflow 檢查寫法的合約測試）：build job、deploy job、Web CD 的 version job 的版號與內容檢查共用版號步驟那一次取得 `main`，內容步驟沒有任何 `git fetch`，`MAIN_SHA` 取自同一個 job 的版號步驟輸出；三份內容步驟與兩份版號步驟維持逐字相同。
- 在容器內執行 `(cd infra/contract && go vet ./... && go test -race -count=1 ./...)` 全部通過，`gofmt -l .` 沒有輸出。

## Impact

- Affected specs: delivery-pipelines
- Affected code:
  - Modified:
    - .github/workflows/deploy-component.yml
    - .github/workflows/web-cd.yml
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/backend_go_cd_test.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/contract/workflows/skip_steps_behavior_test.go
    - infra/README.md
  - Unchanged（既有的 `TestWebCDVersionStepsAreIdentical` 不改即通過）:
    - infra/contract/workflows/web_cd_test.go
  - New:
    - infra/contract/workflows/main_snapshot_behavior_test.go
  - Removed: none
- 版號：只改 workflow、合約測試與文件，三個 AWS 元件與 Web 的原始碼不變，依 `CLAUDE.md` 的版號規則不升版。
