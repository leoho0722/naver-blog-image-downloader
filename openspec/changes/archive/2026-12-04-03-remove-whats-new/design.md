## Context

現況（2026-12-02，`main` 為 `cccf85a`）：

- Python 後端以 `@route("/api/whatsNew", method="POST")` 註冊 `handle_whats_new`，依 body 的 `version` 與 `locale` 讀取 S3 的 `whatsnew/<version>/whats_new_<locale>.json`；請求 log 以 `whats_new_<version>_<locale>` 為識別寫到 `jobs/` 底下，該前綴有一天到期的生命週期，不會長期留存。
- 內容由 `apps/backend/scripts/manage_whats_new.py` 上傳與列出，它以 `setdefault` 從本機 `.env` 載入金鑰。`apps/backend/mock/` 有四份範例 JSON（en、ja、ko、zh-TW，實際列目錄確認）。
- 唯一的呼叫端是 `mobile-v1.6.1` 的 `WhatsNewDataSourceImpl`。Web 不呼叫這個 API（`git grep` 在 `apps/web` 沒有結果）。
- 現行 Python 執行政策含 `S3WhatsNewReadWrite`（`whatsnew/*` 的讀寫）與 `S3WhatsNewList`（`ListBucket`，條件限定 `s3:prefix` 為 `whatsnew/*`）兩段。

本變更第二階段開始時的預期狀態，來自 01 與 02 的設計，以及 01 在 2026-12-02 完成的正式現況盤點（`prod-inventory.md`）：

- `01-manage-all-environments-with-cloudformation` 把正式 API Gateway、Python Lambda、執行角色與受管政策、S3 匯入 `infra/api-gateway.yaml` 與 `infra/photo-resources.yaml`。正式那一側含 `/api/whatsNew` 路由（以 `HasWhatsNewRoute` 條件只在正式建立）與上述兩段權限。匯入後路由、整合與呼叫權限使用預設刪除行為，從模板刪掉就會從 AWS 移除（01 的「資源的刪除政策與防誤刪」）。01 的盤點顯示正式 API 的三條路由各有獨立的整合，What's New 的呼叫權限 `SourceArn` 為 `/*/*/api/whatsNew`，兩者都只服務這條路由；正式 bucket 開啟版本控制。
- 01 由 root 建立 `naver-prod-deployer` 與 `NaverProdDeployerPolicy`（2026-12-02 已建立）。該政策允許讀、寫、刪除正式 bucket 的 `whatsnew/`，因為 01 預期它用於管理 What's New 內容；01 的 5.1 收窄政策時，另加入刪除舊版本所需的 `s3:ListBucketVersions`（限定 `whatsnew/` 前綴）與 `s3:DeleteObjectVersion`（`whatsnew/*`）。2026-12-02 架構審查第 8 項指出：使用最頻繁的操作綁在帳戶管理等級的身分上。使用者決定不另設專用身分，改為之後整個移除 What's New。
- `02-launch-ai-parser-in-production` 修改同一批模板、`infra/README.md` 與帳戶基礎 stack，原定讓後端版號成為 `1.7.0`；它合併後修正 CD 時 patch bump，實際發布的是 `backend-v1.7.1`（`1.7.0` 沒有 tag）。02 也把 `NaverProdDeployerPolicy` 更新為 v3：在 v2 之外加入正式 Go repository 的建立與推送、`prod/` 之下 secret 的 `DescribeSecret`，以及 AI 費用緊急止血的保留並行數與正式 stage 的 `apigateway:PATCH`；`naver-prod-deployer` 因此多了首次建立或重建 `prod-ai-parser` 與 AI 緊急止血的用途。後端 CD 改由共用的 `deploy-backend-component.yml` 部署。
- 2026-12-02 使用者決定 01、02、03 同時開工（見「與 01、02 並行開發」）。

## Goals / Non-Goals

**Goals:**

- 正式與測試的 API、Python 後端都不再提供 `/api/whatsNew`，請求得到 404。
- 模板裡的 Python 執行政策與 `NaverProdDeployerPolicy` 都沒有 `whatsnew/` 權限，正式 bucket 沒有 `whatsnew/` 物件。
- repo 內除了 Spectra 文件與 `.archify/` 之外，不再出現 What's New 的程式、工具、範例資料或操作說明。
- `naver-prod-deployer` 沒有例行用途，只在匯入、部署帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血與其他緊急修復時暫時啟用。
- 不需要 01、02 檔案的部分與 01、02 同時開發，縮短整體時程。

