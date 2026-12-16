## 1. 兩邊的比對測試與說明文件（不升版）

- [x] 1.1 依 spec「Service routes in the API template have handlers in the service route tables」，以及設計「模板的服務路由必須在對照表裡，對照表可以多」「模板的每條路由都要歸到四個已知匯入名稱之一」「Python 測試以逐行解析讀模板，不引入 YAML 套件」，新增 `apps/backend/tests/test_route_table_template.py` 的模板比對部分。檔案先匯入 `flow_wiring`，再匯入路由模組。交付的行為：
  - 純函式解析：輸入模板文字，輸出每條 `AWS::ApiGatewayV2::Route` 的邏輯名稱、`RouteKey` 與整合 `IntegrationUri` 匯入的名稱（`${Environment}-` 之後的部分）。以下情況拋錯並寫明要同步這個測試：
    - 讀不出 `RouteKey`。
    - `Target` 不是 `!Sub "integrations/${...}"`。
    - 整合沒有可辨識的匯入。
    - 匯入名稱不是 `PythonFunctionArn`、`GoFunctionArn`、`JobServiceFunctionArn`、`PackagerFunctionArn` 之一。
    - 路由或它的整合帶 `Condition`。
  - 以上每種情況各有一個以內嵌字串為輸入的失敗案例。另有「不是空轉」的檢查：從真實模板解析出至少一條路由，而且 `routes.jobs._ROUTES` 與 `routes.packages._ROUTES` 都不是空的。
  - 單向比對，兩個服務各一個子測試：匯入 `JobServiceFunctionArn` 的路由鍵都在 `routes.jobs._ROUTES` 裡，匯入 `PackagerFunctionArn` 的都在 `routes.packages._ROUTES` 裡。缺少時以正體中文列出服務與對照表缺少的路由鍵。
  - 測試上方加 `spectra-scenario` 標註，各自標在對應的測試上方：
    - `infrastructure-environments / Accept matching templates and route tables`
    - `infrastructure-environments / Accept matching templates and route tables / Route tables compared per service`
    - `infrastructure-environments / Accept a route table key that the template does not route yet`
    - `infrastructure-environments / Reject removing a route table key that the template still uses`

  不修改 `src/` 底下任何檔案。

  驗證：在 devcontainer 跑 Python 全套 unittest、`ruff check`、`ruff format --check`，全部通過。反向確認（改完即還原，確認 `git diff` 只剩這個 change 的檔案）：
  - 模板的 `GET /api/jobs/{job_id}` 暫時改成 `{jobId}`：任務服務的比對失敗。
  - `routes/packages.py` 的 `"POST /api/packages"` 暫時改成 `"POST /api/package"`：打包服務的比對失敗。
  - `routes/jobs.py` 的 `_ROUTES` 暫時多加一個鍵 `"GET /api/jobs/{job_id}/extra"`，處理函式沿用同一個：比對通過。

  驗證結果（2026-12-16）：devcontainer 的全套測試與反向確認結果，見 PR #162 的描述，以及 2.1 下的紀錄。
- [x] 1.2 [after: 1.1] 依 spec「Service routes in the API template have handlers in the service route tables」與設計「Python 測試從事件的 pathParameters 記錄處理函式讀取的參數名」，在同一個測試檔加入參數名比對。交付的行為：
  - 對 `routes.jobs._ROUTES` 與 `routes.packages._ROUTES` 的每一個鍵，各送一個 HTTP 事件。以 `install_backend_fakes` 取得的 `Backend.handle_event_at` 送進對應的入口：`Entry.JOB_SERVICE` 或 `Entry.PACKAGER`。
  - 事件的 `routeKey` 是那個鍵，`body` 為 `None`。`pathParameters` 是一個會記錄被讀取鍵的 dict 子類別，鍵與值都是路由鍵裡 `{...}` 的名稱。
  - 被讀取的鍵集合必須等於 `{...}` 的名稱集合；鍵沒有 `{...}` 時要是空集合。不一致時以正體中文列出路由鍵、鍵裡的名稱、處理函式讀取的名稱。
  - 每個路由鍵各一個子測試。
  - 不替換 `path_parameter`，也不直接呼叫私有的處理函式。
  - 測試上方加 `spectra-scenario: infrastructure-environments / Reject a handler that reads a different path parameter name`。

  驗證：
  - 在 devcontainer 跑 Python 全套 unittest、`ruff check`、`ruff format --check`，全部通過。
  - 反向確認（改完即還原）：`routes/jobs.py` 處理函式讀取的 `"job_id"` 暫時改成 `"id"`，只有這個參數名測試失敗，1.1 的比對仍通過。

  驗證結果（2026-12-16）：devcontainer 的全套測試與反向確認結果，見 PR #162 的描述，以及 2.1 下的紀錄。
