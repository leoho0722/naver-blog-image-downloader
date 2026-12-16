## Context

#67（change `add-job-and-package-routes`，已封存）讓任務服務與打包服務直接回應 API Gateway 的三條資源路由。依據是 #67 的決策「入口以 requestContext.http 分辨 HTTP 事件，路由以 routeKey 比對」：

- 服務以事件的 `routeKey` 查路由模組裡的 `_ROUTES` 對照表。`apps/backend/src/routes/jobs.py` 有一筆，`apps/backend/src/routes/packages.py` 有兩筆。
- 識別碼以 `router.path_parameter(event, "<名稱>")` 從 `pathParameters` 取出。`router.path_parameter` 只確認 `pathParameters` 是 dict，再用 `.get(name)` 取值。

同一份 design 的 Non-Goals 把「模板的 `RouteKey`、路徑參數名與 Python 路由對照表的比對測試」留給 #158，並要求在 #68 之前完成。

現在三處各寫一份同樣的字串：
- `infra/platform/api-gateway.yaml` 的 `RouteKey`（`JobStatusRoute`、`PackageCreateRoute`、`PackageStatusRoute`）。
- `infra/contract/platform/api_gateway_test.go` 的預期值，由 Platform CI 與 Infra CI 執行。
- 兩支 Python 路由模組的 `_ROUTES` 鍵與處理函式讀取的參數名；`apps/backend/tests/test_resource_routes.py` 以手寫的 `route_key` 與 `path_parameters` 組事件測試。

兩個 CI 都不監聽對方的檔案，而且有看守確保這一點：
- Backend CI 不被平台檔案觸發：`infra/contract/workflows` 的 `TestPlatformChangesDoNotReachPythonReleaseLine` 與 `backendCIExcludedPaths`，對應 `delivery-pipelines` 的情境「Leave the Python release line untouched by API Gateway changes」。
- Platform CI 不被 Python 後端觸發：`TestPlatformCITriggerPaths` 逐一檢查 `platformCIExcludedSamples`（含 `apps/backend/pyproject.toml`）。

結果是：只改一邊的 PR，兩邊的 CI 都會通過；部署後那條路由的請求一律回 404「未知的路徑」，只有 `http_route_unknown` 紀錄看得到。Go 那邊同樣的耦合已經有逐字比對（`apps/backend-go/infra_contract_test.go` 讀 API Gateway 模板，Backend Go CI 監聽這份模板）。

新增或移除服務路由的既有程序：
- 新增：分兩個 PR，先後端、後平台（`apps/backend/CLAUDE.md`「新增路由方式」與「部署」、`infra/README.md` 的「新增 Python 路由的做法」與發版檢查清單）。#67 就是這樣上線的：#159（`b92ac1c`）只改後端，當時模板只有 `POST /api/photos` 與 `POST /api/photos/agent`，兩個 `_ROUTES` 已經有三個鍵；#160（`b856e21`）才加模板。
- 移除：順序相反，先平台、後後端。

#158 原本寫的做法是「一邊讀另一邊，並把被讀的檔案加進那一邊 CI 的觸發路徑」，也要求兩邊的集合相等。照上面的看守與上線程序，這兩點都要調整，見下面的決策。

## Goals / Non-Goals

**Goals:**

- 只改模板、讓接到任務服務或打包服務的某條路由在對照表裡找不到時，Platform CI 與 Infra CI 失敗。包括改名、改路徑參數名，以及在後端之前先加路由。
- 只改 Python、移除或改名模板仍在使用的對照表鍵時，Backend CI 失敗。
- 處理函式從 `pathParameters` 讀取的鍵和路由鍵的 `{...}` 不一致時，Backend CI 失敗。
- 依文件順序上線不會被擋：後端先加對照表鍵、平台先拿掉路由。
- 模板出現接到未知函式的路由，或某條路由的寫法讀不出來時失敗，不靜默略過。
- 失敗訊息以正體中文指出環境（Go 端）、服務、路由鍵與缺少的一方。
- 兩個 CI 的觸發路徑與既有看守完全不變。

**Non-Goals:**

