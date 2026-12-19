## Context

這個 change 合併 #71（打包的暫存空間與錯誤訊息）與 #81（CI 看守、維運文件與 spec 文字的後續）。使用者在 2026-12-19 決定兩者放在同一個 change，並做了兩個決定：

- 打包服務的暫存空間一起調到 2048 MB。
- 跨發版線的檢查搬進對應的 CI。

同一天 Fable 做了架構審查，使用者依審查結果再做了三個決定：

- 打包服務的執行時限維持 120 秒，演練量測後再決定。
- 非預期的打包失敗維持同一句白話訊息，後面附數字錯誤代碼；錯誤代碼以數值查表得到意思。
- 其餘審查建議全部採納（Platform CI 的檢查方式、一定會印出的失敗紀錄、ZIP 寫入介面、`python3 -I`、重新觸發部署的方法、匯出求值失敗時要失敗、三處 spec 結構）。

**打包的現況**（`apps/backend/src/packager/`）

- `fetcher.download_images(image_urls, tmp_dir, ...)` 以 `httpx.AsyncClient` 每批併發下載 8 張。
  - `_download_one` 把整張圖片讀進記憶體（`resp.content`），再寫成 `tmp_dir` 底下的獨立檔案。
  - 回傳 `(ZIP 內檔名, 檔案路徑)` 的列表，依相簿順序，不含下載失敗的照片。
- `archive.write_zip(zip_path, files)` 以 `ZIP_DEFLATED` 把這些檔案寫成同一個暫存目錄裡的 `images.zip`，關閉後回傳 ZIP 的大小。
- `worker.handle_package_worker` 再以 `repository.upload_zip`（boto3 `upload_file`）上傳，並把 `file_count`、`file_size`、預先簽名網址寫進打包文件。
- 最外層的 `except Exception` 把 `str(e)` 寫進打包文件的 `error`，並以 `helper.debug_print` 記下。`debug_print` 只在 `DEBUG_MODE` 開啟時印到標準輸出（測試環境沒開），內容會跟著打包 log 存到 S3，打包 log 一天後過期。
- `fetcher.get_image_hosts` 在 `IMAGE_HOSTS` 沒設定、格式錯誤或含不核准的主機時拋出一般的 `ValueError`，由 `worker` 在下載前呼叫。
- 打包服務函式（模板的 `PackagerFunction`）是 2048 MB 記憶體、120 秒逾時、`EphemeralStorage.Size: 512`。所有模板都沒有 `EventInvokeConfig`，所以非同步呼叫失敗或逾時時，Lambda 預設再重試兩次。`infra/contract/shared/photo_resources_test.go` 把三支函式的 `EphemeralStorage.Size` 都固定成 `512`。
- Web 原樣顯示後端回的 `error` 字串（`apps/web/src/lib/stores/use-download-store.ts`）。

**#81 的現況**

2026-12-19 在 `main`（`d42e0b2`）逐項確認，結果分成三類：

- **已完成，這個 change 不再處理**：cfn-lint 版本檢查的訊息遮蔽，#144 已把安裝集中到 `.github/actions/setup-cfn-lint`，由 `cfnLintActionProblems` 只回報個數與位置。
- **只做了一部分**：
  - CD 觸發來源的唯一性：`TestPlatformCDTriggerAndWorkflowSettings` 只和兩個後端 CI 比 `name`，`TestBackendGoCDTriggerAndWorkflowSettings` 只和 Backend CI 比，Backend CD 與 Web CD 沒有這項檢查。
  - Backend CD 的略過條件：`TestBackendCDReservesSkipForExistingTag` 只比對條件的值，不看步驟名稱。
  - 只重跑 release 的文件：已寫「找到最後成功更新 stack 的 run 再重跑」，但沒寫重跑前核對 stack 與 tag。
- **還沒做**：其餘項目。

既有的工具與基準：

- workflow 看守的遮蔽工具是 `infra/contract/workflows` 的 `redactDigits`，把 6 位以上的連續數字換成 `<連續數字>`。
- 讀版號的 `read_version`（sed）在 `deploy-component.yml` 有三份、`release-component.yml` 有一份，由 `TestDeployComponentWorkflowReadVersionIsIdentical` 確認逐字相同。
- Web CD 已有前例：在 `Extract version and check release tag` 之後，以 `Cross-check web version with Node.js` 用 JSON 解析器再讀一次版號。
- `go test` 的指令由 `goTestCommandProblem` 要求逐字相符，不准加 `-run`：`-run` 一個測試都沒選到時，`go test` 仍然成功。
- `infra/contract/platform/route_tables_test.go` 已有讀別的元件原始碼的前例：`readRouteTableKeys` 讀 Python 的 `_ROUTES` 對照表，讀不到時以說明改寫方式的錯誤失敗。`api_gateway_test.go` 的 `aiRouteKey` 與 `apiAgentRoute` 則把 `/api/photos/agent` 寫死。
- Backend CD 只在 Backend CI 由 push 到 `main` 觸發並成功時執行；手動執行 Backend CI（`workflow_dispatch`）不會觸發 Backend CD。重跑一個 run 時，用的是那個 run 原本 commit 的 workflow 檔。

## Goals / Non-Goals

**Goals:**

- 暫存空間不再是約 500 MB 的瓶頸：`/tmp` 只放一份 ZIP，暫存空間 2048 MB。能打包的大小是暫存空間、120 秒執行時限與記憶體三者中最小的，由演練量測後寫進 tasks（2026-12-19 實測約 2 GB 的打包可以完成，上限約 2 GiB，由暫存空間決定，見 tasks 5.2）。
- 打包的非預期失敗只給使用者固定的白話訊息與數字錯誤代碼，例外原文只留在打包 log；維運可以從一定會印出的 `package_failed` 紀錄看出錯誤代碼與它的意思。
- 完成 #81 本文列出、而且還沒完成的每一項：CI 看守、跨發版線的檢查、維運文件、`configure-aws-credentials` 升級、`$default` 的 spec 文字。
- 完成 #81 兩則留言的 6 項：spec 文字、測試輔助函式與常數的名稱。

**Non-Goals:**