- [x] 1.3 依 spec「Service routes in the API template have handlers in the service route tables」，以及設計「平台合約測試讀 Python 對照表的原始碼，寫法改了就失敗」「模板的每條路由都要歸到四個已知匯入名稱之一」，新增 `infra/contract/platform/route_tables_test.go`。交付的行為：
  - 純函式讀 Python 原始碼，輸入文字，輸出鍵清單或錯誤：
    - 從開頭是 `_ROUTES`、以 `{` 結尾的那一行讀到單獨一行 `}` 為止。
    - 區塊內每一行只能是空白、`#` 註解，或 `"<路由鍵>": <名稱>,`，行尾可接 `#` 註解。
    - 找不到區塊、沒有鍵，或有無法辨識的行時，失敗並寫明「對照表的寫法改了，要同步這個測試」。
  - 以內嵌字串為輸入的案例：找不到區塊、區塊沒有鍵、以常數當鍵都失敗；行尾註解可以接受。
  - 對 `apiGatewayStackTest`、`apiGatewayStackProd` 各以 `loadAPIGateway` 求值。每條路由依整合 `IntegrationUri` 匯入的名稱歸到 `pythonArnExport`、`goArnExport`、`jobServiceArnExport`、`packagerArnExport` 之一。讀不出來或匯入其他名稱時失敗，列出路由邏輯名稱與匯入名稱。
  - 匯入 `jobServiceArnExport` 的路由鍵都必須在 `apps/backend/src/routes/jobs.py` 的鍵裡，`packagerArnExport` 的都必須在 `apps/backend/src/routes/packages.py` 的鍵裡。缺少時列出環境、服務與對照表缺少的路由鍵。
  - 兩支 Python 檔的路徑常數加在 `infra/contract/platform/paths.go`，以 `contract.RepoPath` 讀取。每個常數、每個識別字各自一則正體中文註解。`paths.go` 開頭的註解改成同時涵蓋模板與 Python 路由檔。
  - `infra/contract/platform/doc.go` 的套件說明補上這個測試：它讀 Python 原始碼的對照表，是「解析後的結構斷言、不比對原始文字排版」之外的另一個例外。也寫明兩個 CI 的觸發路徑不變、只改 Python 的 PR 由 Backend CI 的 Python 測試把關。
  - 測試上方加 `spectra-scenario` 標註：
    - `infrastructure-environments / Reject a template route that the service route table does not handle`
    - `infrastructure-environments / Reject a template route that imports an unknown function export`
    - `infrastructure-environments / Accept matching templates and route tables / Route tables compared per service`

  驗證：在 devcontainer 跑 `infra/contract` 的 `go test -race -count=1 ./...`、`gofmt -l .`（沒有輸出）、`go vet ./...`，全部通過。反向確認（改完即還原）：
  - 模板的 `{job_id}` 暫時改成 `{jobId}`：在兩個環境都失敗。
  - `routes/packages.py` 的 `"POST /api/packages"` 暫時改名：失敗。
  - `routes/jobs.py` 的 `_ROUTES` 暫時多加一個鍵：通過。

  驗證結果（2026-12-16）：devcontainer 的全套測試與反向確認結果，見 PR #162 的描述，以及 2.1 下的紀錄。
- [x] 1.4 [after: 1.2, 1.3] 依設計 Implementation Contract 的範圍更新說明文件，讓新增路由的人知道路由名稱怎麼比對、順序為什麼是先後端：
  - `apps/backend/CLAUDE.md`
    - 「新增路由方式」服務路由的第 2 步補上：模板中接到任務服務或打包服務的路由都要在對照表裡，處理函式讀取的路徑參數名要和路由鍵一致，由 `tests/test_route_table_template.py`（Backend CI）與 `infra/contract/platform/route_tables_test.go`（Platform CI、Infra CI）檢查。所以先合併後端、再合併平台；順序反過來，平台 PR 會失敗。
    - 「測試」清單新增 `tests/test_route_table_template.py` 一項。
  - `infra/README.md`
    - 「API 路由一覽」補一句同樣的比對說明。
    - 「新增 Python 路由的做法」補上：平台 PR 先合併會被合約測試擋下，移除路由時先合併平台。
    - 「一致性檢查（`infra/contract`）」表格的 `infra/contract/platform` 列補上這個檢查，並寫明兩個 CI 的觸發路徑不變。

  驗證：
  - 內容審閱：兩份文件提到的檔名、測試名與規則（單向比對、四個匯入名稱）和 1.1–1.3 的實作一致。
  - 以 grep 確認兩份文件的 `\u` 跳脫數量與修改前相同。