- 照片函式的 `POST /api/photos`：它用 `rawPath` 與 `@route` 比對，不用 `routeKey`。#69 若把它改接任務服務，模板的整合會改匯入 `JobServiceFunctionArn`，它會自動進到任務服務那一組比對。
- Go 的 AI 路由：已由 `apps/backend-go/infra_contract_test.go` 比對，Backend Go CI 監聽模板。
- 修改 Python 原始碼，例如把 `_ROUTES` 公開或把路由鍵抽成常數：會變成部署內容、需要升版。等 #69 收斂路由寫法時一併處理。
- 修改任何 CI 的觸發路徑，或放寬 `TestPlatformChangesDoNotReachPythonReleaseLine`、`TestPlatformCITriggerPaths` 的看守。
- 把兩支路由模組加進 `platformCIExcludedSamples`：屬於看守加強，留給 #81。
- 在 Python 引入 YAML 解析套件：會改 `pyproject.toml` 與 `uv.lock`，兩者都是映像來源，需要升版。
- 找出對照表裡沒有任何模板路由使用的鍵：單向規則刻意允許，見下面的決策。

## Decisions

### 兩邊各放一個比對測試，不改 CI 觸發路徑

兩個測試都比對同一組規則：Python 測試（Backend CI）讀模板，平台合約測試（Platform CI、Infra CI）讀 Python 對照表的原始碼。每一邊有變更時，自己的 CI 本來就會執行，再讀另一邊的檔案比對，所以兩邊都擋得住，而且不必監聽對方的檔案。

- 理由：沿用 `move-photo-bucket-to-storage-stack` 的決策「介面檢查放在兩邊的測試，後端 CI 不監聽 photo-storage 模板」。那次的理由在這裡同樣成立：
  - 讓後端 CI 監聽平台檔案，會打破 `TestPlatformChangesDoNotReachPythonReleaseLine`，只改平台的 PR 會多跑後端 CI；後端版號剛好還沒有 tag 時，甚至會觸發後端的正式部署。
  - 反過來讓 Platform CI 監聽 Python，也會違反 `platformCIExcludedSamples`。
- 考慮過的替代方案：
  - #158 原寫的「單邊測試加觸發路徑」：違反上面兩條看守與 `delivery-pipelines` 的情境，不採用。
  - 共用一份中立的路由清單檔（例如放在 `contracts/` 底下），兩邊都讀它：不改觸發路徑時，只改 Python 與清單的 PR 不會跑到模板那一側的比對，等於沒擋住；要擋住就得比照 `contracts/job/**` 把清單路徑加進兩邊的觸發路徑。另外，Python 程式要在執行時讀它才有意義，那會改到部署內容。#68 讓 Web 也寫一份路由字串、出現第三個使用者時再評估。
  - 由其中一邊擁有一份對照檔（例如 Python 測試產生、Go 改讀）：只是把「解析另一種語言」換成「多一份受看守的檔案」，三條很少變動的路由現在不值得。觸發重新評估的條件：第一條帶 Condition 的服務路由出現，或解析器第一次誤擋。
- 代價：規則寫在兩種語言的兩個測試裡，一邊改寫法時，另一邊要到下一次 CI 才會失敗（見 Risks）。

### 模板的服務路由必須在對照表裡，對照表可以多

比對是單向的：模板中整合匯入 `<環境>-JobServiceFunctionArn` 的每個 `RouteKey`，都必須是 `routes.jobs._ROUTES` 的鍵；匯入 `<環境>-PackagerFunctionArn` 的，都必須是 `routes.packages._ROUTES` 的鍵。對照表多出模板沒有的鍵不算錯。參數名規則仍檢查對照表的每一個鍵。

- 理由：新增路由的既有程序是先後端、後平台，移除時順序相反。集合相等的規則會擋下兩種程序的第一個 PR：#159 就會因為「只在對照表出現」而失敗，#69 把 `POST /api/photos` 改接任務服務時也會在第一步被擋。單向規則放行的剛好只有這兩種順序；順序反過來（模板先加路由）會被平台合約測試擋下，等於把上線順序也交給 CI 檢查。
- 參數名規則要涵蓋對照表的每一個鍵，不只模板在用的。這樣後端先加的路由在後端 PR 就檢查到參數名；之後的平台 PR 不會跑 Backend CI，到那時才檢查就太晚了。
- 考慮過的替代方案：維持集合相等，並在文件寫明新增或移除路由要「同一個 PR 兩邊一起改並同時 bump 兩個版號」。`infra/README.md` 說這時兩條 CD 同時執行、不保證順序，只限順序錯了也不會出事的變更，不適用於線上路由，所以不採用。
- 代價：對照表留下沒有路由使用的鍵時不會被發現。這在執行時無害，API Gateway 不會送那個 `routeKey` 進來。

