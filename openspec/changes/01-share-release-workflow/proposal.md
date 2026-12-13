## Why

#63（CI/CD 對齊第二批）要讓 Web 和另外三條發版線用同一套發版規則，第一步是把發版流程抽成可以共用的單元。目前建立 tag 與 Release 的 release job 寫在 `.github/workflows/deploy-component.yml` 裡，只有 Backend CD、Backend Go CD、Platform CD 用得到；`web-cd.yml` 另外寫了一份較簡單、沒有部署內容比對的 release job。

另外兩個測試面的問題也要一起整理：

- 共用部署 workflow 的一致性測試還放在 `infra/contract/workflows/backend_cd_test.go`（3249 行，其中 51 個測試函式名稱以 `TestDeployComponent` 或 `TestBackendCD` 開頭）。workflow 在 change `04-add-platform-release-line` 已改名為 `deploy-component.yml`，測試檔沒有跟著搬。
- 跨發版線的看守（tag 前綴互不為開頭、concurrency group 互不相同、區域相同、每個正式 stack 只屬於一條線、Release Notes 路徑不重疊）分散在 `platform_cd_test.go`、`backend_go_cd_test.go` 的兩兩比對裡。下一個 change 加入 Web 時得再寫一份。

這個 change 只重整，三條線的部署、tag 與 Release 結果都不變。下一個 change `02-align-web-delivery-pipeline` 依賴它。

## What Changes

- 新增 reusable workflow `.github/workflows/release-component.yml`（只接受 `workflow_call`）。內容是目前 `deploy-component.yml` 的 release job 原樣搬過去：
  - 確認 commit 位於 main
  - 整理自上一個 tag 以來的 commit
  - 撰寫 Release Notes
  - 建立 tag 之前再比對一次部署內容
  - 建立 tag 與 Release
  原本從 `needs.deploy.outputs` 讀的值改成從輸入讀。workflow 在開頭驗證這些輸入：tag 必須等於前綴加版號、版號是三段、讀版號的方式在允許的清單裡、部署內容不是空的；格式不符時在動到任何 tag 之前失敗。
- `deploy-component.yml` 的 release job 改成以 `uses: ./.github/workflows/release-component.yml` 呼叫，指名傳入四個 `LKAI_*` secret，權限維持 `contents: write`，來源條件不變。
- `deploy-component.yml` 的一致性測試從 `backend_cd_test.go` 原樣搬到新的 `infra/contract/workflows/deploy_component_test.go`，測試名稱與斷言都不變；`backend_cd_test.go` 只留下檢查呼叫端 `backend-cd.yml` 的測試。release job 的測試搬到新的 `infra/contract/workflows/release_component_test.go`，改為檢查 `release-component.yml` 本身和 `deploy-component.yml` 呼叫它的方式。
- 新增 `infra/contract/workflows/release_lines_test.go`，用一張發版線表（Backend、Backend Go、Platform，加上目前只有 tag 前綴的 Web）逐對檢查跨線規則，並移除各測試檔裡重複的兩兩比對。
- 文件同步：`deploy-component.yml` 的檔頭說明、`infra/README.md` 的 workflow 一覽與 release 的說明、`CLAUDE.md` 中「共用 `deploy-component.yml` 的部署內容比對」的說法。

## Non-Goals (optional)

- 不改 Web 的管線。Web CD 改用共用發版流程、Deploy Pages 移到版號關卡之後，屬於 `02-align-web-delivery-pipeline`。
- 不改發版行為：tag 名稱、Release 標題、Release Notes 的範圍、三道部署內容比對的條件與訊息都和現在相同。三條線的版號都不 bump（只改 workflow 與測試，依 `CLAUDE.md` 的版號規則不升版）。
- 不把 build job 裡的版號關卡（讀版號、檢查 tag、略過時的提醒）抽成共用 workflow。它和映像建置在同一個 job，拆開要重排 `deploy-component.yml` 的 job 結構，風險和這次的目的不成比例；Web 怎麼取得同樣的關卡由 `02-align-web-delivery-pipeline` 決定。
- 不統一工具版本、不加 `infra/contract` 的格式自動修正。這兩件屬於另一個獨立的 change `align-infra-ci-tooling`（Node 與 pnpm 的部分在 `02-align-web-delivery-pipeline`）。
- 不併入 #81（CI 看守與維運文件補強），也不併入 #132、#133、#134（部署內容比對的強化）。它們和這個 change 會改到同一批檔案，建議在這個 change 合併之後再做，只需要在搬好的位置改一次：
  - #81：`infra/contract/workflows/backend_cd_test.go`（共用部署的測試搬到 `deploy_component_test.go`）、`platform_cd_test.go`、`backend_go_cd_test.go`、`.github/workflows/deploy-component.yml`、`infra/README.md`
  - #132：`.github/workflows/deploy-component.yml` 的 deploy job、`deploy_component_test.go`（搬移後）、`content_check_behavior_test.go`
  - #133：release job 建立 tag 前的比對，這個 change 之後位於 `.github/workflows/release-component.yml`；以及 `content_check_behavior_test.go`、`release_component_test.go`
  - #134：`.github/workflows/deploy-component.yml` 的輸入驗證、`.github/workflows/backend-cd.yml`、`.github/workflows/backend-go-cd.yml`，以及 `deploy_component_test.go`（搬移後）
- 不重畫 `.archify/` 的架構圖（#128，沿用既有的 Non-Goal：第二批完成後一次重畫）。

## Impact

- Affected specs: none
- Affected code:
  - New:
    - .github/workflows/release-component.yml
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/release_component_test.go
    - infra/contract/workflows/release_lines_test.go
  - Modified:
    - .github/workflows/deploy-component.yml
    - .github/workflows/backend-cd.yml
    - .github/workflows/backend-go-cd.yml
    - .github/workflows/platform-cd.yml
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/backend_go_cd_test.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/contract/workflows/helpers_test.go
    - infra/README.md
    - CLAUDE.md
    - README.md
    - apps/backend/README.md
  - Removed: (none)
- Compatibility: no capability-level observable behavior changes。三條線的部署、tag 與 Release 結果不變。巢狀呼叫之後，GitHub Actions 畫面上的 job 名稱會多一層，例如「backend / release / Release Notes & GitHub Release」。CD 的 job 不是合併 PR 的必要檢查，所以不影響 branch protection。
