# Backend 開發指引

> 共用規範（註解、版號、Spectra、Dev Container）見根目錄 [AGENTS.md](../../AGENTS.md)。
> API 的請求、回應碼、訊息、環境變數與函式設定見 [README.md](README.md)；部署程序、上線順序、回復的下限與日常觀察見 [infra/README.md](../../infra/README.md)。行為的規格以 `openspec/specs/` 為準（`photo-jobs`、`backend-job-service`、`backend-photo-extraction`、`backend-image-packaging`、`backend-api-routes`）。各模組的規則寫在自己的模組說明（docstring），改程式前先讀那裡。

## 三支函式

同一個容器映像部署成三支 Lambda 函式，定義在 `infra/photo-resources.yaml`，各有自己的執行角色、日誌群組與 `/tmp`：

| 函式 | 入口 | 職責 |
| --- | --- | --- |
| 照片函式 | `app.lambda_handler`（映像預設的 `CMD`） | 只執行一般任務的擷取 worker（Playwright）；其他類型的 worker 事件印 `worker_event_ignored`，不是 worker 的事件印 `event_ignored`，都忽略。沒有 S3 權限 |
| 任務服務 `<stack 名稱>-python-jobs` | `job_service_app.lambda_handler` | **唯一讀寫 S3 `jobs/` 的函式**。回應 `POST /api/photos`、`GET /api/jobs/{job_id}`，以及其他函式經 Lambda Invoke 呼叫的內部 API（八個操作，見 `src/jobs/api.py`） |
| 打包服務 `<stack 名稱>-python-packager` | `packager_app.lambda_handler` | `POST /api/packages`、`GET /api/packages/{package_id}` 與打包 worker；任務只經 `jobs.client` 向任務服務取得 |

Go 函式（`apps/backend-go`）也只經任務服務的內部 API 存取任務。

## 架構上不能改變的事

- **期限之後不會把結果存成 `completed`**：任務服務與打包服務都以自己判斷當下的時間比對期限，判斷時已到期限的任務或打包一律收斂成逾時失敗；判斷時還沒到期限的 `completed`，寫入時可能剛好過了期限，仍然有效。代價是期限前後送到的付費結果會被丟掉，這是接受的取捨（觀察方式見 infra/README「日常觀察」的「期限之後送到的結果會被丟掉」）。
- **每個任務最多擷取或付費解析一次**：worker 每次執行產生新的認領代號，Lambda 重送的事件得到 `already_claimed` 就結束。同一個認領代號重送要得到相同結果。
- **任務文件的寫入一律以 ETag 條件寫入**，被搶先就重讀重判，最多 3 次；呼叫端不做條件寫入。
- **跨函式呼叫只經 `workers.py`**（`invoke_sync`、非同步派送），預設不重試；內層的逾時要比外層短，最外層是 API Gateway 的 30 秒。
- **回 503 代表重送是安全的**：提交用同一把 `Idempotency-Key` 重送不會多建立任務，Web 也會自動重送；重送可能重複建立任務或打包的情況，不能回 503。
- **HTTP 的狀態碼與回應形狀只在 `routes/` 決定**：`jobs/`、`packager/`、`storage/` 不碰 HTTP，規則的結果以具名例外回報。
- **匯入方向由上往下**：routes／worker → service → repository → storage。只有 `storage/s3.py` 建立 S3 client，只有它和 `workers.py` 能匯入 boto3；S3 路徑只在 `storage/keys.py` 定義。每支函式的入口只載入自己需要的模組（例如打包服務不載入 Playwright、照片函式不載入 `routes` 與 `storage`）。完整規則與理由在 `tests/test_architecture_boundaries.py` 的模組說明，它會擋下違規。
- **擷取用的瀏覽器只連得到核准網域**：`extraction/browser_hosts.py` 的 `APPROVED_DOMAINS`（`naver.com`、`pstatic.net`）經 `LAUNCH_ARGUMENTS` 的兩個啟動參數生效，不能做成環境變數，也不能只留一個：`--host-resolver-rules` 管所有主機名稱，WebRTC 送往 IP 位址的 UDP 要靠另一個。不要換成 Playwright 的 `route`：它擋不住 HTTP 重新導向與 WebSocket。
- **照片只從這篇文章的框架讀取**：Naver 會把看不到的文章帶到文章列表，所以查完圖片元素、讀出網址之前，一定要以 `extraction/article_page.py` 的 `is_article_url` 確認框架仍停在這篇文章。確認之前一定要重新取得框架（`page.frame(name="mainFrame") or page`）：等待期間整個頁面可能被帶走，原本拿到的框架會停在舊網址。讀取途中出錯時，先等一小段時間讓網址更新，並在關閉瀏覽器之前判斷。
- **路由呼叫規則**：路由模組直接呼叫規則層；唯一的例外是任務服務的 `POST /api/photos` 經 `jobs.submission` → `jobs.api` 呼叫 `create`，因為 `create` 的欄位檢查只寫在 `jobs/api.py`，Go 也經同一段檢查。等 Go 不再呼叫 `create`，或欄位檢查搬進規則層，就改成直接呼叫 `jobs.service`。

