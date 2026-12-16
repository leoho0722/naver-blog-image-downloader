## Why

#67 讓任務服務與打包服務依 API Gateway 事件的 `routeKey`（例如 `GET /api/jobs/{job_id}`）分派請求，並從 `pathParameters` 取得識別碼。同一個路由字串寫在兩個地方：`infra/platform/api-gateway.yaml` 的 `RouteKey`，以及 Python 路由模組（`apps/backend/src/routes/jobs.py`、`apps/backend/src/routes/packages.py`）的 `_ROUTES` 對照表；路徑參數名也要等於處理函式讀取的 `pathParameters` 鍵。現在兩邊的測試各自手寫字串，Backend CI 不讀模板、Platform CI 不讀 Python，只改其中一邊的 PR 兩邊 CI 都會通過，部署後那條路由的每個請求都回 404「未知的路徑」。4xx 不進錯誤監控，只有 `http_route_unknown` 紀錄看得到。#68 讓 Web 改用新路由之後，這種不一致就會直接影響使用者，所以要在 #68 之前補上比對（#158）。

## What Changes

- 新增 Python 測試（Backend CI 執行，擋只改 Python 的 PR）：
  - 讀 `infra/platform/api-gateway.yaml`，模板中接到任務服務（匯入 `<環境>-JobServiceFunctionArn`）的每個 `RouteKey` 都必須是 `routes.jobs` 的 `_ROUTES` 鍵，接到打包服務（`<環境>-PackagerFunctionArn`）的都必須是 `routes.packages` 的鍵；對照表多出的鍵允許。
  - 確認對照表每個鍵的處理函式從 `pathParameters` 讀取的鍵，剛好就是路由鍵裡 `{...}` 的名稱。
- 新增平台合約測試（`infra/contract/platform`，Platform CI 與 Infra CI 執行，擋只改模板的 PR）：讀兩支 Python 路由模組的原始碼取出 `_ROUTES` 的鍵，兩個環境各確認一次模板接到兩個服務的路由都在對照表裡。
- 兩個測試都要求模板的每條路由歸到四個已知匯入名稱之一（另外兩個 `PythonFunctionArn`、`GoFunctionArn` 不比對），讀不出來或出現未知名稱就失敗。
- 比對是單向的，所以既有的上線順序照常可用：新增路由先後端、後平台，移除路由先平台、後後端。
- 兩個 CI 的觸發路徑都不改：每一邊的 CI 在自己那一邊有變更時執行，讀取另一邊的檔案做比對。這和 #158 原文寫的「把被讀的檔案加進觸發路徑」不同，理由見 design。
- 更新說明：`apps/backend/CLAUDE.md`、`infra/README.md`、`infra/contract/platform` 的套件說明。
- 不升版：只改測試與說明，都不在任何發版線的部署內容裡。

## Non-Goals (optional)

（見 design.md）

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `infrastructure-environments`: 新增需求「Service routes in the API template have handlers in the service route tables」：模板中接到任務服務與打包服務的路由都必須在 Python 對照表裡、處理函式讀取的路徑參數名必須和路由鍵一致、模板的每條路由都必須接到已知的函式，只改其中一邊而違反規則的 PR 會被 CI 擋下。

## Impact

- 新增測試：`apps/backend/tests/test_route_table_template.py`、`infra/contract/platform/route_tables_test.go`
- 修改：`infra/contract/platform/paths.go`（Python 路由檔的路徑常數）、`infra/contract/platform/doc.go`（套件說明）
- 說明文件：`apps/backend/CLAUDE.md`、`infra/README.md`
- 不改：`apps/backend/src/` 底下的程式、`infra/platform/api-gateway.yaml`、參數檔、`.github/workflows/` 的觸發路徑、任何版號檔
- CI：合併後 Backend CI、Platform CI、Infra CI、Backend Go CI（監聽 `infra/contract/**`，只跑 `. ./aiparser`）會執行；Backend CD、Platform CD、Backend Go CD 依版號已發布而略過