**Non-Goals:**

- `mobile-v1.6.1` tag 與 git 歷史中的 What's New 程式和範例資料：保留，作為行動版最後一版的紀錄。
- `.archify/` 架構圖：與 01 相同，不在範圍內。
- `openspec/specs/` 裡列出 `apps/mobile/...whats_new...` 路徑的既有實作紀錄，以及已封存的 change：屬於歷史紀錄，不修改。
- 為 Web 新增 What's New 功能：`web-app-with-backend-packaging` 已把它列為不做的範圍，本變更維持該決定。
- 另設 What's New 專用身分：功能移除後就沒有需要這個身分的操作。

## Decisions

### 與 01、02 並行開發，模板移除在 02 之後

2026-12-02 使用者決定本變更與 01、02 同時開工，分兩個階段：
1. **第一階段（與 01、02 並行）**：從 `main` 開分支 `features/remove-whats-new`，放在獨立的 git worktree `.spectra/worktrees/03-remove-whats-new`。只做 01、02 都不改的檔案：Python 的 What's New 路由與儲存類別、新的路由測試、後端版號，以及 `manage_whats_new.py`、`apps/backend/mock/` 的範例資料與 `apps/backend/tests/api.http` 的 What's New 段落。
2. **第二階段（02 合併並封存後）**：把分支 rebase 到最新的 `main`，確認 01、02 的模板與版號，再移除模板內容、改寫文件、預覽變更清單並合併；之後依「部署、刪除資料、收回權限的順序」處理正式資料與權限。預期 rebase 衝突只在 `apps/backend/pyproject.toml` 的版號（取 `2.0.0`）。

模板移除仍排在 01、02 之後：
- **依賴 01**：01 完成後，路由與執行政策由模板管理。移除只要刪掉模板內容，CloudFormation 會先產生變更清單（change set）供檢視，再刪除路由並更新政策。
- **排在 02 之後**：02 修改同一批模板、`infra/README.md` 與後端版號。排在後面可避免兩個分支修改同樣的地方，也讓版號以 02 發布的版本為基準（實際為 `1.7.1`，見「後端版號升為 2.0.0」）。

01 的 `infrastructure-environments` 規格只描述匯入後既有路由仍可使用，不點名 `/api/whatsNew`，所以本變更不需修改那份規格。

替代方案：在 01 之前移除。那時正式 API 不在模板內，刪除路由與修改政策都要用 root 手動執行；01、02 的編號、版號與文件也要重排。不採用。從 02 的分支開分支（疊在前一個分支上）可提早做模板部分，但 01、02 每次變動都要連帶 rebase，使用者選擇從 `main` 開分支。
### 後端版號升為 2.0.0

移除對外 API 屬於根目錄 `CLAUDE.md` 的「API 破壞性變更」，所以後端從 `1.7.0` 升為 `2.0.0`。Backend CD 依此建立 `backend-v2.0.0` tag 與 Release。第一階段在 `main`（當時為 `1.6.0`）上直接把版號改為 `2.0.0`，第二階段 rebase 時版號衝突取 `2.0.0`。若實際順序改變，例如 02 未發布 `1.7.0`，就以第二階段開始時已 commit 的版號為基準重新計算，並以 `/spectra-ingest` 寫回。2026-12-04 第二階段開始時 `main` 為 `1.7.1`（02 的 CD 修正 patch bump，`1.7.0` 沒有 tag），依此重新計算仍是 major 的 `2.0.0`，rebase 時版號衝突取 `2.0.0`。

### 已安裝的行動版 App 改用內建內容

`mobile-v1.6.1` 的 `WhatsNewDataSourceImpl` 在 API 回傳非 2xx 或 JSON 解析失敗時，會改用 App 內建的繁體中文 `onboardingEntry` 與 `whatsNewRegistry`，不會顯示錯誤（已讀過該 tag 的程式確認）。移除 API 後，已安裝的行動版 App 仍可運作，非繁體中文的使用者會看到繁體中文的內建內容。行動版已停止維護，接受這個差異，不保留回傳空內容的相容端點。

### 部署、刪除資料、收回權限的順序