- **不改用 S3 multipart 串流上傳、完全不寫 `/tmp`**：要自己寫可寫入的上傳物件。`zipfile` 寫到不能回頭定位的串流時，會替每個項目加上 data descriptor，搭配 `ZIP_STORED` 時部分解壓縮工具不支援。這次改動以「`/tmp` 只放一份 ZIP」加上 2048 MB 解決已知的失敗。
- **不改 Web**：Web 原樣顯示後端給的 `error`，錯誤代碼跟著訊息一起顯示。打包卡住時的逾時與取消（#34）不在這次範圍。
- **這次不調整打包服務的記憶體與執行時限**：執行時限維持 120 秒是使用者的決定，演練量測後若 120 秒內完成不了約 2 GB，停下來請使用者決定，見決策「打包服務的執行時限維持 120 秒，演練量測後再決定」。記憶體由演練記錄 Max Memory Used，接近上限時另開 issue。
- **不改打包逾時時的行為**：逾時時打包停在 `processing`、Lambda 再重試兩次的現況，記在 Risks，不在這次處理。
- **不處理擷取的記憶體不足與導覽限制**（#125、#142），也不處理部署關卡改用同一個 `main` 快照、部署內容比對的漏算輸入、以部署紀錄確認 release（#132、#133、#134），以及同版號措辭對齊（#139）。
- **不建立發版線之間的共同關卡**：使用者選擇把檢查搬進對應的 CI，理由見決策「跨發版線的檢查搬進對應的 CI」。
- **不把跨線檢查拆成獨立套件**：Backend CI 與 Backend Go CI 執行整個 `infra/contract/platform`，平台本身的檢查失敗也會擋住這兩條線。真的出現誤擋，或要加第四個跨線檢查時，再拆成獨立套件。
- **不整理「必要檢查 job」的單一清單，也不改 Web CI 的 checkout**：必要檢查 job 目前散在 7 個測試函式；Web CI 的 `build-and-test` 與 Backend CI 的 `test` 不在任何清單，`web-ci.yml` 的 checkout 取的是分支最新的 commit，不是觸發的 commit。這兩項另開 issue。
- **不改 `web-cd.yml` 那兩份讀版號的 sed**：#81 只要求後端的 `pyproject.toml`，而 Web 已有 Node.js 交叉比對。`web-cd.yml` 只在檔頭的註解多一行，說明 `deploy-component.yml` 的 tomllib 交叉比對只比對 `pyproject.toml`，Web CD 沒有這一步；`web_cd_test.go` 要求兩個檔案的版號步驟逐字相同，這一行讓讀者知道多出來的步驟為什麼不必同步。

## Decisions

### 邊下載邊寫入 ZIP，每批依相簿順序寫入

打包 worker 開好 `/tmp` 的 ZIP 之後才開始下載，讀進記憶體的圖片內容直接寫進 ZIP，不再寫成獨立檔案：

- 下載仍是每批最多 8 張併發（既有的 `max_concurrency`）。
- 一批全部結束後，依相簿順序把成功的照片寫進 ZIP，然後釋放這一批的內容，再開始下一批。
- ZIP 內的項目順序和現在一樣是相簿順序，下載失敗的照片不在 ZIP 裡。

`/tmp` 的峰值從約「照片總大小 × 2」降到約「照片總大小」。這是依寫法推得的估計，演練以 ZIP 大小與耗時確認。記憶體最多同時放一批 8 張的內容；上一批沒有在下一批開始前釋放的話，峰值會變成 16 張，所以介面約定寫明要釋放。現在下載時本來就會把整張讀進記憶體，峰值預期和現在相近，也是估計，演練記錄 Max Memory Used。

寫入由 fetcher 在每批的 `gather` 結束之後呼叫，寫入的例外不會混進下載的 `return_exceptions` 結果。

替代方案：

- **每下載完一張就立刻寫入**：ZIP 的順序會變成完成的順序。為了「早幾張寫入」改變現有的項目順序，不值得。
- **以 `ZipFile.open(name, "w")` 邊收邊寫回應內容**：一個 ZIP 同時只能有一個寫入中的項目，和 8 張併發衝突，要改成逐張下載，總時間變長。
- **fetcher 改成非同步產生器、或由 worker 驅動批次**：產生器要另外處理中途停止時的收尾；由 worker 驅動批次，併發數與下載用戶端會漏到 worker。都不比寫入函式簡單。

### ZIP 改用 ZIP_STORED

ZIP 不壓縮。Naver 的照片多是已壓縮的 JPEG，`ZIP_DEFLATED` 幾乎壓不小，卻要多花 CPU 時間。改用 `ZIP_STORED` 後，ZIP 大小約等於照片總大小加上每個項目的標頭。Python `zipfile` 在 ZIP 檔案可以回頭定位時，`writestr` 先寫內容再回填大小，不需要 data descriptor，一般的解壓縮工具都能讀。

### 打包服務的暫存空間調到 2048 MB

只把模板中 `PackagerFunction` 的 `EphemeralStorage.Size` 從 `512` 改成 `2048`，照片函式與任務服務函式維持 `512`。這是使用者決定的。

- 理由：只靠邊下載邊寫入，ZIP 本身超過約 500 MB 的文章仍會失敗。照片數是估計：23 張的 ZIP 實測 82,847,249 bytes，平均每張約 3.6 MB，111 張約 400 MB。
- 費用：Lambda 超過 512 MB 的暫存空間，依設定的大小乘上執行時間計費，打包服務函式的每次呼叫都算，包括 Web 輪詢 `GET /api/packages/{package_id}` 的短呼叫。以每月 1,000 次打包、每次 20 秒，加上 10 萬次輪詢、每次 0.05 秒，多出 1.5 GB 估算，合計約 37,500 GB 秒，每月不到 0.01 美元。這是估計，上線後以帳單確認。

替代方案：調到 10240 MB 的上限。目前沒有超過 2 GB 的樣本，先用 2048 MB，演練與正式觀察若接近上限再調。

### 打包服務的執行時限維持 120 秒，演練量測後再決定

`PackagerFunction` 的 `Timeout` 維持 `120`。這是使用者決定的。

