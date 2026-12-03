## Why

測試環境已由 `infra/` 的 CloudFormation 模板管理，正式環境卻仍是手動建立的資源：API Gateway 由主控台建立，S3 bucket 與 Lambda 角色的受管政策由 `apps/backend/scripts/setup-aws-resources.sh` 建立；Backend CD 以長期 access key 推映像後執行 `aws lambda update-function-code`，再以腳本覆寫記憶體、逾時與環境變數，並每次以 `create-policy-version` 改寫角色的受管政策。正式設定因此不在版控內，無法審查、無法重現，也與測試環境各自演變。CI 使用長期金鑰，外洩時影響範圍大。

另外，Backend CD 與 Web CD 都以 `workflow_run` 接在 CI 之後，只篩選觸發端的分支名稱 `main` 與 CI 結論。fork 從名為 `main` 的分支發 PR、CI 通過後也會觸發 CD；Web CD 目前會 checkout 該次 CI 的 commit（可能是 fork 的程式），並帶著 `LKAI_*` 金鑰與 `contents: write` 執行 repo 內的本地 action。本變更把 Backend CD 改成 checkout CI 驗證過的 commit，若不補來源檢查，同樣的漏洞會延伸到正式 AWS 部署，因此兩個 CD 一併修正。

`add-go-agent-photo-parser` 把「匯入既有正式 API Gateway」「建立正式環境資源或變更既有正式模板、政策與發布流程」列為該變更的範圍限制，留給後續處理；本變更承接這部分。

## What Changes

- PR #39（`add-go-agent-photo-parser`）已合併，舊 CD 已發布 `backend-v1.6.0` 與 `web-v1.7.0`；本變更從最新的 `main` 開分支實作，後端版號為 `1.6.1`，Web 因 CD 修正為 `1.7.1`。
- `infra/` 改為四份模板：
  - `infra/photo-resources.yaml`：Python Lambda、執行角色與受管政策、S3、日誌群組，測試與正式共用。
  - `infra/api-gateway.yaml`：HTTP API、stage、這個 API 的全部路由（含只在啟用 AI 解析器的環境建立的 `/api/photos/agent`）、整合、CORS 與呼叫權限，測試與正式共用。
  - `infra/ai-parser.yaml`：Go AI 解析器的 Lambda、角色與日誌群組，輸出 Go 函式 ARN；模板接受 `test` 與 `prod`，本變更只部署 `test`，正式部署由接續的 `02-launch-ai-parser-in-production` 加入。
  - `infra/account-bootstrap.yaml`：各環境的部署角色與 CloudFormation 執行角色、測試角色的權限邊界、三個 ECR repository；部署角色參照帳戶內既有的 GitHub OIDC provider（屬於另一個專案的 stack，本專案不管理）；由本機部署，不由 CD 部署。