1. 合併後由 Backend CD 部署：新映像不再有 What's New 的處理程式，API stack 刪除路由，Python 執行角色失去 `whatsnew/` 權限。
2. 部署驗收通過後，以 `naver-prod-deployer` 備份並刪除 `whatsnew/` 物件，以及版本控制留下的舊版本與刪除標記。刪除需要它現有的 `whatsnew/` 權限（含 01 的 5.1 加入的 `s3:ListBucketVersions` 與 `s3:DeleteObjectVersion`），所以必須在收回權限之前進行。
3. 最後由使用者同意後以 root 更新 `NaverProdDeployerPolicy`，移除所有 `whatsnew/` 權限（含版本相關的兩項），再停用 `naver-prod-deployer` 的金鑰。新版本以 02 設定的 v3 為基礎，只移除 `whatsnew/` 相關的 statement，02 加入的正式 Go repository、正式 secret 與緊急止血權限都保留。

文件（`infra/README.md` 等）在合併前就寫成最終狀態。合併到第 3 步完成之間，文件與實際權限會有一段落差；第 3 步完成後兩者一致。

### 正式資料先備份到 repo 外再刪除

刪除 S3 物件無法復原；正式 bucket 開啟版本控制（01 的 `prod-inventory.md`），刪除只會留下刪除標記，要另外刪除舊版本與刪除標記。

刪除前先用 `aws s3 sync` 把 `whatsnew/` 下載到 repo 外的目錄，向使用者列出物件數量與備份位置，取得同意後才刪除；另外以 `list-object-versions` 列出舊版本與刪除標記的數量，取得同意後一併刪除。repo 是公開的，備份不 commit。

測試 bucket 以 `naver-test-deployer` 檢查；有物件時走同一流程。

### 合併前預覽正式 stack 的變更清單

Backend CD 部署時會直接執行變更，不會停下來等人檢視。所以合併前由主對話以暫時啟用的 `naver-prod-deployer`，用分支上的模板、正式參數檔、`--role-arn` 指定的正式執行角色，以及正式函式目前的映像 digest，對 `prod-photo-resources` 與 `prod-api-gateway` 各建立一份不執行的變更清單。

預期只有兩類變更：刪除 What's New 路由與只服務它的整合、呼叫權限（01 的盤點確認兩者都專屬於這條路由），以及更新 Python 受管政策；沒有任何資源被替換（Replacement）。向使用者逐項說明後刪除這兩份變更清單，再開 PR。

### 一致性檢查改為確認 What's New 不存在

01 的 `infra/contract/shared` 檢查正式那一側等於盤點結果，其中包含 What's New 路由與權限。本變更把這些斷言改成反向：

- 以測試與正式參數檔求值 API 模板後，沒有任何 route key 含 `/api/whatsNew`。
- 求值 photo-resources 模板後，Python 執行角色的政策沒有指向 `whatsnew/` 的資源，也沒有 `s3:prefix` 為 `whatsnew/*` 的條件。
- `HasWhatsNewRoute` 條件不再存在。

這樣日後有人把 What's New 加回模板時，CI 會失敗。

## Implementation Contract

**行為**

- 對正式 API 送出 `POST /api/whatsNew` 會得到 404：路由刪除後由 API Gateway 回應；在路由刪除前、新映像已上線的短暫期間，由 Python 回 `{"error": "未知的路徑: /api/whatsNew"}`。兩種情況都不讀寫 S3。
- `/api/photos` 的提交、狀態查詢、打包與打包狀態查詢不受影響。
- 執行角色與 `naver-prod-deployer` 都無法讀寫 `whatsnew/`；正式 bucket 沒有 `whatsnew/` 物件。

**介面與資料**

- `routes` 套件只匯入 `photos`。`job_store` 套件匯出 `JobStore`、`LogStore`、`PackageStore`，不再有 `WhatsNewStore`。
- `apps/backend/pyproject.toml` 的 `version` 為 `2.0.0`。
- 模板：`infra/api-gateway.yaml` 沒有 What's New 路由與 `HasWhatsNewRoute` 條件；`infra/photo-resources.yaml` 的 Python 受管政策在正式環境只剩 `jobs/`、`packages/` 與自呼叫的權限；測試環境另保留 01 的整個 bucket `s3:ListBucket` 與清除中斷上傳的權限，沒有任何指向 `whatsnew/` 的資源或前綴條件。