- 依 #71 失敗紀錄估計下載速度約 30 MB/s，2 GB 光下載就要約 70 秒，加上上傳可能超過 120 秒。這是估計，所以先量測再決定。
- 演練（任務 5.2）以 111 張樣本的 ZIP 大小、下載與上傳耗時算出每秒處理的位元組數，推算 120 秒內能完成的大小，和暫存空間的上限取小，寫在任務下方。
- 推算結果不到約 2 GB 時，停在演練任務，回報使用者決定：調高 `Timeout`（以 `/spectra-ingest` 加進這個 change），或把目標改成推算出的大小。使用者決定之前不開 PR。

111 張樣本只有約 400 MB（估計），演練驗證不到 512 MB 以上的實際打包；2048 MB 的效果靠推算，正式日誌出現接近上限的打包時再確認。

### 打包的非預期失敗改寫固定訊息與錯誤代碼

新增 `apps/backend/src/packager/error_codes.py`：

- `PackagingErrorCode(IntEnum)`，以數值當代碼，每個成員各自寫註解：

  | 成員 | 數值 | 意思（查表得到的文字） | 判斷方式 |
  | --- | --- | --- | --- |
  | `UNEXPECTED` | `1000` | `其他非預期的錯誤` | 以下都不符合 |
  | `STORAGE_FULL` | `1001` | `打包服務的暫存空間不足` | `OSError`，而且 `errno` 是 `errno.ENOSPC` |
  | `UPLOAD_FAILED` | `1002` | `ZIP 上傳到 S3 失敗` | `boto3.exceptions.S3UploadFailedError`（boto3 只包裝 S3 回的錯誤；連線中斷、逾時這類 `BotoCoreError` 由 `storage.s3.upload_file` 也包成它，PR #193 審查後補上） |
  | `IMAGE_HOSTS_INVALID` | `1003` | `圖片主機設定（IMAGE_HOSTS）無法使用` | `fetcher.ImageHostsConfigurationError` |

- 一張以代碼數值為鍵的意思對照表，以及兩個函式：
  - `classify_packaging_error(error) -> PackagingErrorCode`：依上表判斷。
  - `packaging_error_meaning(code_value: int) -> str`：以代碼的數值查表；查不到時回 `未知的錯誤代碼`。

`fetcher.get_image_hosts` 的三個 `raise ValueError(...)` 改成拋 `ImageHostsConfigurationError`。它繼承 `ValueError`，既有以 `ValueError` 判斷的程式與測試照常運作。

`worker.handle_package_worker` 最外層的 `except Exception` 改成這樣處理：

- 判斷錯誤代碼，打包文件的 `error` 寫 `打包時發生錯誤，請稍後再試。（錯誤代碼：<代碼數值>）`。固定的前半句是 `_PACKAGING_FAILED_MESSAGE = "打包時發生錯誤，請稍後再試。"`，代碼用全形括號附在後面，例如 `打包時發生錯誤，請稍後再試。（錯誤代碼：1001）`。
- 以 `helper.log_event` 印一行 `{"event": "package_failed", "package_id": ..., "job_id": ..., "error_type": <例外類別名稱>, "error_code": <代碼數值>, "error_meaning": <查表得到的意思>}`，不論 `DEBUG_MODE`，不帶例外原文。這一行也會跟著打包 log 存到 S3。
- 例外的說明照舊以 `helper.debug_print` 寫進打包 log，只供開發者查看。
- 保存打包 log 的 `finally` 照舊。

這是比照同一個檔案的 `_JOB_UNAVAILABLE_MESSAGE` 與 `_LOG_NOT_SAVED_EVENT` 的做法：例外說明可能帶暫存路徑、bucket 與 key，不能給使用者看，維運紀錄也只放類別名稱。

錯誤代碼附在訊息裡給使用者看，是使用者的決定：使用者回報時可以說出代碼，開發者以代碼查表知道原因。空間不足時重試也沒用，但使用者選擇維持同一句訊息，不另寫一句。

`IMAGE_HOSTS` 沒設定或不合法時，以前打包文件會帶出它的說明（例如 `IMAGE_HOSTS 未設定或沒有有效的圖片主機。`），改完後是固定訊息加上 `1003`。spec「Fail the package when the approved hosts are not configured」只要求有 `error` 訊息，不需要改；`test_packaging_flow.py` 的 `UnconfiguredHostsCase` 預期的訊息要改。

寫 ZIP（包含空間不足）或上傳失敗時，例外直接往外拋到這個 `except`，整個打包失敗。理由是寫 ZIP 失敗之後，ZIP 已經不完整，不能照「部分照片下載失敗」繼續打包。下載單張照片的失敗照舊：略過那張，其餘照常打包。

替代方案：

- **空間不足另寫一句請使用者少選幾張**：Fable 的建議，使用者選擇維持同一句訊息、改以錯誤代碼區分。
- **錯誤代碼只寫在 log，或放進 API 回應的獨立欄位**：只寫 log 時使用者回報不出原因；放進獨立欄位是新的 API 欄位，Web 也要改才看得到。使用者選擇附在訊息裡。

### 跨發版線的檢查搬進對應的 CI

這是使用者決定的做法，依 Fable 審查調整成三處：

- **Platform CI**：指令不變（仍是 `go test -race -count=1 . ./platform`）。改的是 `infra/contract/platform` 本身：
  - 新增 `go_handler_path_test.go`，以 `go/parser` 讀 `apps/backend-go/http.go`，取出常數 `agentPhotoPath` 的字串值。找不到這個常數、或它的值不是單一個字串字面值時，回傳說明要怎麼改的錯誤，測試失敗，不略過。
  - `api_gateway_test.go` 的 `aiRouteKey` 與 `apiAgentRoute` 不再寫死 `/api/photos/agent`，改用讀到的值組出 AI 路由的 `RouteKey`（`POST ` 加路徑）與呼叫權限的路徑。
  - 這樣 Platform CD 部署 API Gateway 之前，AI 路由與呼叫權限一定已經和 Go 處理器的路徑比對過。
- **Backend CI**：合約測試從 `. ./shared` 改成 `. ./shared ./platform`。只改 photo-resources 的 export 時，Backend CD 部署前就會跑到 `platform` 的名稱衝突與匯入對照（`TestAPIGatewayImportsMatchExportedNames` 等）。
- **Backend Go CI**：合約 job 從 `. ./aiparser` 改成 `. ./aiparser ./platform`。只改 ai-parser 的 export，或只改 Go 的 `agentPhotoPath` 時，Backend Go CD 部署前都會被擋下。