## 改動時要一起改的地方

- **新增或移除 API 路由**：在 `routes/jobs.py` 或 `routes/packages.py` 的 `_ROUTES` 加一筆（鍵和模板的 `routeKey` 逐字相同），並改 `infra/platform/api-gateway.yaml` 的路由、整合與呼叫權限。`tests/test_route_table_template.py` 與 `infra/contract/platform/route_tables_test.go` 各檢查一邊。新增時先合併後端，確認 Backend CD 成功、`backend-v<新版號>` 的 tag 已建立，再合併平台；移除時相反，確認 Platform CD 成功、tag 已建立，才合併後端（理由見 infra/README 的「三條發版線的部署順序」）。新的路由不要加在照片函式。全新的路由模組要加進入口的允許清單（`test_architecture_boundaries.py` 的 `JOB_SERVICE_ALLOWED_ROUTE_MODULES` 或 `PACKAGER_ALLOWED_ROUTE_MODULES`）。
- **新增背景 worker**：以 `@worker("<類型>")` 註冊，在執行它的入口匯入該模組，並把類型加進那個入口的 `WORKER_TYPES`。少做一件，事件都不會執行，只會印 `worker_event_ignored`。
- **新增 Lambda 入口**：入口開頭要呼叫 `helper.clear_logs()`，否則寫進 S3 的 log 會混到前一次呼叫的紀錄。
- **改任務服務內部 API 的形狀**：改 `contracts/job/operations.json`，Python（`tests/test_job_operation_contracts.py`、`tests/test_job_service_client_calls.py`）與 Go（`job_service_client_test.go`）的測試都要通過；新增範例時 Go 要二選一（見 [apps/backend-go/CLAUDE.md](../backend-go/CLAUDE.md)）。
- **Python 與 Go 共用的名稱**：`src/data_models.py` 的 `JobServiceOperation`、`JobServiceErrorCode`、`JobSubmissionNext` 新增或改名時，Go 的同名常數一起改。文章不存在的失敗也是兩邊共用：`JobFailureCategory.ARTICLE_NOT_FOUND`、`ARTICLE_NOT_FOUND_MESSAGE` 與 `extraction/article_page.py` 的刪除說明，對應 Go 的 `failureCategoryArticleNotFound`、`failureMessageArticleNotFound` 與 `deletedArticleNotice`。
- **升級 Playwright，或修改瀏覽器的啟動參數與設定、暫存目錄與清理、導覽、等待步驟、核准網域、文章頁的判斷**：在新的映像裡跑 `tests/test_extraction_in_chromium.py`。CI 不會跑它，漏跑時主機限制可能已經失效卻沒有人發現。在主機的 `apps/backend` 執行，要跑兩次：第二次在 `docker run` 加上 `-e AWS_LAMBDA_FUNCTION_NAME=chromium-test`，因為 Lambda 裡外用的暫存目錄不同。每次約 1 分多鐘，兩次都要看到 `OK` 而且沒有 `skipped`。內部網路連不到外網；不能改用 `--network none`，沒有網卡時測不出 WebRTC 有沒有被擋：

  ```bash
  docker build -t naver-backend-chromium-test:local .
  docker network create --internal naver-backend-chromium-test
  docker run --rm --network naver-backend-chromium-test \
    --add-host blog.naver.com:127.0.0.1 --add-host section.blog.naver.com:127.0.0.1 --add-host external.test:127.0.0.1 \
    -e REAL_BROWSER_TESTS=1 -v "$PWD/tests:/tests:ro" \
    --entrypoint /opt/venv/bin/python naver-backend-chromium-test:local \
    -m unittest discover -v -s /tests -p test_extraction_in_chromium.py
  docker network rm naver-backend-chromium-test
  ```