### 模板的每條路由都要歸到四個已知匯入名稱之一

兩邊的測試都先把模板的每一個 `AWS::ApiGatewayV2::Route` 歸類。每條路由都必須讀得出 `RouteKey`、`Target` 指向的整合，以及那個整合的 `IntegrationUri` 匯入的名稱（`<環境>-` 之後的部分），而且名稱必須是下列四個之一：

| 匯入名稱 | 處理方式 | 原因 |
| --- | --- | --- |
| `JobServiceFunctionArn` | 和 `routes.jobs._ROUTES` 比對 | 任務服務以 `routeKey` 分派 |
| `PackagerFunctionArn` | 和 `routes.packages._ROUTES` 比對 | 打包服務以 `routeKey` 分派 |
| `PythonFunctionArn` | 不比對 | 照片函式以 `rawPath` 與 `@route` 比對，不用 `routeKey` |
| `GoFunctionArn` | 不比對 | 由 `apps/backend-go/infra_contract_test.go` 比對，Backend Go CI 監聽模板 |

讀不出來，或出現第五個名稱，測試就失敗，並寫明要決定新的函式要不要納入比對。

- 理由：如果只挑出「接到兩個服務的路由」，整合讀不出來時，根本無法判斷它屬不屬於這兩個服務，實作的人只能選「全部失敗」或「略過」。明列四個名稱，讀不出來就失敗，範圍才明確。之後新增以 `routeKey` 分派的函式時，測試會要求做出決定。

### Python 測試以逐行解析讀模板，不引入 YAML 套件

`apps/backend/tests/test_route_table_template.py` 從 repo 根目錄讀 `infra/platform/api-gateway.yaml`。路徑以 `Path(__file__).resolve().parents[3]` 組成，寫法比照 `flow_wiring.SHARED_JOB_CASES_PATH`。

解析寫成純函式，比照 `apps/backend-go/infra_contract_test.go` 的「縮排逐行解析，只抽出要比對的值」：輸入模板文字，輸出路由清單（邏輯名稱、`RouteKey`、匯入名稱），或拋出說明哪裡讀不出來的錯誤。

- 在 `Resources:` 底下，以區塊內最淺的縮排當作資源名稱的縮排，切出每個資源（不固定是兩格）。`Type` 與 `RouteKey` 讀值前去掉外層的單引號或雙引號；`Target` 與匯入名稱以正規表示式比對，接受前後同一種的單引號或雙引號，沒有引號的 `!Sub` 字串照樣失敗。這些寫法 Go 端以 yaml.v3 解析時都接受。
- 路由取 `Type: AWS::ApiGatewayV2::Route`、`RouteKey` 與 `Target`，`Target` 必須是 `!Sub "integrations/${<整合名稱>}"`。
- 整合取 `IntegrationUri` 底下 `Fn::ImportValue: !Sub "${Environment}-<匯出名稱>"` 的匯出名稱。呼叫權限的 `FunctionName` 也有 `Fn::ImportValue`，但只看整合的 `IntegrationUri`。
- 路由或它的整合帶 `Condition` 時失敗：逐行解析不求值條件，不能判斷哪個環境有這條路由。Go 端會依環境求值，不受這條限制。

這個解析函式另有一組以內嵌字串為輸入的失敗案例：路由帶 `Condition`、`Target` 不是 `!Sub "integrations/${...}"`、整合沒有可辨識的匯入、未知的匯出名稱。另外有「不是空轉」的檢查：從真實模板至少解析出一條路由，每個服務的 `_ROUTES` 都不是空的，而且每個要比對的服務在模板裡都至少有一條路由（Go 端也在兩個環境各檢查一次）；某個服務的路由真的全部移除時，要一併更新兩邊的服務清單。