`apps/backend-go/infra_contract_test.go` 的 `TestInfraAI` 檢查保留，照舊在 Backend Go CI 執行。

觸發路徑不變：三個 CI 本來就會在提供方的檔案變更時執行。只改 Go 常數時，Platform CI 不會被觸發，由 Backend Go CI 擋下；只改 API Gateway 模板時，由 Platform CI 擋下。

看守清單要一起改：

- `backendCISharedPackages`、`backendGoCIAIParserPackages` 加上 `./platform`（實作時改名為 `backendCIContractPackages`、`backendGoCIContractPackages`，因為清單不再只有 `shared` 或 `aiparser`，和 `platformCIContractPackages` 的命名一致）。`platformCIContractPackages` 與 Platform CI 的 job 數不變。
- `infra/README.md`「一致性檢查（`infra/contract`）」表格的「由誰執行」欄。

替代方案：

- **在 Platform CI 以 `go test -run '^TestInfraAI'` 執行 Go 後端的測試**：原本的設計。違反 `goTestCommandProblem` 的逐字比對；`-run` 一個測試都沒選到時 `go test` 仍然成功，Go 端的測試改名或搬走後關卡就失效；Platform CI 還要編譯整個 Go 後端，Go 的編譯錯誤會擋住平台發版。
- **發版線之間的共同關卡**：`workflow_run` 只能等一個 workflow，要跨 workflow 查詢結果，還要處理 paths 過濾下別的 CI 根本沒有 run 的情況，並改共用部署 workflow 與它的 concurrency、來源條件看守，改動大很多。

### 必要檢查的 checkout 只接受觸發的 commit

新增純函式 `requiredCheckoutProblems`，套用在 7 個必要檢查 job 的 `actions/checkout` 步驟上，也就是目前呼叫 `requireCheckoutsDropCredentials` 的地方：

- 不能設 `repository`。
- `ref` 只能不寫，或逐字是 `${{ github.sha }}`。
- 不接受 `headCommitRef`：它在 PR 上取的是 PR 分支的 head，不是 CI 該測的合併結果；在 `main` 的 push 上和 `${{ github.sha }}` 相同。只接受兩種寫法，看守最簡單。

訊息只列步驟位置與名稱（經 `redactDigits`），不印 `ref` 的原值。

### 必要步驟生效的 shell 只接受預設或 bash

- `stepView` 加上 `Shell`，`jobSteps` 讀步驟的 `shell`。
- 新增 `effectiveShell`，依步驟 → job `defaults.run.shell` → workflow `defaults.run.shell` 的順序取生效的值，比照 `effectiveDefaultWorkingDirectory` 與 `resolveStepWorkingDirectory`。
- 必要步驟（`unconditionalCheckProblems` 檢查的同一批步驟）生效的 shell 只能是空字串（GitHub 的預設 `bash -e {0}`）或 `bash`。`bash -n {0}`、`sh`、`pwsh`、`python` 等一律回報。

這樣可以擋下「步驟名義上執行、實際上不跑指令」的寫法，例如 `bash -n {0}`。

### CD 觸發來源的唯一性涵蓋四條 CD

新增一個以發版線表為準的檢查，四條線（Python、Go、平台、Web）都適用：

- 每條 CD 的 `on.workflow_run.workflows` 恰好一個名稱。
- 掃描 `.github/workflows/` 底下所有 `.yml`、`.yaml` 檔，生效名稱等於那個名稱的檔案，只能是這條線的 CI 檔（發版線表的 `CIFile`）。
- 沒寫 `name` 的 workflow，GitHub 以檔案路徑當名稱，檢查時也這樣處理。

比對邏輯寫成純函式 `ciTriggerNameProblems`，以 `TestCITriggerNameProblems` 的反例確認：另一個檔案同名、CI 檔改名、CD 列了兩個名稱。`TestPlatformCDTriggerAndWorkflowSettings` 與 `TestBackendGoCDTriggerAndWorkflowSettings` 現有的部分比對保留。

### Backend CD 的略過條件以步驟名稱限定

把 `TestBackendCDReservesSkipForExistingTag` 裡逐步驟判斷 `if` 的迴圈抽成純函式 `buildStepConditionProblems`，改成依步驟名稱決定唯一允許的 `if`：

| 步驟 | 唯一允許的 `if` |
| --- | --- |
| 映像步驟（`docker build`、`docker save`、`actions/upload-artifact`） | `backendSkipStepCondition` |
| `Report skipped release`、`Warn if main's version is unreleased`、`Warn if deployed content changed since the release tag` | `backendSkipReportCondition` |
| `Verify deployed content matches main` | `backendContentCheckCondition` |
| 其他步驟（包含 `Validate inputs` 與新的版號交叉比對步驟） | 不寫 `if` |

這三個通知步驟由 2026-12-19 的盤點確認，第三個是 #80 加上的。#81 寫的「兩個通知步驟」已經過時。

`TestBuildStepConditionProblems` 以這些反例確認：

- `Validate inputs` 寫成 `if: steps.version.outputs.skip == 'true'`。
- `Extract version and check release tag` 寫成通知步驟的條件。
- 通知步驟以外的步驟套用通知步驟的條件。

### build job 以 tomllib 再讀一次 Python 版號

比照 Web CD 的 `Cross-check web version with Node.js`，在 `deploy-component.yml` 的 build job 新增步驟 `Cross-check pyproject version with tomllib`：

- **位置**：緊接在 `Extract version and check release tag` 之後、`Verify deployed content matches main` 之前。
- **寫法**：
  - 沒有 `if`，每次都執行：版號讀錯時，略過的判斷也可能是錯的，所以略過時也要比對。
  - 只在 `VERSION_FORMAT` 是 `pyproject` 時比對；其他格式印一行說明後成功結束。
  - 以 `python3 -I -c` 用 `tomllib` 讀 `VERSION_FILE` 的 `project.version`，和版號步驟輸出的版號比對。`-I` 讓 Python 不從目前目錄與使用者目錄找模組、不讀 `PYTHON*` 環境變數；不加的話，repo 根目錄若有 `tomllib.py`，`import tomllib` 會執行那個檔案。這樣只執行步驟裡的一小段程式文字，不執行 repo 的檔案，也不安裝套件。
