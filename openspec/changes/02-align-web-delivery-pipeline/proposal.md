## Problem

Web 的上線流程比另外三條發版線鬆很多，正式網站可能跑著沒通過測試、也沒有對應版號的程式：

- **Deploy Pages 一 push 就部署**：`.github/workflows/deploy-pages.yml` 由 `push` 到 `main`（`apps/web/**` 變動）直接觸發，也可以手動執行。它不等 Web CI，所以測試失敗的程式也會部署到 GitHub Pages。
- **tag 不代表線上版本**：Web CD 判斷版號已發布時只略過發版，網站照樣由 Deploy Pages 部署。`web-v<版號>` 只是發版紀錄，沒有 bump 的修改也會上線。
- **同版號的修正可能被留在舊內容**：Web CD 沒有 Backend CD、Backend Go CD、Platform CD 的部署內容比對（#80）。Web 一旦改成「版號關卡之後才部署」，同一個版號的兩個 commit 接連合併時，就會遇到 #80 處理過的情況：較舊的 commit 先建立 tag，較新的 commit 看到 tag 就略過，網站停在舊內容。
- **權限與 concurrency 和另外三條線不一致**：Web CD 在 workflow 層級直接給 `contents: write`，沒有 concurrency。
- **看守測試不足**：Deploy Pages 沒有任何看守測試。
- **工具版本寫在多處**：Node（26）與 pnpm（10）分別寫在 `web-ci.yml` 的兩個 job 與 `deploy-pages.yml`。

## Root Cause

- Deploy Pages 是獨立的 push workflow，不在 Web CD 的版號關卡之後，所以「部署」和「發版」是兩條互不相干的路徑。
- Web CD 的 release job 是自己寫的一份，沒有使用其他三條線共用的發版流程，也就沒有那三道部署內容比對。
- 跨線的看守與工具版本，當初都只為後端各寫一份。

## Proposed Solution

讓 Web 和另外三條線走同一個形狀：先過 CI，再過版號關卡，然後部署，最後建立 tag 與 Release。

- **部署只經過 Web CD**：`deploy-pages.yml` 改成只接受 `workflow_call`，拿掉 `push` 與 `workflow_dispatch`，由 Web CD 在版號關卡之後呼叫。它建置的是 Web CI 驗證過的那個 commit（`workflow_run.head_sha`），建置的 job 先確認 commit 位於 main。Pages 部署成功之後，才以 `01-share-release-workflow`（#146，已合併）抽出的 `.github/workflows/release-component.yml` 建立 `web-v<版號>` tag 與 Release。每個 tag 因此都對應一次成功的部署（發版失敗時線上可能比最新的 tag 新），代價是任何 Web 修改都要 bump 才會上線。
- **Web CD 套用同一套比對規則**：版號關卡的步驟和 `deploy-component.yml` 的 build job 逐字相同，由看守測試確認，包含：
  - 讀版號、檢查 tag
  - 建置前比對部署內容和 main
  - 略過時的說明
  - main 版號沒有 tag 的提醒
  - 部署內容在 tag 之後有變更的提醒

  建立 tag 前的比對由共用發版流程負責。讀版號新增 `package-json` 方式，以 sed 讀 `apps/web/package.json` 頂層的 `version`，Web CD 再以 `node` 讀一次交叉比對，兩者不同就失敗。

  共用發版流程第一步的輸入檢查（#146 加上元件名稱與 tag 前綴的格式）對 Web 傳入的 `Web`、`web-v` 都成立；它不檢查的版號檔路徑與 Release Notes 路徑，Web CD 以字面值寫死、由看守測試確認，`release-component.yml` 裡「格式由 `deploy-component.yml` 的 build job 驗證」的註解一併改成涵蓋 Web CD。
- **權限與 concurrency 對齊另外三條線**：workflow 層級 `permissions: {}`，各 job 只宣告自己需要的權限；workflow 層級的 concurrency 和 Platform CD 同一個寫法。
- **補上看守測試**：
  - Deploy Pages、Web CD 的看守測試。
  - Web CI 的觸發路徑涵蓋 Web 的部署內容。
  - 發版線表（`release_lines_test.go`）補齊 Web 這一列，並確認只有 Web CD 會部署 GitHub Pages。