## 2. 合併與 roadmap

- [x] 2.1 [after: 1.4] 依設計「兩邊各放一個比對測試，不改 CI 觸發路徑」與「只改測試與說明文件，不升版」，開 PR、以 `/code-review high` 審查並處理影響部署或維運的問題後合併（squash，標題帶 `(#N)`）。不升任何版號。

  合併前驗證：
  - `git diff main -- .github/workflows` 沒有輸出。
  - `infra/contract/workflows` 既有的觸發路徑看守照常通過：`TestPlatformChangesDoNotReachPythonReleaseLine`、`TestPlatformCITriggerPaths`。

  在本任務下記錄：
  - PR 編號與合併 commit。
  - 合併 commit 上 Backend CI、Platform CI、Infra CI、Backend Go CI 的 run 都成功。
  - Backend CD、Platform CD、Backend Go CD 都略過部署，沒有 warning 等級的提示。

  結果（2026-12-16）：
  - PR #162 以 squash 合併，合併 commit 是 `ab44448`。
  - 合併前驗證：
    - `git diff origin/main...origin/test/match-route-tables-with-template -- .github/workflows` 沒有輸出。
    - devcontainer 內 `infra/contract` 的 `go test -race -count=1 ./...` 通過，其中 workflows 套件含兩個觸發路徑看守。
  - 審查：
    - `/code-review high` 找到兩個問題，已在 `079dc03` 修正：`Type` 加引號的路由被略過、兩邊解析器接受的寫法不同。
    - LKAIKit 第一輪指出同一個略過問題與四個可選優化，已一併修正，並回覆、解決審查對話。
    - LKAIKit 第二輪是「沒有擋合併的問題」，提了三個可選優化：
      - 兩項看守補強記到 #81：`re.ASCII`、Go 端對應的失敗案例。
      - design 那句和實作不符的描述，在封存時修正。
  - 合併 commit 上的 CI run 都成功：Backend CI 49687799243、Platform CI 49687799158、Infra CI 49687799136、Backend Go CI 49687799105。
  - 三條 CD 都略過部署與發版，每個 job 的註記都只有 notice，沒有 warning：Backend CD 49687951089、Platform CD 49687869810、Backend Go CD 49688033932。
    - Backend CD 的 notice 列出 `apps/backend` 有 2 個 commit 的變更（#161、#162），內容是測試與 `CLAUDE.md`，不是部署內容。
- [x] 2.2 [after: 2.1] 依 roadmap 的做法更新 issue 樹，寫入後重新讀取確認內容與準備的一致，並記錄在本任務下：
  - #158：「範圍」開頭改成「已完成」摘要，寫明實作和原文不同的兩點與理由。
    - 不改觸發路徑：依既有看守與決策「介面檢查放在兩邊的測試」。
    - 單向比對、不是集合相等：配合先後端、後平台的上線順序。
    - 原本的清單勾選後關閉 #158。
  - #75：步驟 B 的前置 #158 標上完成日期。
  - #68：「時機」補上 #158 已完成。
  - #69：補一段說明。
    - 收斂路由寫法時，兩個比對測試（`tests/test_route_table_template.py`、`infra/contract/platform/route_tables_test.go`）要在同一個 PR 一起改，並提供公開的對照表或列舉函式，取代讀私有的 `_ROUTES`。
    - `POST /api/photos` 改接任務服務時，它會自動進到任務服務那一組比對，所以要先在後端加鍵。

  結果（2026-12-16）：
  - 寫入四個 issue 之前，先確認它們的內文和讀取時相同。寫入後重新讀取，內容和準備的一致，差別只有 GitHub 去掉了結尾的空行。
  - #158：內文開頭加上「已完成」段落，內容包括：
    - 兩個測試的摘要。
    - 和原本範圍不同的兩點與理由。
    - 延後到 #81 的兩項。

    原本兩個勾選項已勾選，第二項加上刪除線並註明「不做」。最後留言並關閉（completed）。
  - #75：步驟 B 的前置改成「#158（2026-12-16 完成）」。
  - #68：「時機」補上 #158 已於 2026-12-16 完成。
  - #69：新增「#158 留給這一步的事項」段落，在「時機」之前，內容包括：
    - 兩個比對測試要在同一個 PR 一起改，並建議提供公開的對照表或列舉函式。
    - `POST /api/photos` 改接任務服務時，要先在 `routes.jobs._ROUTES` 加鍵並合併後端。
    - `PythonFunctionArn` 從模板消失後，可以從已知匯入名稱清單拿掉。
  - 另外在 #81 留言，記錄 LKAIKit 延後的兩項看守補強：`re.ASCII`、Go 端對應的失敗案例。