- **失敗時**：讀不到或兩者不同，就輸出列出兩個值與檔名的 `::error::`，以失敗結束，不建置也不部署。
- **環境**：build job 不持有部署憑證，GitHub 的 `ubuntu-latest` 內建 Python 3.12，`tomllib` 是標準函式庫。

看守：

- 靜態檢查 `TestDeployComponentCrossChecksPyprojectVersion`：位置、沒有 `if` 與 `continue-on-error`、只有一個 `python3 -I -c`（沒有其他 `python3` 呼叫）、不展開 `${{ }}`。
- 行為測試 `TestDeployComponentCrossCheckRejectsMisreadPyprojectVersion`：以 bash 實際執行步驟腳本。
  - 範例：`[project]` 裡 `description` 是含 `version = "9.9.9"` 這一行的多行字串，真正的版號寫成 `version<Tab>= "1.2.4"`。sed 只讀到 `9.9.9`，tomllib 讀到 `1.2.4`，步驟要失敗。
  - 兩者相同時通過。
  - 工作目錄放一個會留下記號的 `tomllib.py`，步驟照常以標準函式庫讀取，記號沒有出現。
  - `VERSION_FORMAT` 是 `plain-text` 時不比對。
- `deploy_component_test.go` 裡說 build job 的步驟「不執行任何語言環境」一類的註解與訊息，改成寫明唯一的例外是這個 `python3 -I -c`。

替代方案：在 Backend CI 的 pytest 比對。那份測試要另外取出 workflow 裡的 sed 執行；只改 workflow 的 sed 時，Backend CI 也不會被觸發。比照 Web CD 在使用版號的地方比對，比較直接。

### platform 的匯出對照逐環境比對

`infra/contract/platform/exports_test.go` 的 `TestAPIGatewayImportsMatchExportedNames` 改成對 `test`、`prod` 各做一次：

- 以根套件的 `LoadEnvironmentView` 與 `contract.Resolve`，依各 stack 的參數檔求出 API Gateway 模板在該環境有效的 `Fn::ImportValue`，以及三個提供方模板在該環境有效的 `Outputs` 匯出名稱。
- 再逐環境比對：只在測試環境匯入的名稱，不會因為正式環境沒有匯出而讓測試失敗；正式環境匯入卻沒有匯出的名稱仍然失敗。
- 某個 `Condition` 或匯入名稱在某個環境求值不出來時，檢查失敗並列出模板與項目名稱，不略過。

`conditionalImportProblems` 與它的樣本測試 `TestConditionalImportProblems` 依新的比對方式改寫或移除。目前沒有任何輸出帶 `Condition`，所以正式與測試的結果都不變；這項改動是讓之後加入帶條件的輸出時，判斷是正確的。

### 失敗訊息只列名稱，不印原始值

- `unconditionalCheckProblems` 印步驟名稱時經過 `redactDigits`；`TestUnconditionalCheckProblems` 補一個步驟名稱含 12 位數字的案例。
- `checkRegionsEqual` 的訊息只列兩條發版線的名稱，不印區域值；`TestReleaseLineRulesReportDuplicates` 的區域案例斷言訊息不含 `us-east-1`。
- 平台拒絕映像輸入的檢查抽成純函式 `platformImageInputProblems`，只回報輸入名稱；`TestPlatformImageInputProblems` 以含 12 位數字與網址的值斷言訊息不含原值。

### 行為測試補映像輸入與平台略過報告的反例

- **`TestDeployComponentValidateInputsRejectsImageStackMismatch`**：以既有的 `runValidateInputsWithOutput` 實際執行 `Validate inputs`，涵蓋兩種情況，都要失敗並剛好輸出一行 `::error::`：
  - 三個映像輸入都填，卻沒有任何 stack 接收映像。三個都填的案例要給合法的 `IMAGE_SOURCE_PATHS`。
  - 三個都不填，卻有 stack 需要映像。
- **`TestSkipStepReportPlatformParameterFileChange`**：把 `newReportFixture` 參數化（tag 名稱與 `skip_notice_paths`），以下列條件執行 `Report skipped release`：
  - tag 是 `platform-v1.0.0`，之後只有一個 commit 改 `infra/params/prod-api-gateway.json`。
  - 預期 notice 中 `prod-api-gateway.json` 那一行是 1 個 commit，`infra/platform` 與 `infra/params/prod-photo-storage.json` 是 0。

### configure-aws-credentials 升到 v6

`deploy-component.yml`（三條 CD 共用的 deploy job）與 `deploy-test.yml` 的 `aws-actions/configure-aws-credentials@v5` 改成 `@v6`。2026-12-19 確認的事實：

- 最新版是 v6.3.3，`runs.using: node24`。
- v6.0.0 唯一的破壞性變更是改用 Node.js 24，需要 runner v2.327.1 以上，GitHub 代管的 runner 已符合。
- 現在用到的輸入 `role-to-assume`、`aws-region`、`mask-aws-account-id` 都還在。

合約測試以前綴比對 action，不寫死版本，所以看守不用改。釘選方式比照同一批 workflow 的 `actions/checkout@v6`，使用主版號 tag。

### 維運文件的指令區塊改在嚴格模式的子 shell 執行

`infra/README.md` 有 9 個以 `rm -rf "$WORK_DIR"` 結尾的區塊，另有「photo-storage 的匯入」建立 `WORK_DIR` 卻沒有清理。這些區塊都改成：

```bash
(
  set -euo pipefail
  WORK_DIR="$(mktemp -d)"
  trap 'rm -rf "$WORK_DIR"' EXIT
  # 原本的指令
)
```

- 取檔或部署失敗時，子 shell 以失敗的結束狀態結束，暫存目錄照樣清掉。
- 「首次建立 `prod-ai-parser`」的 trap 要涵蓋 `rm` 之後的步驟 4、5。
- 「第一次建立（或刪除後重建）」的 `read -r -p` 在子 shell 裡照常可用。
- 平台緊急回復的替換片段，改成說明替換的是子 shell 裡的哪一行。

實作時有三處例外（tasks 4.1 的實作紀錄，PR #193 審查後寫回這裡）：