- **工具版本只寫一處**：Node 寫進 `apps/web/.node-version`，pnpm 寫進 `apps/web/package.json` 的 `packageManager`，workflow 改從這兩個檔案讀。
- **主 spec 的追溯清單跟上 #146 的測試搬移**：`openspec/specs/delivery-pipelines/spec.md` 的 `@trace` 還列著搬移前的測試檔。封存時，這個 change 沒修改的兩條需求直接補上新的測試檔與 `release-component.yml`；以 MODIFIED 改寫的兩條在封存覆蓋後和原本的清單取聯集再補。
- **bump Web 的 patch 版號**：`1.8.1` → `1.8.2`。`package.json` 是部署內容，改了要 bump 才會部署。合併後的第一個 Web CD run 也會實際跑過整個新流程。

## Non-Goals (optional)

- 不併入 #81（CI 看守與維運文件補強），也不併入 #132、#133、#134（部署內容比對的強化）。和它們重疊的檔案：
  - #81：`infra/README.md`、`infra/contract/workflows/release_lines_test.go`（#81 的「跨發版線的關卡」評估會用到發版線表）、`.github/workflows/deploy-component.yml`（這個 change 只在 `read_version` 加一個分支）
  - #132：`.github/workflows/deploy-component.yml` 的比對步驟（Web CD 逐字複製 build job 的比對步驟，#132 改那些步驟時要連 `web-cd.yml` 一起改，看守測試會擋下只改一邊的情況）
  - #133：`.github/workflows/release-component.yml` 建立 tag 前的比對（Web 也會用到）
  - #134：`.github/workflows/deploy-component.yml` 的部署內容輸入；Web 的部署內容寫在 `web-cd.yml`，#134 要決定是否一併處理
- 不併入 #139（`delivery-pipelines` 等 spec 的同版號發版措辭對齊）。這個 change 的 delta spec 以 MODIFIED 改寫的「Release workflows deploy only the latest content of a version」，和 #139 要改的是同一條需求。哪個先合併，另一個就要以合併後的文字為底重寫 MODIFIED 區塊（見 tasks 5.1）。
- 不改 Web 的建置內容、Vite 設定或任何畫面。`VITE_API_BASE_URL`、`VITE_API_STAGE` 照舊由 secret 提供；secret 不是 repo 裡的檔案，不在部署內容比對的範圍內。
- 不把 GitHub Pages 納入 IaC。
- 不處理 cfn-lint 的版號與 `infra/contract` 的格式自動修正：這兩件已由獨立的 change `align-infra-ci-tooling`（#144）完成。
- 不改 `github-scripts-test.yml` 的 Node 版本（24）。它測的是 `.github/scripts` 的 Node 腳本，和 Web 的建置是不同的執行環境。
- 不重畫 `.archify/` 的架構圖（#128）。

## Success Criteria

- `infra/contract/workflows` 的看守測試（devcontainer 內 `go test -race -count=1 ./...`）通過。測試確認以下各點：
  - `deploy-pages.yml` 只接受 `workflow_call`。
  - Web CD 依序是版號關卡、Pages 部署、發版。
  - 版號關卡的步驟和 `deploy-component.yml` 逐字相同。
  - `read_version` 的 `package-json` 分支能從 `apps/web/package.json` 讀出版號，遇到巢狀的 `version` 或缺少 `version` 時讀不到。
  - 只有 Web CD 會部署 GitHub Pages。
- `actionlint` 對 `.github/workflows/` 沒有錯誤。
- `apps/web` 在 devcontainer 內以 `pnpm install --frozen-lockfile`、`pnpm test`、`pnpm build` 通過。
- 合併後的觀察：
  - 合併 commit 的 Web CI 成功之後，Web CD 依序部署 GitHub Pages，並在該 commit 建立 `web-v1.8.2` 與 Release「Web v1.8.2」。
  - 這次 push 沒有觸發獨立的 Deploy Pages run。

## Impact

- Affected specs: delivery-pipelines
- Affected code:
  - Modified:
    - .github/workflows/web-cd.yml
    - .github/workflows/deploy-pages.yml
    - .github/workflows/web-ci.yml
    - .github/workflows/deploy-component.yml
    - .github/workflows/release-component.yml
    - apps/web/package.json
    - infra/contract/workflows/web_cd_test.go
    - infra/contract/workflows/web_ci_test.go
    - infra/contract/workflows/release_lines_test.go
    - infra/contract/workflows/release_component_test.go
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/README.md
    - CLAUDE.md
    - README.md
    - apps/web/CLAUDE.md
    - openspec/specs/delivery-pipelines/spec.md
  - New:
    - apps/web/.node-version
    - infra/contract/workflows/deploy_pages_test.go
  - Removed: (none)
