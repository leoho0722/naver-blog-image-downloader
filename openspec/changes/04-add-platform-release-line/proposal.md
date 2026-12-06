## Why

API Gateway 是兩個後端共用的入口（`POST /api/photos` 接 Python、`POST /api/photos/agent` 接 Go），現在卻掛在 Python 的發版線：模板放在 `infra/api-gateway.yaml`，由 Backend CD 在更新 `prod-photo-resources` 之後一起部署。改 Go 的路由、AI 節流或 CORS，都得 bump Python 的版號並重新部署 Python。「後端與 CI/CD 對齊計畫」（2026-12-04 定案）決定把共用的基礎設施交給獨立的「平台發版線」，這是 CI/CD 第一批的第 3 個（最後一個）change；照片 bucket 之後在「照片 bucket 拆出」階段才接進這條線。

另外，`03-unify-version-rule` 把 Backend CD 改成「版號已發布就略過」之後，留下一個風險：略過的綠色 run 可能在排隊時取代等待中的部署 run，新版號沒有部署卻沒有任何紅色提醒。當時記在 Non-Goals，由下一個修改共用部署 workflow 的 change（也就是這個）實作 warning。

## What Changes

- **平台發版線的檔案**：新增 `infra/platform/`，放版號檔 `infra/platform/VERSION`（首版 `1.0.0`，tag 為 `platform-v<版號>`），並把 `infra/api-gateway.yaml` 搬到 `infra/platform/api-gateway.yaml`（內容不變，只更新註解）。參數檔留在 `infra/params/`。
- **Platform CI**（新增 `.github/workflows/platform-ci.yml`）：`push` 與 `pull_request` 監聽同一組路徑（平台模板與版號檔、API Gateway 的兩個參數檔、平台的一致性檢查與 `infra/contract` 根套件、這份 CI 檔），以 cfn-lint 檢查平台模板，並執行平台的一致性檢查；只讀取，不部署。
- **Platform CD**（新增 `.github/workflows/platform-cd.yml`）：以 `workflow_run` 接在 Platform CI 之後，套用和 Backend CD 相同的來源條件，concurrency 自成一個 group。呼叫共用部署 workflow，不建置映像，只更新 `prod-api-gateway`；版號已發布時略過，並逐一列出平台模板目錄與正式參數檔有沒有尚未部署的變更。
- **共用部署 workflow 改成映像可選並改名**（`.github/workflows/deploy-backend-component.yml` 改名為 `.github/workflows/deploy-component.yml`，名稱 `Deploy Component`，映像 artifact 改叫 `component-image`）：Dockerfile、建置目錄與 ECR repository 三個輸入改為選填，必須三個都給或都不給；不給時不建置、不上傳、不推送映像，stack 清單也不能有接收映像的 stack。模板路徑只允許 `infra/` 根目錄或 `infra/platform/`（白名單，新增發版線的模板目錄時要明確改格式）。
- **略過時提醒 `main` 的版號還沒部署**：共用部署 workflow 因 tag 已存在而略過時，以一個獨立的步驟比對 `origin/main` 宣告的版號；那個版號還沒有 tag（或讀不到）就輸出 warning，請操作者先確認 `main` 最新 commit 的 CI 或等待中的 CD run 是否還沒跑完，都沒有再找被取消或失敗的 run 重跑。run 仍然成功，版號關卡的步驟不變。Backend CD、Backend Go CD 與 Platform CD 都適用。
- **Backend CD 不再部署 API Gateway**：stack 清單只剩 `prod-photo-resources`；Release Notes 路徑與略過說明的路徑拿掉 API Gateway 的模板與參數檔（略過說明從五個路徑變成三個）。Backend CI 不再監聽、也不再檢查 API Gateway 的模板與參數檔。
- **一致性檢查拆出平台子套件**：`infra/contract/shared` 裡 API Gateway 的檢查搬到新的 `infra/contract/platform`，由 Platform CI 執行；`shared` 只留 photo-resources 的檢查，照樣由 Backend CI 執行。`platform` 另外新增一個對照測試，確認 API Gateway 匯入的名稱都由 photo-resources 或 AI 解析器模板輸出，只改其中一邊的 export 或匯入時在 PR 上就失敗。`shared` 與 `platform` 共用的輔助函式（模板在各環境的取值與化簡、公開入口與帳號識別值的偵測），以及 `shared`、`aiparser`、`platform` 三份相同的刪除政策分類表，移到根套件 `infra/contract`，只留一份。
- **其他路徑同步**：Backend Go CI 照樣監聽 API Gateway 模板（Go 的一致性測試會讀它的 AI 路由），路徑改成新位置；Deploy Test 以新路徑部署 `test-api-gateway`；Infra CI 的 cfn-lint 加上 `infra/platform/*.yaml`。
- **文件**：根目錄 `CLAUDE.md` 的版號表加入 platform 一列；根目錄 `README.md`、`infra/README.md`、`apps/backend/CLAUDE.md`、`apps/backend/README.md` 與其兩個語言版本、`apps/backend-go/README.md` 改成新的分工與路徑。`infra/README.md` 的部署順序改成三條線（Python 路由也要「先發後端、再以另一個 PR 發平台」），緊急回復分成 Python 與平台各自的做法，AI 費用的長期關閉改 bump 平台版號。