- **「photo-storage 的匯入」不包進子 shell**：之後的 `IMPORT` 變更集與套用最終模板都要沿用同一份參數複本，所以 `WORK_DIR` 留在目前的 shell，該節最後加「刪除複本」步驟，以說明文字請操作者在同一個終端機執行 `rm -rf "$WORK_DIR"`。
- **之後的區塊要沿用的 `export` 與變數設定留在子 shell 外**：子 shell 裡設定的值在子 shell 結束後就不見了。
- **平台 `prod-api-gateway` 的緊急回復在取出模板後暫停**：1.3.0 的回復要先手動加回 `DependsOn`，所以取出模板與部署分成兩段，不在同一個子 shell 裡一次做完。

另外三項文件補強：

- **恢復正式節流**（「AI 費用的緊急關閉」）：恢復前先以 `naver-readonly` 執行 `aws cloudformation get-template --stack-name prod-api-gateway`，讀出 `ApiStage` 的 `RouteSettings`，以部署中的值為準，不以工作目錄的模板為準。
- **只重跑 release**（「Backend CD」的失敗處理）：重跑前先核對 stack 目前部署的內容（映像參數的 digest；平台看模板）是否就是那個 run 的 commit，以及 tag 與 Release 是否已經存在；已有後續部署時，依歷史發版處理。Platform CD 與 Web CD 的同類段落改成引用這一段。
- **預覽正式變更集**（三個部署順序章節，以及寫「做法同」的段落）：以 CI 已通過的 head commit 建立乾淨的 worktree（`git worktree add --detach`）執行，並記錄 `git rev-parse HEAD`。PR 分支要先包含最新的 `main`（`git merge-base --is-ancestor` 檢查，沒有就停下來），head commit 的內容才等於 CI 測過的合併結果（PR #193 第三輪審查後補上）。

### spec 文字的修正範圍

依 #81 兩則留言修改 5 份主 spec，並依 Fable 審查多改 1 份，全部寫在 delta spec：

- **`backend-image-packaging`**：「The packaging service serves only package routes and package workers」結尾重複的句子改成引用「The packaging service answers the package routes」。「Package worker downloads images and creates ZIP」的暫存空間情境只寫打包服務的 2048，不寫另外兩支函式的 512，避免之後調整照片函式（#125）時牽動打包的 spec。
- **`backend-api-routes`**：「The photo function keeps collected log entries only for the current invocation」的情境改用照片函式實際會記下的 `job_id`，不再用照片函式不讀的 `Idempotency-Key`。對應的測試 `test_invocation_log_scope.py` 一起改。
- **`backend-photo-extraction`**：「The photo function runs only the extraction worker」寫明不論 `_async_worker` 的值是什麼都交給 `workers.dispatch`，並補 `{"_async_worker": false, "_worker_type": "photos", ...}` 照常執行擷取 worker 的情境與測試。
- **`backend-ai-photo-parser`**：「Python can look up a stable AI extraction result」的「沒有 AI 標記的任務都可讀」限縮成：已完成或已失敗可讀；處理中而且 `expires_at` 不是整數時，依 `backend-job-service` 的狀態查詢規則以任務資料格式錯誤回應。這裡只留引用，不另寫情境。
- **`backend-job-service`**：「The job service answers the job status route」的範例表「Job status responses」補三列沒有 `parser` 的任務（已完成、已失敗、處理中而沒有 `expires_at`）。需求文字不變。
- **`infrastructure-environments`**：「Define no public function URL in the templates」補上 `$default` 路由。

`delivery-pipelines` 新增兩條需求，描述上面兩項 CI 的行為：

- 跨發版線的檢查在對應的 CI 執行：三個 CI 都執行整個 `infra/contract/platform`，而它從 Go 原始碼讀 AI 路徑。
- build job 以 TOML 解析器交叉比對 Python 版號。

測試輔助函式與常數的改名，不影響 spec：

- `test_job_service_writes.py`：`build_regular_job` 改成 `build_job_without_parser`，`CLAIMED_REGULAR_JOB` 改成 `CLAIMED_JOB_WITHOUT_PARSER`。
- `test_job_service.py` 與 `test_resource_routes.py`：`build_regular_job` 帶上 `"parser": "regular"`，`build_regular_job_without_expires_at` 拿掉補 `parser` 的那一行。
- `routes/jobs.py`：`_AI_STATUS_CONFLICT_MESSAGE` 改成 `_STATUS_CONFLICT_MESSAGE`，註解改成不分任務種類，訊息文字不變。

### 版號：後端升 patch，其他線不升版

- **後端**：`apps/backend` 以 `uv version --bump patch` 從 3.0.5 升到 3.0.6。理由是改了打包的程式、`routes/jobs.py`，以及屬於後端部署內容的 `infra/photo-resources.yaml`。打包大型文章從失敗變成成功、錯誤原文改成白話訊息與錯誤代碼，都屬於 #71 的 bug 修正；錯誤代碼附在既有的 `error` 字串裡，API 的欄位不變。
- **其他線不升版**：平台、Go 與 Web 只改了 workflow、合約測試與文件，沒動它們的部署內容。依專案規則「只改 workflow、沒動元件原始碼時不升版」。合併後 Platform CD 與 Backend Go CD 若被觸發，會照常略過。

### 合併門檻

#81 的前身 PR #78 的 AI 審查跑了十多輪沒有收斂，這個 change 的 PR 範圍又更大。開 PR 前先定好合併門檻：

- 只修 🟡 以上，以及文件寫錯事實的 🟢。
- 看守再加強、措辭、測試覆蓋這類建議，記進後續 issue，在討論串回覆後 resolve。
- 同一類意見連續兩輪沒有減少時，回報使用者，由使用者決定是否結束審查循環。

### 演練與上線

**演練**（測試環境，合併前）：

- **部署**：
  - 以 Deploy Test 部署分支的映像，結束後執行 `gh workflow disable deploy-test.yml`。Deploy Test 只能從 `main` 執行，用的是 `main` 上的 workflow，所以演練驗證不到分支上 `deploy-test.yml` 的 v6（見 Risks）。
  - Deploy Test 一律使用 `main` 的模板，所以接著以 `naver-test-deployer` 用分支的 `infra/photo-resources.yaml` 與 `infra/params/test-photo-resources.json` 建立變更集並執行，`PythonImageUri` 與兩個服務的映像沿用剛部署的值。
  - 預期變更集只有 `PackagerFunction`（Modify，`EphemeralStorage`）。