- **文章網址規則或提交請求的錯誤代碼**：先改 `photo-jobs` spec 與 `contracts/job/` 的案例檔，再改 Web、Python（`src/blog_url.py`、`src/submission_request_errors.py`）與 Go 的實作。
- **期限常數**（例如 `jobs/service.py` 的 `SUBMISSION_LIFETIME_SECONDS`）：和模板的 `EventInvokeConfig` 綁在一起，`infra/contract` 以文字讀取那一行，所以它要單獨一行、寫成整數字面值。
- **函式設定**（記憶體、逾時、環境變數、權限）只在 `infra/photo-resources.yaml` 改，並跑 `infra/contract`。收回權限和移除用到它的程式要分兩個 PR，先部署程式（理由、等待時間與其他要分 PR 的變更見 infra/README 的「要分多個 PR 上線的變更」）。
- **改 API 行為**（路由、回應碼、訊息、紀錄欄位）或網址規則：`README.md` 與英文版 `docs/README_en-US.md` 要一起改，送 PR 前用 `grep` 搜尋改動的關鍵字確認兩份都改到。測試擋不下漏改。

## 紀錄與隱私

- 事件紀錄用 `helper.log_event`：一行 JSON，不受 `DEBUG_MODE` 影響。`debug_print` 只是除錯訊息，正式環境三支函式都開著 `DEBUG_MODE`，印出來的都會進 CloudWatch。
- 紀錄與 debug 訊息都不能記請求內容（本文、標頭、帳號 ID、使用者的 IP、使用者送來的網址）、文章內容或例外訊息；`tests/test_debug_output_scope.py` 等測試看守。
- 給使用者看的訊息是固定的白話句子，不帶入底層錯誤文字。

## 已知的取捨

- **任務服務的並行名額會被擠掉**：輪詢的 `GET /api/jobs/{job_id}` 沒有節流，任務服務也沒有保留並行數，輪詢量極大時會擠掉內部寫入（帳戶並行上限是 1000，平常不會發生）。對策與觀察方式見 infra/README 的「只有 AI 解析函式設定保留並行數」。
- **打包 worker 不依 Lambda 剩餘時間提早寫回失敗**：那只涵蓋執行時限，上傳是阻塞的 boto3 呼叫，要另開計時執行緒；約 2 GB 的打包實測 49.4 秒就完成。不要照擷取 worker 的做法補上計時器。
- **同一個打包可能有兩行 `package_failed`**：期限之後才發生的失敗會先印真正原因、再印 1004。計算失敗的打包數要依 `package_id` 去重，查詢見 infra/README 的「日常觀察」。
- **打包的寫入 ZIP 與下一批下載不重疊**：寫入本機磁碟、不壓縮，只佔打包時間的一小部分（Dev Container 實測 660 MB 約 0.4 到 1.7 秒，Lambda 上沒有單獨量過），重疊要另開執行緒，不值得。這和記憶體無關：Lambda 回報的 2037 MB 大多是 `/tmp` 的頁面快取，Python 行程本身約 363 MiB（#194）。
- **並行重送時，第一次提交被確定拒絕可能把已排隊的任務標成失敗**：要同一把 `Idempotency-Key` 的兩個請求同時進行，重送的派送成功、原本的派送剛好遇到權限或函式變更，而且 worker 還沒認領。後果只有使用者要重新提交，所以接受。