兩邊的解析器接受的寫法要一致，否則一邊的 PR 通過後，另一條發版線要到下一個 PR 才失敗。所以 Python 測試另外用 Go 端 `readRouteTableKeys` 的同一套逐行規則讀 `routes/jobs.py` 與 `routes/packages.py` 的 `_ROUTES` 原始碼（`read_route_table_keys`，有多行項目、值不是單純名稱、以常數當鍵、`}` 有縮排的固定字串失敗案例），讀到的鍵要和執行時的 `_ROUTES` 依序相同。模板這一邊，Python 解析器讀 `Type`、`RouteKey` 時去掉外層引號，`Target` 與匯入名稱接受單引號或雙引號，和 Go 端以 yaml.v3 解析時一致。沒有引號的 `!Sub` 字串是例外：Go 端讀得出同樣的值而接受，Python 端失敗，屬於 Risks 第一項「一邊改寫法時，另一邊的 CI 要到下一次才失敗」的情況；路由或整合帶 `Condition` 時，Go 端由既有的 `TestAPIGatewayResourceSet` 擋下。

測試檔要先匯入 `flow_wiring`，再匯入 `routes.*` 與其他後端模組：`flow_wiring` 規定後端模組都在它替換 `boto3.client` 的那一段之後載入，避免建立真的 S3 client。

- 理由：後端沒有 YAML 套件，加套件要改 `pyproject.toml` 與 `uv.lock`，兩者都是映像來源，需要升版；而要比對的只有三個欄位。這幾個結構已由 Platform CI 固定：路由沒有 Condition、`Target` 指向整合、`IntegrationUri` 是 `Fn::ImportValue` 加 `!Sub`。所以只改模板的 PR 改不動它們，剩下的風險只有純文字排版。
- 考慮過的替代方案：
  - 用 `json` 讀 cfn-lint 轉出的 JSON：CI 的單元測試 job 沒有 cfn-lint。
  - 用正規表示式掃整份檔案：無法把路由、整合與匯出名稱對應起來。
- 失敗案例寫成固定字串的好處：反向確認不必暫時改 `src/` 與模板這些部署內容，每次 CI 都會跑到。

### Python 測試從事件的 pathParameters 記錄處理函式讀取的參數名

對每個服務 `_ROUTES` 的每一個鍵，送一個 API Gateway HTTP 事件進該服務的公開入口，以 `flow_wiring` 的 `Backend.handle_event_at(Entry.JOB_SERVICE 或 Entry.PACKAGER, event)` 搭配 `install_backend_fakes` 的替身（記憶體 S3、Lambda）。事件的內容如下：
- `routeKey` 是那個鍵。
- `pathParameters` 是一個會記錄被讀取鍵的 dict 子類別，鍵與值都是鍵裡 `{...}` 的名稱。
- `body` 為 `None`。

處理完成後，被讀取的鍵集合必須等於 `{...}` 的名稱集合；鍵沒有 `{...}` 時，集合必須是空的。不替換 `path_parameter`，也不直接呼叫私有的處理函式。

- 理由：`router.path_parameter` 只做 `isinstance(parameters, dict)` 與 `.get(name)`，dict 子類別可用。從事件邊界觀察，不依賴處理函式的匯入寫法（`from router import path_parameter` 或 `router.path_parameter(...)`），也不依賴處理函式的名稱；#69 重構時仍可沿用。值帶了參數名，處理函式會照常往下執行，由替身回應（例如任務不存在回 404），不碰真的 AWS。
- 考慮過的替代方案：
  - 替換各模組的 `path_parameter` 並直接呼叫處理函式：依賴匯入寫法，換成 `router.path_parameter(...)` 時替換會出錯。
  - 用 `ast` 掃原始碼找 `path_parameter` 呼叫：處理函式之間的對應要再解析一次。
- 仍然直接讀私有的 `_ROUTES` 取得鍵清單：公開它要改 `src/`，那是部署內容。

### 平台合約測試讀 Python 對照表的原始碼，寫法改了就失敗

`infra/contract/platform/route_tables_test.go` 以根套件的 `contract.RepoPath` 讀兩支 Python 檔，路徑常數放在 `infra/contract/platform/paths.go`。

讀檔寫成純函式，輸入 Python 原始碼文字，輸出鍵清單或錯誤：
- 找到開頭是 `_ROUTES` 而且以 `{` 結尾的那一行，往下讀到單獨一行 `}` 為止。
- 區塊內每一行必須是下列三種之一：空白、`#` 開頭的註解，或 `"<路由鍵>": <名稱>,`（行尾可以接 `#` 註解）。
- 找不到區塊、區塊裡沒有任何鍵，或有一行不是上述三種，就失敗並寫明「對照表的寫法改了，要同步這個測試」。
- 另有一組以內嵌字串為輸入的案例：找不到區塊、區塊沒有鍵、以常數當鍵都失敗；行尾註解要能接受。