- **操作**：用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成：
  - AI 任務 `b_melda/224502579003`（111 張）的「全部下載」。
  - 一般任務 `edament/224238392216`（23 張）的「全部下載」。
  - ZIP 只存到 scratchpad，以 `unzip -v` 確認項目是 `Stored`、張數與 Web 顯示相同。
- **紀錄**：
  - 每個打包記錄 `file_size`、worker 的 Duration 與 Max Memory Used，和 #71 的 2026-12-18 基準並列：111 張失敗於 13,744 ms／750 MB，23 張 9,286 ms／351 MB。
  - 以 111 張的 `file_size` 除以 Duration 算出每秒處理的位元組數，推算 120 秒內能完成的大小，和暫存空間的上限取小，寫成「目前能打包的上限」。這是推算，不是實測 2 GB 的打包；PR #193 審查後另以合成的 666 張任務實測約 2 GB 的打包並記錄 Max Memory Used，上限改成暫存空間、執行時限與記憶體三者取小（見 tasks 5.2）。
  - 帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。
- **停下來的條件**：推算的上限不到約 2 GB 時，回報使用者，依決策「打包服務的執行時限維持 120 秒，演練量測後再決定」處理，使用者決定前不開 PR。
- **收尾**：演練結束後，以 `main` 的模板把 `test-photo-resources` 改回，或等合併後由下一次 Deploy Test 沿用。在演練任務下方寫明採用哪一個。

**上線後**（正式確認）：

- Backend CD 部署 `backend-v3.0.6` 成功，deploy job 的紀錄沒有 Node.js 20 的棄用 warning。
- 以 `naver-readonly` 確認正式打包服務函式的 `EphemeralStorage` 是 2048 MB。
- 正式送一篇一般任務與一篇 AI 任務並各打包一次，打包服務的日誌群組沒有錯誤，也沒有 `package_failed`。
- Platform CD、Backend Go CD 若在這次合併被觸發，確認它們略過、沒有失敗。v6 的 action 在這兩條線下一次部署時才會實際執行，Deploy Test 也是合併後下一次執行時才會跑到，記在 #81 的結案留言。

## Implementation Contract

**打包的行為**

- 打包 worker 下載完成的每張照片，都直接以 `ZIP_STORED` 寫進打包暫存目錄裡的 `images.zip`，ZIP 內的項目依相簿順序。從開始下載到上傳，暫存目錄裡只會有 `images.zip`。
- 打包服務函式的 `EphemeralStorage.Size` 是 `2048`，`Timeout` 維持 `120`。
- 讀到任務之後才發生的非預期失敗，例如寫 ZIP 時空間不足、上傳失敗、`IMAGE_HOSTS` 無法使用：
  - 打包文件變成 `failed`，`error` 逐字是 `打包時發生錯誤，請稍後再試。（錯誤代碼：<代碼數值>）`，代碼依決策「打包的非預期失敗改寫固定訊息與錯誤代碼」的表判斷。
  - 標準輸出有剛好一行 `package_failed`，帶 `package_id`、`job_id`、`error_type`、`error_code`（整數）與 `error_meaning`，不帶例外原文。打包 log 也有這一筆。
  - `error` 不含例外的說明，也不含 `Errno`。
- 既有的失敗訊息都不變：`原始任務不存在或無結果`、拒絕訊息、`沒有可打包的圖片`、`所有圖片下載失敗`、`_JOB_UNAVAILABLE_MESSAGE`、忙碌與格式錯誤。

**打包的介面**

- **`fetcher.download_images`**：不再收 `tmp_dir`，改收寫入函式 `write_image(filename: str, content: bytes) -> None`。
  - 每批的 `gather` 結束後，依相簿順序對每張成功下載的照片呼叫一次，呼叫完就不再持有這一批的內容，最後回傳已寫入的檔名列表。
  - 其餘參數 `image_hosts`、`client_factory`、`album_positions`、`log_fields` 與主機檢查都不變。
  - `write_image` 拋出的例外不吞下，直接往外拋。
- **`fetcher._download_one`**：改成回傳圖片內容（`bytes`），不寫檔。
- **`fetcher.get_image_hosts`**：設定無法使用時拋 `ImageHostsConfigurationError`（`ValueError` 的子類別）。
- **`packager.archive`**：以 ZIP 寫入物件取代 `write_zip(zip_path, files)`。它以 `ZIP_STORED` 開啟 `zip_path`，提供 `add(filename, content)`，可以用 `with` 自動關閉；關閉後由它提供 ZIP 檔的大小（位元組），`os.path.getsize` 留在 `archive` 裡，worker 不自己量。名稱由實作決定，tasks 以「ZIP 寫入物件」稱呼。
- **`packager.error_codes`**：`PackagingErrorCode`、`classify_packaging_error`、`packaging_error_meaning`，如決策所述。

**CI 與文件的行為**

- `cd infra/contract && go test -race -count=1 ./...` 通過，而且 Decisions 列出的每個新測試，在對應的修正之前先失敗：反例被抓到，或訊息含原值。
- `infra/contract/platform` 的 AI 路由檢查用的是從 `apps/backend-go/http.go` 讀到的 `agentPhotoPath`；`grep -rn '"/api/photos/agent"' infra/contract/platform` 只剩樣本測試裡的字串。
- Backend CI 與 Backend Go CI 的合約測試指令含 `./platform`。Platform CI 的指令與 job 不變。
- `deploy-component.yml` 的 build job 有 `Cross-check pyproject version with tomllib` 步驟，以 `python3 -I -c` 讀版號，位置與寫法如決策所述。
- `.github/workflows/` 沒有任何 `aws-actions/configure-aws-credentials@v5`。
- `infra/README.md` 沒有以 `rm -rf "$WORK_DIR"` 結尾、卻沒有 `set -euo pipefail` 與 `trap` 的指令區塊。以 `grep -n 'rm -rf "$WORK_DIR"' infra/README.md` 列出的每一處，都要位在 `trap` 裡或說明文字裡；「photo-storage 的匯入」的「刪除複本」步驟屬於說明文字（見決策「維運文件的指令區塊改在嚴格模式的子 shell 執行」的三處例外）。

**驗收**

