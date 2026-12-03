## Why

`POST /api/whatsNew` 只服務已停止維護的 Flutter 行動版 App（最後一版保存在 `mobile-v1.6.1` tag），Web 從未呼叫它（`web-app-with-backend-packaging` 已把 What's New 列為不做的範圍）。保留它就得繼續維護路由、S3 的 `whatsnew/` 資料、執行角色權限與 `manage_whats_new.py`，而且每次更新內容都要啟用帳戶管理等級的 `naver-prod-deployer`。2026-12-02 架構審查第 8 項指出這個問題，使用者決定不另設專用身分，改為整個移除 What's New。`01-manage-all-environments-with-cloudformation` 會先把這條路由與權限納入模板，所以之後的移除只要改模板，CloudFormation 會先產生變更清單供檢視再執行，不必手動修改正式 API。

## What Changes

- **BREAKING** 移除 `POST /api/whatsNew`：刪除 Python 的 `apps/backend/src/routes/whats_new.py` 與 `apps/backend/src/job_store/whats_new.py`（`WhatsNewStore`），路由套件與儲存套件不再匯入或匯出它們。部署後對這個路徑的請求得到 404。
- 從共用模板移除 What's New：`infra/api-gateway.yaml` 刪除 `/api/whatsNew` 路由與 `HasWhatsNewRoute` 條件；`infra/photo-resources.yaml` 的 Python 執行政策刪除 `whatsnew/` 的讀寫與限定該前綴的 `ListBucket`。`infra/contract` 的一致性檢查改為確認兩者都不存在。
- 移除管理工具與範例資料：`apps/backend/scripts/manage_whats_new.py`、`apps/backend/mock/` 的四份 What's New JSON、`apps/backend/tests/api.http` 的 What's New 段落，並更新後端文件、`apps/backend/CLAUDE.md` 與 `infra/README.md`。
- 清除正式資料並收回權限：先把正式 bucket 的 `whatsnew/` 備份到 repo 外，經使用者同意後刪除；再從 `NaverProdDeployerPolicy` 移除 `whatsnew/` 權限，`naver-prod-deployer` 不再有例行用途，只用於匯入、帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血與其他緊急修復。
- 後端版號從 `1.7.1`（02 實際發布的版本；原定的 `1.7.0` 沒有發布）升為 `2.0.0`：依根目錄 `CLAUDE.md`，API 破壞性變更屬 major。
- 順序：2026-12-02 使用者決定與 01、02 同時開工。第一階段在從 `main` 開的獨立 worktree 先移除 Python 的 What's New、管理工具與範例資料；第二階段在 `01-manage-all-environments-with-cloudformation` 與 `02-launch-ai-parser-in-production` 都合併並封存後 rebase，再移除模板內容、改寫文件、合併並處理正式資料與權限。合併順序仍是 01 → 02 → 03。

## Capabilities

### New Capabilities

- `backend-api-routes`: 後端對外提供的 HTTP 路由範圍。本變更記錄 What's New 端點已退役：後端與 API 模板都沒有這條路由，也沒有任何身分能存取已退役的 `whatsnew/` 資料。

### Modified Capabilities

(none)

## Impact

- 受影響的程式碼：`apps/backend/src/routes/whats_new.py`（刪除）、`apps/backend/src/routes/__init__.py`、`apps/backend/src/job_store/whats_new.py`（刪除）、`apps/backend/src/job_store/__init__.py`、`apps/backend/tests/`（新增路由測試）、`apps/backend/pyproject.toml`。
- 受影響的工具與資料：`apps/backend/scripts/manage_whats_new.py`（刪除）、`apps/backend/mock/`（刪除）、`apps/backend/tests/api.http`。
- 受影響的模板與檢查：`infra/api-gateway.yaml`、`infra/photo-resources.yaml`、`infra/contract/shared` 的測試。
- 受影響的文件：`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/CLAUDE.md`、`infra/README.md`。
- 受影響的 API：`POST /api/whatsNew` 移除，改回 404。已安裝的 `mobile-v1.6.1` App 在 API 失敗時會改用 App 內建的繁體中文內容，不會出錯。
- 受影響的 AWS 資源：正式 HTTP API 少一條路由；Python 執行角色的受管政策少兩段 `whatsnew/` 權限；正式 bucket 的 `whatsnew/` 物件刪除；`NaverProdDeployerPolicy` 移除 `whatsnew/` 權限。