和模板比對時，沿用 `api_gateway_test.go` 既有的 `loadAPIGateway`，對 `apiGatewayStackTest`、`apiGatewayStackProd` 各求值一次：
- 每條路由依上一個決策的規則歸到四個匯入名稱之一。
- 匯入 `JobServiceFunctionArn` 的路由，其 `RouteKey` 都必須在 `apps/backend/src/routes/jobs.py` 的鍵裡。
- 匯入 `PackagerFunctionArn` 的路由，其 `RouteKey` 都必須在 `apps/backend/src/routes/packages.py` 的鍵裡。

`infra/contract/platform/doc.go` 目前寫這個套件「不比對原始文字排版」，唯一的例外是 `exports_test.go`。這個測試是 `infra/contract` 第一個讀應用程式原始碼的測試，所以 `doc.go` 的說明要一起改寫。`paths.go` 開頭的註解（模板檔案路徑）保留原樣，Python 路由檔的兩個路徑常數另外放一個 const 區塊，並附上自己的說明。

- 理由：模板那一邊由 Go 求值，條件與環境都處理得到；Python 那一邊只需要鍵。處理函式讀取的參數名由 Python 測試負責，兩邊合起來涵蓋整條規則。
- `infra/contract` 已經在讀模組外的模板與 workflow，CI 一律加 `-count=1`（見 `infra/README.md`「一致性檢查」），新測試照樣適用。

### 只改測試與說明文件，不升版

沿用 `01-cover-python-backend-flows` 的決策「只改測試，不升版」：部署的映像不含測試；`infra/contract` 也不是平台發版線的部署內容（Platform CD 的部署內容是 `infra/platform` 與兩個正式參數檔）。

合併後會執行 Backend CI、Platform CI、Infra CI 與 Backend Go CI（Backend Go CI 監聽 `infra/contract/**`，但只跑 `. ./aiparser`，不會執行 `./platform` 的新測試）。Backend CD、Platform CD 與 Backend Go CD 都會因版號已發布而略過。

## Implementation Contract

**行為**

- Backend CI 的 Python 單元測試新增 `apps/backend/tests/test_route_table_template.py`：
  - 模板路由的歸類與單向比對：兩個服務各一個子測試，以服務名稱標示。
  - 解析函式的固定字串失敗案例，以及「不是空轉」檢查。
  - 路徑參數名的比對：每個對照表鍵各一個子測試，以路由鍵標示。
- Platform CI（`. ./platform`）與 Infra CI（`./...`）執行的 `infra/contract` 新增 `infra/contract/platform/route_tables_test.go`：
  - 兩個環境 × 兩個服務的單向比對。
  - 未知匯入名稱的檢查。
  - Python 對照表讀取函式的固定字串案例。
- 目前的模板與程式都通過。

**失敗訊息**（正體中文，列出具體的值）

- 模板的路由不在對照表裡：寫明環境（Go 端）、服務，以及對照表缺少的路由鍵。
- 未知匯入名稱：寫明路由的邏輯名稱與匯入名稱，並說要決定新函式要不要納入比對。
- 參數名不一致：寫明路由鍵、鍵裡的名稱、處理函式讀取的名稱。
- 解析不到：寫明哪個檔案、哪一種寫法讀不出來，並說要同步這個測試。

**介面**

- Python 測試：
  - 讀 `routes.jobs._ROUTES` 與 `routes.packages._ROUTES` 的鍵。
  - 參數名以 `flow_wiring.install_backend_fakes` 與 `Backend.handle_event_at` 經公開入口觀察。
  - 不替換 `path_parameter`，不修改 `src/` 底下任何檔案。
- Go 測試：
  - 放在 `platform` 套件，沿用 `loadAPIGateway`、`apiGatewayStackTest`、`apiGatewayStackProd`、四個匯入名稱常數（`pythonArnExport`、`goArnExport`、`jobServiceArnExport`、`packagerArnExport`）與根套件的 `RepoPath`。
  - 兩支 Python 檔的路徑常數放在 `paths.go`，每個常數各自一則註解。