- `apps/backend` 的 unittest 與 `ruff check`、`ruff format --check` 在 devcontainer 通過。
- `apps/backend-go` 的 `go test -race -count=1 ./...` 通過。
- `infra/contract` 的測試、gofmt 與 cfn-lint 通過。
- 測試環境演練與正式確認的紀錄寫在 tasks，包含推算的打包上限。
- `spectra validate stream-package-zip-and-ci-followups` 通過。

**範圍**

- 在範圍內：Decisions 列出的每一項。
- 不在範圍內：Non-Goals 列出的項目；`web-cd.yml` 的 sed 讀法；Web 的顯示方式；打包服務的 `Timeout`（除非演練後使用者決定調整）；#125、#142、#132–#134、#139。

## Risks / Trade-offs

- [ZIP 內的照片一批結束才寫入，同一批的 8 張在記憶體停留得比以前久] → 現在也是整張讀進記憶體，峰值預期相近（估計）；介面約定每批寫完就釋放，避免峰值變成 16 張。演練記錄 Max Memory Used，接近 2048 MB 時另開 issue。2026-12-19 的補量測（PR #193 審查後）：約 2 GB 的打包（666 張，1,980,158,106 bytes）Max Memory Used 是 2037 MB，貼近 2048 MB 但函式沒有被停掉，推測包含可回收的頁面快取，所以另開 issue（tasks 5.5）。真的用完記憶體時，行程被直接停掉，最外層的錯誤處理不會執行：打包停在 `processing`，沒有 `package_failed`，也沒有錯誤代碼 `1001`，Lambda 再重試兩次。
- [`ZIP_STORED` 讓 ZIP 比現在稍大，下載時間稍長] → JPEG 本來就壓不小，差異預期很小（估計）。演練記錄 `file_size`，和 2026-12-18 的 23 張基準 82,847,249 bytes 比較。
- [大型打包可能先撞到 120 秒的執行時限] → 逾時時最外層的錯誤處理不會執行，打包文件停在 `processing`；沒有 `EventInvokeConfig`，Lambda 再重試兩次；使用者要等 Web 輪詢 200 次、每次 3 秒，約 10 分鐘才看到逾時，看不到白話訊息。這次以演練推算上限，不到約 2 GB 時由使用者決定調整時限或下修目標；逾時時的行為本身不在這次處理。
- [照片總大小超過上限的文章仍會失敗] → 暫存空間不足時，使用者看到白話訊息與錯誤代碼 `1001`；正式日誌的 `package_failed` 出現 `1001` 時再評估調到 10240 MB。
- [空間不足時訊息寫「請稍後再試」，重試也沒用] → 使用者選擇維持同一句，以錯誤代碼區分；使用者回報代碼時，開發者可以建議分批選取。
- [打包服務的暫存空間變大後，費用或冷啟動改變] → 費用依決策「打包服務的暫存空間調到 2048 MB」的估算，每月不到 0.01 美元；冷啟動預期不受影響，這是估計，上線後比較一週的 Init Duration 與 Duration。
- [`infra/contract/platform` 讀 Go 原始碼，Go 端改寫常數時檢查失敗] → 這是預期的保護；錯誤訊息寫明讀的是哪個檔案的哪個常數，以及要怎麼改。Go 處理器改名或把路徑改成組合出來的值時，要一起改讀取方式。
- [Backend CI 與 Backend Go CI 跑整個 `platform`，平台本身的檢查失敗也會擋住它們] → 先接受；出現誤擋時拆出獨立的跨線套件（Non-Goals）。
- [`configure-aws-credentials@v6` 在三條 CD 與 Deploy Test 的第一次執行才真的驗證] → Backend CD 在這次合併就會執行；Deploy Test 只能從 `main` 執行（test environment 只允許 `main` 部署，2026-12-19 演練時確認），演練用的是 `main` 上仍是 v5 的 workflow，所以 Deploy Test 與 Platform CD、Backend Go CD 都在合併後下一次執行時確認，失敗時可回到 `@v5`，部署前的步驟都沒有副作用。
- [只改 workflow 的 sed 時 Backend CI 不會觸發] → 版號交叉比對放在 build job，每次 CD 都執行，不依賴 CI 的觸發。
- [CI 看守的新規則誤擋現有 workflow] → 每個新規則先對 `main` 現有的 workflow 執行，確認沒有誤判再加反例；誤判時調整規則，不改 workflow。
- [PR 範圍大，AI 審查不收斂] → 依決策「合併門檻」處理。
- [`test_job_service.py` 與 `test_resource_routes.py` 的 `build_regular_job` 帶上 `parser` 後，原本依賴「沒有 parser」的案例改變行為] → 改完跑完整測試；需要「沒有 parser」的案例改用明確的輔助函式，不在 spec 層面改變任何行為。

## Migration Plan

1. 分支完成所有任務，本機與 devcontainer 驗證通過。
2. 演練：依決策「演練與上線」部署到測試環境並記錄，推算打包上限；不到約 2 GB 時先由使用者決定。
3. 開 PR，等 Backend CI、Backend Go CI、Platform CI、Infra CI、Web CI 與 PR AI Review，依合併門檻處理審查意見，squash 合併。
4. 合併後：
   - Backend CD 部署 `backend-v3.0.6`，Platform CD 與 Backend Go CD 略過。
   - 依決策「演練與上線」做正式確認。
5. 首次正式部署在更新 stack 之前失敗時（例如 v6 的 action 取不到憑證，或版號交叉比對步驟有錯）：
   - 這時 stack 沒有變動，`backend-v3.0.6` 的 tag 也還沒建立。
   - 不要重跑失敗的 run：重跑用的是原本 commit 的 workflow 檔，修正不會生效。
   - 修正 PR 除了 `deploy-component.yml`，還要改到 Backend CI paths 內的檔案（例如 `apps/backend/tests/` 底下對應的測試或說明），否則合併後不會觸發 Backend CI，也就不會觸發 Backend CD；手動執行 Backend CI 也不會觸發 Backend CD。
   - 修正合併後，新的 Backend CD run 以同一個 3.0.6 部署，因為這個版號還沒有 tag，不需要再 bump。
6. 回復：
   - 打包有問題時，依 `infra/README.md` 的「緊急回復（Python）」回到 `backend-v3.0.5` 的模板與映像，暫存空間一起回到 512 MB。
   - workflow 或合約測試的問題以新的 PR 修正，不影響已部署的資源。