**失敗模式**

- 變更清單出現替換、或出現 What's New 以外的刪除：停止，回頭修正模板或以 `/spectra-ingest` 更新設計，不合併。
- Backend CD 部署失敗：CloudFormation 自動回滾到上一版。修正後以 patch 版號重新發布。
- 備份失敗或物件數量與 `list` 結果不符：不刪除資料，向使用者回報。

**驗收方式**

- `apps/backend` 的 `PYTHONPATH=src python -m unittest discover -s tests`、`ruff check .`、`ruff format --check .`。
- `infra/contract` 的 `go test -race ./...`，以及全部模板的 `cfn-lint`。
- `git grep -n -i -E 'whats_?new' -- . ':!openspec' ':!.archify' ':!apps/backend/tests/test_routes.py' ':!infra/contract/shared'` 沒有輸出（新的路由測試刻意送出 `/api/whatsNew`，`infra/contract/shared` 的回歸測試刻意斷言 What's New 不存在，兩者都不在搜尋範圍內；2026-12-04 實作 2.4 時補上後者）。
- 部署後：正式 API 的 404 與 `/api/photos` 驗收、兩個正式 stack 的漂移偵測為 `IN_SYNC`、`whatsnew/` 列出為空、IAM 政策模擬對 `naver-prod-deployer` 回傳 `implicitDeny`。

**範圍**

- 範圍內：Python 路由與儲存類別、兩份共用模板、`infra/contract/shared` 測試、管理腳本、範例資料、`apps/backend/tests/api.http`、後端文件、`apps/backend/CLAUDE.md`、`infra/README.md`、正式與測試 bucket 的 `whatsnew/` 物件、`NaverProdDeployerPolicy`。
- 範圍外：Go 後端、Web、`infra/ai-parser.yaml`、帳戶基礎 stack 的部署角色與執行角色、Backend CD 與其他 workflow 的結構、Non-Goals 所列項目。

## Risks / Trade-offs

- [刪除 S3 物件無法復原] → 先備份到 repo 外，列出數量並取得同意後才刪除；行動版 App 另有內建內容。
- [移除 `S3WhatsNewList` 可能改變其他前綴讀取不存在物件時的回應] → 該段的 `s3:prefix` 條件只在列出請求中有值，讀取 `jobs/` 與 `packages/` 時不適用，所以移除後這兩個前綴的行為應不變（依 IAM 條件的評估方式推論，未實測）。部署後的 `/api/photos` 驗收會實際確認，結果不符時以 `/spectra-ingest` 更新設計。
- [合併後到收回權限前，文件與實際權限不一致] → 依「部署、刪除資料、收回權限的順序」在同一次驗收內完成，未完成的步驟留在 tasks 中。
- [01 或 02 實作時改變了路由或政策的寫法] → 1.2 先確認模板與版號的實際狀態，不符就以 `/spectra-ingest` 更新後再繼續第二階段。
- [第二階段 rebase 衝突] → 第一階段只改 01、02 不改的檔案；預期只有 `apps/backend/pyproject.toml` 的版號衝突，其他衝突時停下回報。
- [非繁體中文的行動版使用者看到繁體中文的內建內容] → 行動版已停止維護，接受此差異。

## Migration Plan

1. 第一階段（與 01、02 並行）：從 `main` 開 worktree，移除 Python 的 What's New、新增路由測試、版號改為 `2.0.0`，刪除管理工具與範例資料。
2. 第二階段：02 合併並封存後 rebase 到 `main`，確認模板與版號的實際狀態，再移除模板內容與文件，CI 通過。
3. 合併前預覽兩個正式 stack 的變更清單，經使用者確認後開 PR，由使用者合併。
4. Backend CD 部署 `2.0.0`，驗收 404、`/api/photos` 與漂移偵測。
5. 備份並刪除 `whatsnew/` 物件。
6. 收回 `NaverProdDeployerPolicy` 的 `whatsnew/` 權限，並停用金鑰。

回滾：第 4 步之後若 `/api/photos` 出問題，標準路徑是 revert 本變更並以 patch 版號重新發布，CD 會把路由與權限加回。第 5 步之後要恢復 What's New 資料時，從備份以 `aws s3 sync` 上傳回去。