## 驗證

在 Dev Container 內的 `apps/backend` 執行（容器內的 Python 環境見根目錄 AGENTS.md）：

```bash
uv sync --locked                                                      # 安裝鎖定的依賴與 dev 群組（含 ruff）
PYTHONPATH=src uv run --no-sync python -m unittest discover -s tests  # 單元測試
uv run --no-sync ruff check .                                         # lint（要自動修正就加 --fix）
uv run --no-sync ruff format --check .                                # 格式檢查（要直接排版就拿掉 --check）
```

- 部署內容是映像的原始碼（`Dockerfile`、`.dockerignore`、`Dockerfile.dockerignore`、`pyproject.toml`、`uv.lock`、`src/`）、`infra/photo-resources.yaml` 與 `infra/params/prod-photo-resources.json`，改了要 bump `pyproject.toml` 的版號（在 `apps/backend` 執行 `uv version --bump patch` 或 `minor`）。只改測試、文件或測試環境的參數檔不必 bump。
- 改了 `infra/photo-resources.yaml` 或它的參數檔：另外在 `infra/contract` 執行 `go test -race -count=1 ./...`，並在主機的 repo 根目錄執行 `uvx cfn-lint@<版號> infra/photo-resources.yaml`（版號寫在 `.github/actions/setup-cfn-lint/action.yml`）。
- 流程測試經 `tests/flow_wiring.py` 從 Lambda 入口執行，替身在 `tests/flow_fakes.py` 與 `tests/browser_fakes.py`，寫新測試前先找現成的。新增看守類的測試時，要確認它真的掃得到目標、不是空轉（參考 `test_architecture_boundaries.py` 的 `ScanSanityTests`）；spec 的範例表逐列寫死成測試資料。

## 工具鏈與版本

- 依賴以 uv 管理：正式依賴在 `pyproject.toml` 的 `[project].dependencies`，ruff 在 `dev` 群組，鎖定在 `uv.lock`。改了依賴就執行 `uv lock` 並一起 commit；CI 以 `uv sync --locked` 安裝，`uv.lock` 過期會失敗。
- 以下幾組版本要一起改，`tests/test_build_config_dockerfile.py` 與 `tests/test_build_config_versions.py` 會檢查是否一致：
  - Playwright：`pyproject.toml` 的 `playwright==X.Y.Z` 與 Dockerfile 基底映像的 `vX.Y.Z-noble`。
  - uv：`[tool.uv] required-version`、Dockerfile 的 uv 映像，以及 repo 根目錄 `.devcontainer/Dockerfile` 的 uv 映像參照（要和 Dockerfile 逐字相同）。
  - Python（3.12）：`.python-version`、`requires-python`、ruff 的 `target-version` 與 Dockerfile 的 `UV_PYTHON`。
- Dockerfile 的基底映像與 uv 映像都以 `tag@sha256:<digest>` 固定，升級時 digest 一起改，用 `docker buildx imagetools inspect <映像:tag>` 查多架構 index 的 Digest（不是單一架構的）。

## 命名

新寫或修改的函式、類別、常數、變數、參數與欄位名稱不縮寫：不用 `op`、`req`、`resp`、`cfg`，改用完整單字。任務服務請求的 `op` 欄位是既有的介面名稱，保留。同一個概念在 Python 與 Go 用同一個名稱。只規範新寫或修改的程式，不為了改名去動既有的程式。