- 設定值依性質分三處存放：設計上固定的值（模型、圖片主機、節流、記憶體、逾時）寫在模板；公開的環境識別與開關寫在 repo 的參數檔 `infra/params/<stack 名稱>.json`，每次部署明確傳入；只有含帳號 ID 或需保護的值沿用 stack 前值。GitHub 只存帳號 ID 一個 secret。
- stack 之間以 `<環境>-` 開頭的 export 傳遞 bucket 與函式 ARN，依賴單向：photo-resources → ai-parser → api-gateway。條件以功能命名，正式與測試的差異清單寫進 `infra/README.md`。
- 資源依性質設定刪除政策：持有資料或對外識別的資源保留（新建的在建立失敗回滾時刪除），路由、整合與呼叫權限隨模板刪除；正式 stack 與帳戶基礎 stack 開啟 termination protection，部署角色不能刪除 stack。
- 以 CloudFormation resource import 接管正式環境的 API Gateway、Python Lambda、執行角色與兩個受管政策、S3 bucket（含 `/api/whatsNew` 使用的 `whatsnew/` 資料）、日誌群組與 ECR repository，以及 Lambda 主控台留下的 Function URL 與 `ANY /naver-blog-image-downloader` 路由。以分支上的 commit 順序進行：匯入用的版本完全等於現況（依 1.2 盤點的 `prod-inventory.md`），對齊到漂移偵測沒有差異後，下一個 commit 才加入預期差異（自呼叫權限補上帶版本的函式 ARN、輸出、刪除政策、`Environment` 標籤）。匯入與更新都經由正式 CloudFormation 執行角色進行，合併前就實際用過該角色。API 網址、函式名稱與 bucket 不變。
- 接管後以審查過的 change set 移除兩個沒有人使用的公開入口：不需驗證就能繞過 API Gateway 呼叫函式的 Function URL（含兩條公開呼叫權限），以及只會回 404 的 `ANY /naver-blog-image-downloader` 路由。
- Backend CD 改以 GitHub OIDC 取得正式部署角色，只在 Backend CI 是本 repo 對 `main` 的 push 觸發、且該 commit 位於 `main` 時才部署；拆成無 AWS 權限的建置 job、只有部署權限的部署 job 與只有寫入 repo 權限的發版 job；映像標籤含 commit，以映像 digest 與參數檔執行 `aws cloudformation deploy` 更新正式 stack；移除覆寫函式設定與改寫 IAM 政策的步驟；concurrency 設在 workflow 層級；版號已發布時失敗。
- Web CD 加上同樣的來源檢查（只處理本 repo 對 `main` 的 push 所觸發、位於 `main` 的 commit），其餘發版流程不變。
- 一致性檢查分工：Go 常數與模板字面值的檢查留在 `apps/backend-go`；模板不變量與 workflow 結構改由獨立的 Go 模組 `infra/contract` 以真正的 YAML 解析檢查；Backend CI 在部署前檢查兩份共用模板；新增不連動任何 CD 的 `infra-ci.yml`，在 `infra/` 或 workflow 變更時檢查全部模板與 workflow。
- 新增從 `main` 手動觸發的測試環境部署 workflow：模板與參數檔取自 `main`，映像取自指定的分支或 commit（先解析成 commit SHA）；建置與部署分屬不同 job，映像使用每次執行唯一的標籤；測試 API ID 不經 workflow 傳遞，執行摘要只輸出 commit、映像 digest 與 stack 狀態；測試 stage 設定節流。帳戶的 Lambda 並行上限只有 10 且由帳戶內所有專案共用，無法設定保留並行數，Go 函式不設保留並行數。
- GitHub `production` 與 `test` environment 都只允許從 `main` 部署；本 repo 的 OIDC `sub` 改用含 owner 與 repo 數字 ID 的不可變格式，部署角色以此辨識 repo；帳號 ID 存為 environment secret，角色 ARN 與 ECR URI 在 workflow 內組成，並遮蔽 log 中的帳號 ID。
- 新增本機操作用的 IAM user `naver-prod-deployer`：權限足以建立部署角色，屬帳戶管理等級；平時停用金鑰，只在匯入、帳戶基礎 stack、`whatsnew/` 管理與緊急修復時暫時啟用，並建議要求 MFA。部署帳戶基礎 stack 前收窄範圍，不涵蓋帳戶內其他專案的資源。
- 移除手動部署正式資源的 `apps/backend/Makefile` 部署目標與 `deploy-image.sh`、`update-function.sh`、`setup-aws-resources.sh`；`manage_whats_new.py` 保留。`infra/README.md` 改寫為操作手冊，含標準與緊急回復程序。
- 合併後驗收兩個 CD 與測試部署，再停用 CI 的長期 access key、移除舊 secrets，並停用 `naver-prod-deployer` 的金鑰。

## Non-Goals