**驗收**

- 在 devcontainer 執行以下檢查，全部通過：
  - Python 全套 unittest、`ruff check`、`ruff format --check`。
  - `infra/contract` 的 `go test -race -count=1 ./...`、`gofmt -l`、`go vet ./...`。
- 反向確認（改完即還原，不提交）：
  - 把模板的 `GET /api/jobs/{job_id}` 暫時改成 `{jobId}`：Go 的比對失敗（兩個環境），Python 的比對也失敗。
  - 在 `routes/jobs.py` 的 `_ROUTES` 暫時多加一個鍵（處理函式沿用同一個，鍵的 `{...}` 也是 `job_id`）：兩邊的比對都通過。
  - 把 `routes/packages.py` 的 `"POST /api/packages"` 暫時改成 `"POST /api/package"`：兩邊的比對都失敗。
  - 把 `routes/jobs.py` 處理函式讀取的 `"job_id"` 暫時改成 `"id"`：只有 Python 的參數名測試失敗。
- 合併前：
  - `git diff main -- .github/workflows` 沒有輸出。
  - `infra/contract/workflows` 既有的觸發路徑看守全部照常通過。

**範圍**

- 範圍內：
  - 兩個新測試檔。
  - `infra/contract/platform/paths.go`（新路徑常數與開頭註解）。
  - `infra/contract/platform/doc.go`（套件說明）。
  - `apps/backend/CLAUDE.md`：「新增路由方式」服務路由第 2 步，以及「測試」清單。
  - `infra/README.md`：「API 路由一覽」、「一致性檢查（`infra/contract`）」表格的 `infra/contract/platform` 列，以及「新增 Python 路由的做法」。
- 範圍外：
  - `src/`、模板、參數檔、workflow、版號檔。
  - `POST /api/photos` 與 Go 的路由。
  - `platformCIExcludedSamples` 的看守加強（#81）。

## Risks / Trade-offs

- [逐行解析只認得目前的寫法，一邊改寫法時自己的 CI 會過，另一邊要到下一次 CI 才失敗] → Backend CD、Platform CD 都接在成功的 CI 之後，所以會擋住另一條發版線的下一次部署，直到測試修好。已排定的觸發點是 #69：路由收斂時 `_ROUTES` 的寫法或位置可能改變。#69 要在同一個 PR 一起改 `route_tables_test.go`；改到它會觸發 Platform CI 與 Infra CI，可以在同一個 PR 驗證。
- [解析器某個分支寫成略過，比對就靜默失效] → 讀不出來一律失敗；另有「不是空轉」的檢查，每個服務在模板裡都至少要有一條路由。固定字串案例的範圍：
  - Python 端每個失敗分支都有，每次 CI 都會跑。
  - Go 端只有讀 `_ROUTES` 的 `readRouteTableKeys` 有。模板歸類與比對的失敗分支（`readRouteImport` 的錯誤、未知匯入名稱、缺路由鍵、比對空轉），只在 PR #162 以手動反向確認過。
  - 把這些分支抽成純函式、補上固定字串案例，記在 #81。
- [參數名的觀察方式會誤擋兩種處理函式] → 這兩種情況都是誤擋，不是漏放：
  - 先驗證請求內容再讀路徑參數的處理函式：`body` 為 `None` 時先回 400，被讀取的集合會少。
  - 會驗證路徑參數值格式的處理函式：以參數名當值可能不合格而提前回 400，之後的參數就讀不到。
  遇到時改成依路由提供合格的請求內容與參數值。
- [單向規則不會發現對照表裡沒有路由使用的鍵] → 執行時無害，API Gateway 只會送模板設定的 `routeKey`；#69 收斂路由時一併檢視。
- [私有名稱 `_ROUTES` 被兩種語言的測試以字串依賴] → 兩個測試找不到時都會以明確訊息失敗；#69 收斂路由寫法時，提供公開的對照表或列舉函式，兩個比對測試一起改（寫進 #69）。
- [main 的分支保護沒有列任何必須通過的狀態檢查] → CI 失敗本身不會擋合併，實際防線是合併前檢查 CI，以及 CD 只接在成功的 CI 之後。這是全專案現行的模式，不在這個 change 的範圍。