## Non-Goals

- 不搬照片 bucket：`PhotoBucket` 改由 `prod-photo-storage` 管理是下一個階段「照片 bucket 拆出」，獨立成一個 change。
- 不抽出三條線共用的發版流程，屬於 CI/CD 對齊第二批。（共用部署 workflow 改名原本也排在第二批；PR #78 的 AI 審查提出後，使用者決定提前在這個 change 處理，見 design「共用部署 workflow 改名為 deploy-component.yml」。）
- 不統一 cfn-lint 的版號來源：這次 Platform CI 照樣寫死 `cfn-lint==1.61.0`，和 Backend CI、Infra CI 相同，只留一處屬於第二批。
- 不改 API Gateway 的任何資源、路由、CORS 或節流設定；第一次由 Platform CD 部署時，CloudFormation 應回報沒有變更。
- 不改 AWS 上的角色或帳戶基礎 stack：正式部署角色本來就能更新 `prod-` 開頭的 stack，信任條件以 GitHub environment 判斷，不限定 workflow。
- 不重畫 `.archify/` 的架構圖：照片 bucket 拆出與 CI/CD 對齊第二批還會改 workflow 的結構，等第二批完成後一次重畫，在那之前以 `infra/README.md` 為準。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `delivery-pipelines`: Backend CD 只部署 photo-resources stack（略過說明改為三個路徑，API Gateway 變更不再觸發 Backend CI）；新增平台發版線（Platform CI、Platform CD）的 requirement；新增「略過時 `main` 宣告的版號還沒有 tag 就輸出 warning」的 requirement。
- `backend-ai-photo-parser`: 「Go releases deploy production through their own workflow」的情境「Keep Python and Go releases independent」改成 Backend CD 只更新 photo-resources stack。

## Impact

- Affected specs: 修改 `delivery-pipelines`、`backend-ai-photo-parser`。
- Affected code:
  - 新增 `.github/workflows/platform-ci.yml`、`.github/workflows/platform-cd.yml`、`infra/platform/VERSION`
  - 搬移 `infra/api-gateway.yaml` 到 `infra/platform/api-gateway.yaml`
  - `.github/workflows/deploy-backend-component.yml` 改名為 `.github/workflows/deploy-component.yml`（映像可選、模板目錄白名單、略過時的 warning、名稱與 artifact 改名）；三個呼叫端與 `backend-ci.yml`、`backend-go-ci.yml` 的引用
  - `.github/workflows/backend-cd.yml`、`.github/workflows/backend-ci.yml`、`.github/workflows/backend-go-ci.yml`、`.github/workflows/deploy-test.yml`、`.github/workflows/infra-ci.yml`
  - `infra/contract/shared/`（拆出 API Gateway 的檢查）、新增 `infra/contract/platform/`、`infra/contract/doc.go`、`infra/contract/aiparser/ai_parser_test.go`；根套件 `infra/contract` 新增共用的輔助函式與刪除政策分類表，`shared`、`platform`、`aiparser` 的 `helpers_test.go` 與公開入口偵測改用根套件
  - `infra/contract/workflows/` 的看守測試（新增 Platform CI、Platform CD 的測試，修改 Backend CD、Backend CI、Backend Go CI、Deploy Test、Infra CI 與共用部署 workflow 的測試）
  - `infra/contract/workflows/` 新增行為測試：從共用部署 workflow 取出 `Warn if main's version is unreleased` 與 `Report skipped release` 兩個步驟的腳本，在臨時 git repo 實際執行並檢查輸出
  - `infra/contract/account/identifiers_test.go`（帳號識別值的掃描範圍加上 `infra/platform/` 底下的模板，並確認平台模板在掃描清單內）
  - `apps/backend-go/infra_contract_test.go`（模板路徑）、`infra/ai-parser.yaml`（註解）
  - `CLAUDE.md`、`README.md`、`infra/README.md`、`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend-go/README.md`
- 正式環境：合併後 Platform CD 會以 `1.0.0` 第一次部署 `prod-api-gateway`（模板內容與 `backend-v2.0.2` 部署的相同，預期沒有變更），並建立 `platform-v1.0.0` 的 tag 與 Release。
- 版號：Python、Go、Web 都不升版（沒有改到會部署的程式）；平台從 `1.0.0` 起算。