- 正式環境啟用 Go AI 解析器或 `/api/photos/agent` 路由：2026-12-02 使用者決定 AI 解析器要正式上線，並拆成兩個有順序的變更，正式上線由接續的 `02-launch-ai-parser-in-production` 處理。本變更只讓 AI 解析器模板的結構能沿用到正式環境。
- 把 GitHub Pages 納入 IaC，或改變 Web 的建置與 Pages 部署流程：Pages 不是 AWS 資源，`VITE_API_BASE_URL`／`VITE_API_STAGE` 不變；Web CD 只加上觸發來源檢查。
- 在 repo 記錄帳號 ID 或含帳號 ID 的 ARN、URI：repo 為公開，這些值只放在 GitHub environment secrets 與 repo 外的本機檔案。已公開的資源名稱（例如預設 bucket 名稱、映像名稱、受管政策名稱）不另外隱藏。
- 調整正式環境的執行設定（記憶體、逾時、CORS、IAM 權限範圍，含既有的 `s3:HeadObject`）：模板先完整重現現況；例外只有兩項：Python 自呼叫權限補上帶版本的函式 ARN，以及移除未使用的 Function URL 與 `ANY /naver-blog-image-downloader` 路由，見 design。
- 管理帳戶內的 GitHub OIDC provider：它屬於另一個專案的 stack `xmd-github-cd`（設為保留），同一帳戶的同一網址只能有一個 provider；本專案的部署角色只參照它。
- 為 Go 函式設定保留並行數：2026-12-02 盤點發現帳戶的 Lambda 並行上限為 10，AWS 一律保留 100 個未保留並行數，無法設定；使用者決定不申請提高上限、改以測試 stage 節流限制費用。
- 處理正式 bucket 的儲存累積：bucket 開啟版本控制但沒有舊版本到期，`packages/` 也沒有到期規則；本變更如實重現，另行追蹤。
- 為正式 Lambda 執行角色加上權限邊界：正式 CloudFormation 執行角色能改寫該角色的受管政策，這個信任假設記錄在 design，邊界留待後續變更。
- 為 `whatsnew/` 內容管理另設專用身分：2026-12-02 架構審查提出，使用者決定不處理：What's New 之後會由 `03-remove-whats-new` 整個移除，在那之前沿用 `naver-prod-deployer`。

## Capabilities

### New Capabilities

- `infrastructure-environments`: 測試與正式環境由版控模板建立與更新，正式資源以匯入方式接管，CD 以 OIDC 部署角色更新各環境且只處理本 repo 推送到 `main` 的 commit；Go AI 解析器的運算資源放在獨立的模板，不進共用模板，也不由 Backend CD 部署；設定值的來源可在版控中審查。

### Modified Capabilities

- `backend-ai-photo-parser`: 「Test extraction infrastructure can be provisioned independently」改為由共用模板與 AI 解析器模板以 `test` 環境建立，測試 stack 由手動觸發的部署 workflow 或本機部署更新。

## Impact

- infra/photo-resources.yaml、infra/api-gateway.yaml、infra/ai-parser.yaml、infra/account-bootstrap.yaml 與 infra/params/ 下的參數檔（新增）；infra/test-photo-resources.yaml 與 infra/test-api-gateway.yaml 在測試環境遷移後移除；infra/README.md 改寫。
- 新增 Go 模組 infra/contract（模板與 workflow 的一致性檢查）；apps/backend-go/infra_contract_test.go 只保留 Go 常數與模板字面值的檢查。
- .github/workflows/backend-cd.yml 改用 OIDC 與 CloudFormation 部署並拆成三個 job；.github/workflows/web-cd.yml 加上觸發來源檢查；新增 .github/workflows/deploy-test.yml 與 .github/workflows/infra-ci.yml；.github/workflows/backend-ci.yml 的觸發路徑加入兩份共用模板與其參數檔並新增模板檢查；.github/workflows/backend-go-ci.yml 的觸發路徑縮小。
- apps/backend/Makefile 的部署目標與 apps/backend/scripts/ 中的三支部署腳本移除；apps/backend/README.md、apps/backend/docs/README_zh-TW.md、apps/backend/docs/README_en-US.md、apps/backend/.env.example、apps/backend/CLAUDE.md、apps/backend-go/README.md 與根目錄 README.md 的部署說明更新；apps/backend/pyproject.toml 版號 `1.6.1`，apps/web/package.json 版號 `1.7.1`。
- AWS：新增 IAM user `naver-prod-deployer`、各環境的部署角色與執行角色、測試權限邊界政策、stack `naver-account-bootstrap`（參照既有的 GitHub OIDC provider，不建立新的）；正式資源改由 `prod-photo-resources` 與 `prod-api-gateway` 管理並開啟 termination protection；正式函式的 Function URL 與 `ANY /naver-blog-image-downloader` 路由移除；測試新增 `test-ai-parser` stack；舊的 CI 長期 access key 停用。
- GitHub：`production` 與 `test` environment（部署分支限定 `main`）、本 repo 啟用 OIDC 不可變 `sub`、environment secret `AWS_ACCOUNT_ID` 與變數 `AWS_REGION`；移除 `AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_LAMBDA_FUNCTION_NAME`、`S3_BUCKET_NAME`、`AWS_ECR_REPOSITORY_URI` 等 repository secrets。
