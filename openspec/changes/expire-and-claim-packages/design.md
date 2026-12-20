## Context

#195 與 #194 是 change `stream-package-zip-and-ci-followups`（後端 3.0.6）刻意留下的兩項：

- 該 change 的 Non-Goals「**不改打包逾時時的行為**：逾時時打包停在 `processing`、Lambda 再重試兩次的現況，記在 Risks，不在這次處理」，以及 Risks「大型打包可能先撞到 120 秒的執行時限」，記錄了逾時時最外層的錯誤處理不會執行、Web 約 10 分鐘才顯示逾時。
- 同一個 change 的 Risks「ZIP 內的照片一批結束才寫入」記錄約 2 GB 的打包 Max Memory Used 2037 MB，並寫明「真的用完記憶體時，行程被直接停掉，最外層的錯誤處理不會執行：打包停在 `processing`」。

**打包的現況**（`apps/backend/src/packager/`，`main` 的 `dce23dc`）

- `packager.service.request_package` 以 `repository.create_package` 寫入打包文件 `packages/{package_id}/{package_id}_results.json`（`package_id`、`status: "processing"`、`job_id`、`indices`、`cache_key`、`result: null`、`created_at`）與快取索引，再以 `workers.invoke_async` 非同步呼叫自己（`InvocationType: "Event"`）執行打包 worker。
- `packager.service.get_status` 以 `repository.get_package` 讀打包文件後原樣回答，`processing` 永遠回 `processing`。
- `packager.worker.handle_package_worker` 先清空 log，再進入最外層的 `try`／`except Exception`／`finally`：不看打包文件的狀態，直接向任務服務取任務、下載、寫 ZIP、上傳；結果都經 `repository.update_package` 寫入，它讀出整份文件、改完整份寫回，不比對 ETag。打包文件不存在時 `update_package` 什麼都不做，但 worker 照樣下載並保存打包 log。
- 最外層的 `except Exception` 依錯誤代碼表（`packager.error_codes`，1000–1003）寫入固定訊息加代碼，並印一行 `package_failed`；`finally` 保存打包 log。Lambda 停掉呼叫時兩者都不會執行。`handle_package_worker` 的 docstring、任務服務被節流那一段的註解與保存打包 log 失敗那一段的註解，都以「打包文件沒有期限」或「Lambda 重試會把整個打包重做一遍」解釋為什麼不讓例外往外拋，這次之後這兩個理由不再成立。
- `storage.s3` 已有 `read_json_with_etag`、`write_json_if_match` 與 `ConditionalWriteConflict`，任務服務的 `jobs.repository` 以 `ConditionalWriteConflict = s3.ConditionalWriteConflict` 轉出給 `jobs.service` 使用。`storage.s3` 的 S3 client 沒有自訂重試設定，用 botocore 的預設重試：條件寫入其實已經寫進 S3、但回應逾時或連線中斷時，SDK 會重送同一個請求，這時 ETag 已經被自己改掉，重送得到 412。
- 模板（`infra/photo-resources.yaml`）的 `PackagerFunction` 是記憶體 2048 MB、`Timeout: 120`、`EphemeralStorage.Size: 2048`、`Architectures: x86_64`，沒有 `EventInvokeConfig`，也沒有保留並行數。`infra/contract/shared` 的 `TestPackagerFunctionSettings` 把 `Timeout` 固定成 `120`。
- 兩個 CloudFormation 執行角色的 Lambda 動作都沒有 `lambda:PutFunctionEventInvokeConfig`（2026-12-20 在 `dce23dc` 確認，`infra/account-bootstrap.yaml` 全檔沒有這個動作）：`naver-cfn-exec-prod` 的 `ManageProdFunction`（只涵蓋照片函式）與 `ManageProdPrefixedFunctions`（涵蓋 `prod-photo-resources-*`，打包服務在這裡），以及 `naver-cfn-exec-test` 的 `ManageTestFunctions`。
- Web（`apps/web/src/lib/stores/use-download-store.ts`）每 3 秒輪詢一次、最多 200 次；`failed` 時原樣顯示後端的 `error`，HTTP 500 的失敗打包也照 `status` 處理（`web-download-flow` 的「Poll packaging status until completion」）。
- Deploy Test 目前是啟用的；`infra/README.md` 的慣例是演練前以 `gh workflow disable deploy-test.yml` 暫停，避免演練到一半被別的部署蓋掉，合併後再 `gh workflow enable deploy-test.yml` 並以 Deploy Test 部署 `main`。

**可以比照的既有做法**

- 任務的期限與收斂：change `expire-and-clean-regular-extraction` 的決策「逾期收斂沿用 AI 任務的條件寫入，規則放在 jobs.service」——讀取時取得 ETag、以條件寫入 `failed`、被搶先就重讀重判，最多 3 次；理由是規則放在服務層才能讓狀態查詢與其他入口共用。
- 認領：`photo-jobs` 的「Each photo job runs its extraction at most once」與 `jobs.service.claim`——每次執行產生新的認領代號，同一個事件再次送達時得到 `already_claimed` 就結束；認領欄位是 `worker_claimed_at`、`worker_claim_token`、`worker_request_id`。`jobs.service.claim` 另有「已認領而且代號就是這次的，回已保存的任務、不寫入」的分支，擷取 worker 在認領結果不明時，就靠它以同一個代號再認領一次。
- 讓重試無害：change `expire-and-clean-regular-extraction` 的決策「worker 開始前先檢查任務，重試不會蓋掉已結束的任務」；change `move-package-logs-to-packages` 的 Non-Goals 記「不在打包 worker 開始時加上『打包已結束就略過』的檢查。這能讓 Lambda 重試變得無害，但改的是重試的整體行為，超出這次範圍」，那是該 change 的範圍限制，這次補上。

**#194 的量測**（2026-12-20，本機容器，aarch64，實測，數字見 proposal）：Python 行程最高 362.7 MiB，約 2 GB 打包時 cgroup 最高用量 2012.2 MiB 中頁面快取佔 1,893 MiB；1 GiB 上限的容器照樣完成約 2 GB 的打包，沒有被停掉。

**使用者的決定**（2026-12-20）：期限 180 秒；接受「Lambda 仍送出重試，但重試在認領時就結束」，`EventInvokeConfig` 另開 #203，之後在那裡替所有非同步呼叫的函式統一設定；這次不做 worker 依剩餘時間提早結束；不採用每批手動回收，只記在 #194 的留言；測試環境驗收留到 apply，每一步先問。Opus 審查的 18 項全部採用，已併入下面的決策與 tasks。

## Goals / Non-Goals

**Goals:**

- 打包被 Lambda 停掉（執行時限、記憶體用完、執行環境當掉），或事件根本沒有執行時，打包最晚在期限之後第一次查詢狀態時變成 `failed`，訊息是固定句加錯誤代碼 `1004`，日誌有一行 `package_failed`。
- Lambda 對被停掉的呼叫所做的重試，以及重複送達的同一個事件，都不再下載、寫 ZIP 或上傳。
- 收斂與 worker 的寫入不會互相覆蓋：期限之後不會出現 `completed`，已收斂的失敗不會被晚到的結果改掉；同一次執行自己的寫入被 SDK 重送時，不會把自己判成失敗。
- #194 以量測結論關閉，不改程式。

**Non-Goals:**

- **不設定 `EventInvokeConfig`**：理由見決策「不設定 EventInvokeConfig」，之後由 #203 替所有非同步呼叫的函式統一設定。這次 Lambda 仍會送出重試，只是重試在認領時就結束。
- **worker 不依 Lambda 剩餘時間提早結束**：理由見決策「worker 不依剩餘時間提早結束」。
- **不改打包服務的記憶體、執行時限與暫存空間**：維持 2048 MB、120 秒、2048 MB。量測顯示記憶體不是瓶頸（#194）；change `stream-package-zip-and-ci-followups` 的決策「打包服務的執行時限維持 120 秒，演練量測後再決定」的量測結果是約 2 GB 在 49.4 秒內完成，沒有調整的理由。
- **不降低 Python 行程的記憶體**：每批結束後手動回收循環參照可以把約 2 GB 打包的行程最高水位從 362.7 MiB 降到 97.7 MiB（實測），但 Lambda 回報的數字主要是頁面快取，降不下來，行程本身也離上限很遠，不值得多一段程式。使用者 2026-12-20 確認不採用，只記在 #194 的結案留言。
- **不改 Web**：Web 原樣顯示收斂後的 `error`，不必改；輪詢 200 次（約 10 分鐘）的上限保留，當作狀態查詢本身一直失敗時的最後防線。縮短它是 Web 發版線的另一個改動，這次不做；Web 的取消（#34）也不在範圍。
- **不處理期限之前就已經停在 `processing`、沒有 `expires_at` 的舊打包文件**：見決策「沒有整數 expires_at 的打包不收斂」。
- **不改快取規則**：快取只重用 `completed` 的打包（`_find_reusable_package`），收斂成 `failed` 的打包不會被重用，使用者重新打包會建立新的打包。
- **不改 worker 寫入結果時遇到 S3 錯誤的處理**：認領之後，寫入結果遇到條件衝突以外的 S3 錯誤，仍由最外層的 `except` 當成非預期失敗處理（和現在相同）；這次只把認領放到那段處理之外。

## Decisions

### 三種做法的比較

#195 列了三種做法。逐一比較如下：

| 做法 | 能不能讓停住的打包變成失敗 | 能不能避免重試重做 | 代價 |
| --- | --- | --- | --- |
| 甲：`EventInvokeConfig`（`MaximumRetryAttempts: 0` 或縮短 `MaximumEventAgeInSeconds`） | 不能：被停掉的打包照樣停在 `processing`，Web 照樣等約 10 分鐘 | 能，限 Lambda 的重試；擋不住同一個事件重複送達（非同步呼叫是至少送達一次） | 兩個執行角色沒有 `lambda:PutFunctionEventInvokeConfig`，要先改 `infra/account-bootstrap.yaml`，由帳戶擁有者以暫時啟用的 `naver-prod-deployer` 在本機部署（另一條發版線，而且是帳戶管理等級的操作），才能部署這個模板 |
| 乙：打包文件加期限，狀態查詢收斂逾期的 `processing` | 能，涵蓋所有被停掉的原因（時限、記憶體、當掉、事件遺失、重試用完被丟棄） | 單獨使用不能；搭配開始時的認領（決策「worker 開始時以條件寫入認領打包」）就能 | 多一個欄位、狀態查詢多一次條件寫入；worker 的寫入要改成條件寫入，避免和收斂互相覆蓋 |
| 丙：worker 依 Lambda 剩餘時間提早結束並寫入失敗 | 只涵蓋執行時限；記憶體用完、當掉不涵蓋；上傳是阻塞的 boto3 呼叫，要另開計時執行緒才能在上傳卡住時寫入 | 不能：重試照樣從頭執行 | 比照擷取 worker 的計時器與寫回權，程式最多 |

選擇乙，加上開始時的認領與條件寫入；不做甲與丙（使用者 2026-12-20 確認）。甲由 #203 另外處理，那時乙的期限、收斂與認領仍然需要（#203 的「和 #195 的關係」）。理由分別寫在下面的決策。

### 打包文件加上 180 秒的期限 expires_at

`request_package` 建立打包文件時多寫一個欄位 `expires_at`，值是 `created_at` 加 `PACKAGE_LIFETIME_SECONDS`（180）。常數放在 `packager.service`（打包規則），`repository.create_package` 改成收下呼叫端算好的 `created_at` 與 `expires_at`，自己不再取時間。

- 180 秒 = 執行時限 120 秒 + 60 秒餘裕。餘裕給非同步事件排隊等待執行的時間與寫入的時間。排隊時間平常是毫秒等級，這是估計；測試環境驗收時以 `worker_claimed_at` 減 `created_at` 記錄實際值。
- 使用者最晚約在建立後 180 秒加一次輪詢（3 秒）看到失敗，原本是約 10 分鐘。
- 期限和執行時限的關係由合約測試看守，見決策「期限與執行時限由合約測試綁在一起」。
- 使用者 2026-12-20 確認用 180 秒。

替代方案：

- **不存欄位，以 `created_at` 加常數推算**：沒有新欄位，舊文件也能收斂。不採用：維運讀打包文件時看不到期限，期限規則改了會回頭影響處理中的打包；任務文件也是存 `expires_at`，兩者一致比較好讀。
- **150 秒**：使用者早 30 秒看到失敗，但排隊餘裕只剩 30 秒。目前沒有排隊時間的量測，先用 60 秒的餘裕。

### 狀態查詢收斂逾期的打包，錯誤代碼 1004

`packager.service.get_status` 改成以 `repository.read_package_with_etag` 讀打包文件。讀到 `status` 是 `processing`、`expires_at` 是整數（布林值不算）、現在時間（`int(time.time())`）大於等於 `expires_at` 時：

- 以 `repository.write_package_if_match` 條件寫入：`status: "failed"`、`result: {"error": "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"}`、`updated_at: <現在時間>`，其他欄位（含認領欄位）原樣保留。
- 寫入成功後以 `helper.log_event` 印剛好一行 `{"event": "package_failed", "package_id": ..., "job_id": ..., "error_type": "PackageDeadlineExceeded", "error_code": 1004, "error_meaning": "打包沒有在期限內完成"}`，不受 `DEBUG_MODE` 影響。`error_type` 在這裡是固定字串（沒有例外），沿用 `package_failed` 是為了讓維運以同一個查詢看到所有打包失敗。
- 回答收斂之後的狀態（HTTP 500 與上面的 `error`，和其他失敗的打包相同）。
- 寫入被搶先（`ConditionalWriteConflict`）就重讀重判，最多 3 次（比照 `jobs.service` 的 `_WRITE_ATTEMPTS`）。重讀到的通常已是 worker 寫入的結果，照它回答。3 次都被搶先時不拋錯，回答最後一次讀到的狀態，下一次輪詢會再試。和 `jobs.service.get` 不同（它回 503）：打包狀態查詢由 Web 每 3 秒輪詢，回答 `processing` 不會造成錯誤的結果，不必讓使用者看到錯誤。
- 錯誤代碼表 `packager.error_codes` 新增 `DEADLINE_EXCEEDED = 1004`，意思是 `打包沒有在期限內完成`。固定句與代碼組成訊息的寫法從 `packager.worker` 搬到 `packager.error_codes`（例如 `packaging_failure_message(code_value)`），worker 與收斂共用。

訊息沿用固定句加代碼，是延續使用者在 change `stream-package-zip-and-ci-followups` 的決策「打包的非預期失敗改寫固定訊息與錯誤代碼」的選擇：「空間不足另寫一句請使用者少選幾張」被否決，改以錯誤代碼區分。

替代方案：

- **另寫一句「打包逾時」訊息**：理由同上，不採用。
- **在 `POST /api/packages` 也收斂**：建立打包只重用 `completed` 的打包，不會回答逾期的 `processing`，不需要。

### 沒有整數 expires_at 的打包不收斂

`expires_at` 缺少、不是整數或是布林值的 `processing` 打包，狀態查詢照舊回答 `processing`，worker 認領與寫入結果時也不判斷期限，照常認領、打包並寫入結果。

- 這只會是 3.1.0 部署前建立、部署時還在處理中的打包。`packages/` 的生命週期規則 1 天後刪除（change `prod-photo-bucket-retention` 的決策「packages/ 在兩個環境都 1 天到期」），部署一天後就不會再有這種文件。
- 和任務不同：change `remove-legacy-job-branches` 的決策「期限規則不分任務種類，缺整數 expires_at 一律是資料格式錯誤」是在舊任務已經刪光之後才收緊。打包若比照，部署當下還在處理中的打包查詢狀態時會得到格式錯誤，所以不比照。這個決策只適用打包，不改任務的規則。

### worker 開始時以條件寫入認領打包

`handle_package_worker` 在向任務服務取任務之前，先呼叫 `packager.service.claim_package(package_id, *, claim_token, request_id)`：

- `claim_token` 是這次執行新產生的小寫 UUID 第 4 版；`request_id` 是 `context.aws_request_id`（context 沒有這個屬性時是 `None`），另外記錄，不當成認領代號。Lambda 重試同一個事件時 request id 可能相同，所以不能拿來判斷是不是同一次執行（比照 `jobs.service.claim` 的說明）。
- 判斷順序固定，回傳 `packager.service.PackageClaimOutcome`（`StrEnum`）：
  1. 打包文件不存在 → `package_not_found`
  2. `status` 不是 `processing` → `not_processing`
  3. `expires_at` 是整數而且已到期限 → 以決策「狀態查詢收斂逾期的打包，錯誤代碼 1004」的同一段收斂寫入失敗並印 `package_failed`，再回 `deadline_passed`
  4. `worker_claimed_at` 已經有值：`worker_claim_token` 就是這次的代號 → `claimed`，不再寫入（見決策「同一個認領代號已經寫入的認領與結果，視為成功」）；不是 → `already_claimed`
  5. 其餘以條件寫入 `worker_claimed_at`（現在時間）、`worker_claim_token`、`worker_request_id`、`updated_at`，成功回 `claimed`
  - 被搶先就重讀重判，最多 3 次；用完回 `claim_conflict`。
- 結果不是 `claimed` 時，worker 以 `helper.log_event` 印剛好一行 `{"event": "package_worker_skipped", "package_id": ..., "job_id": ..., "reason": <結果的值>}`，不受 `DEBUG_MODE` 影響，然後結束：不呼叫任務服務、不下載、不寫 ZIP、不寫打包文件（第 3 種的收斂除外）、**不保存打包 log**。不保存 log 是比照 change `expire-and-clean-regular-extraction` 的決策「worker 開始前先檢查任務，重試不會蓋掉已結束的任務」的取代紀錄：略過時寫 log，會把前一次執行留下的 log 換成只有「略過」一行。
- 認領放在最外層錯誤處理之外，見決策「認領在 worker 的錯誤處理之外，S3 的錯誤交給 Lambda 重試」。
- 被停掉之後的 Lambda 重試看到 `worker_claimed_at` 已有值、代號不是自己的，回 `already_claimed`；重複送達的事件也一樣。重試正常結束，Lambda 不會再重試。打包由期限收斂。
- 打包文件不存在時，以前會照樣取任務、下載並保存打包 log（`backend-image-packaging` 的情境「Leave a missing package state uncreated」）；現在什麼都不寫，這個情境跟著修改。

替代方案：

- **只檢查狀態不是 `processing` 或已過期限，不認領**：重試在期限之前開始時（例如記憶體用完而在第 30 秒被停掉），仍會從頭下載。靠 Lambda 重試的間隔（AWS 文件寫約 1 分鐘與 2 分鐘，沒有實測）才能讓重試落在期限之後，不可靠。
- **以 request id 當認領代號**：重試的 request id 可能相同，會把重試當成同一次執行而重做。

### 同一個認領代號已經寫入的認領與結果，視為成功

認領與寫入結果都是條件寫入，而 `storage.s3` 的 client 用 botocore 的預設重試：第一次寫入其實已經寫進 S3、但回應逾時或連線中斷時，SDK 重送同一個請求，ETag 已經被自己改掉，重送得到 412（`ConditionalWriteConflict`），重讀後看到的是自己剛寫入的內容。

- **認領**：判斷順序第 4 步，`worker_claim_token` 就是這次的代號時回 `claimed`、不再寫入，worker 照常繼續。不這樣做的話，這次執行會把自己判成 `already_claimed` 而結束，Lambda 不會重試，打包只能等 180 秒後收斂成 `1004`。比照 `jobs.service.claim` 的同名分支。
- **結果**：`store_worker_result` 的判斷順序第 2 步，`status` 已不是 `processing`，但 `worker_claim_token` 是這次的代號、而且保存的 `status` 與 `result` 和這次要寫的相同時，回 `stored`、不再寫入。不這樣做的話，已經寫入的 `completed` 會被誤印一行 `package_result_ignored`（`not_processing`），維運會以為結果被丟掉。
- 比對 `result` 用整個物件相等：同一次執行要寫的 `result` 是同一個物件（包括預先簽名的 `download_url`），相等就代表是自己寫的。

替代方案：替 `storage.s3` 的 client 關掉 SDK 的重試。不採用：會影響所有 S3 讀寫，連線偶發的錯誤反而更容易讓打包失敗。

### 認領在 worker 的錯誤處理之外，S3 的錯誤交給 Lambda 重試

`handle_package_worker` 清空 log 之後、進入最外層的 `try`／`except Exception`／`finally` 之前先認領：

- 沒有認領到時直接結束，`finally` 不會執行，所以不會保存打包 log（需求「Package worker logs are stored under the package prefix」的「A run that does not claim the package SHALL NOT store a package log」）。
- 認領時讀寫打包文件遇到條件衝突以外的例外（例如 S3 的 `SlowDown`、HTTP 500），讓例外往外拋，這次呼叫以錯誤結束，交給 Lambda 重試：不印 `package_failed`、不保存打包 log、不呼叫任務服務。這時還沒有認領、也還沒做任何事，重試是安全的；重試開始時若已過期限，會在認領時以 `deadline_passed` 收斂。
- 放在最外層 `try` 之內的話，這種例外會被 `except Exception` 當成非預期失敗：印 `package_failed`（1000），之後寫入失敗會因為沒有認領而以 `claim_mismatch` 被略過，保存 log 後正常結束；Lambda 不會重試，打包只能等期限收斂，而日誌又多了一行誤導的 `package_failed`。

### worker 的結果以條件寫入，晚到的結果不覆蓋

worker 認領之後的每一個結束結果（取任務失敗的各種訊息、`沒有可打包的圖片`、`所有圖片下載失敗`、非預期失敗的固定句加代碼、`completed`）都改經 `packager.service.store_worker_result(package_id, *, claim_token, status, result)` 寫入，不再呼叫 `repository.update_package`（之後沒有呼叫者，刪除）。

- 判斷順序固定，回傳 `packager.service.PackageResultOutcome`（`StrEnum`）：
  1. 打包文件不存在 → `package_not_found`
  2. `status` 不是 `processing`：`worker_claim_token` 是這次的代號、而且保存的 `status` 與 `result` 和這次要寫的相同 → `stored`，不再寫入（見決策「同一個認領代號已經寫入的認領與結果，視為成功」）；否則 → `not_processing`（已收斂或已有結果的打包一律不覆蓋）
  3. `worker_claim_token` 和這次的代號不同 → `claim_mismatch`
  4. `expires_at` 是整數而且已到期限 → 收斂成 `1004` 的失敗（同上，印 `package_failed`），回 `deadline_passed`
  5. 其餘以條件寫入 `status`、`result`、`updated_at`，成功回 `stored`
  - 被搶先就重讀重判，最多 3 次；用完回 `write_conflict`。
- 結果不是 `stored` 時，worker 以 `helper.log_event` 印剛好一行 `{"event": "package_result_ignored", "package_id": ..., "job_id": ..., "status": <想寫入的狀態>, "reason": <結果的值>}`。之後照常保存打包 log（這次執行已經認領，log 屬於它）。
- 非預期失敗時 `package_failed` 照舊先印、再寫入，所以寫入被略過時兩行都會出現。非預期失敗發生在期限之後時，同一個打包會有兩行 `package_failed`：先是真正原因的代碼（例如暫存空間不足的 1001），再是第 4 步收斂時的 1004，另外還有一行 `package_result_ignored`（`deadline_passed`）；使用者看到的是 1004。維運以 `package_failed` 計數時要依 `package_id` 去重，查原因時看同一個 `package_id` 較早的那一行；`apps/backend/CLAUDE.md` 寫明這一點。
- 第 4 種讓「期限之後不會出現 `completed`」成立，不論期限之後有沒有人查詢過狀態。這比照 `jobs.service` 的 `_store_claimed_result`（已到期限就寫入逾時失敗）。
- 上傳到 S3 的 ZIP 在結果被略過時不會被引用，由 `packages/` 的生命週期規則 1 天後刪除。
- 任務服務被節流時「直接標成失敗、不下載」的行為保留，改經 `store_worker_result` 寫入；`handle_package_worker` 的 docstring 與相關註解改成新的理由：讓例外往外拋的話，Lambda 的重試只會在認領時得到 `already_claimed` 而結束，打包要等期限才收斂，直接寫入失敗能讓使用者馬上看到忙碌訊息。

替代方案：期限之後仍寫入 `completed`（使用者拿得到 ZIP）。不採用：結果會取決於期限之後、寫入之前有沒有人查詢過狀態，使用者可能先看到失敗、重整後又看到完成。

### 不設定 EventInvokeConfig

這次維持模板不設定 `EventInvokeConfig`，只在 `PackagerFunction` 的註解寫明原因（被停掉之後的重試由認領擋下）並指向 #203。使用者 2026-12-20 確認接受「Lambda 仍送出重試，但重試在認領時就結束」，並另開 #203（`chore(infra): 非同步呼叫的函式改成在模板明確設定 EventInvokeConfig`），之後在那裡替所有會收到非同步事件的函式統一設定。

- 理由一：單獨設定不能讓停住的打包變成失敗（見「三種做法的比較」），#195 的主要問題沒有解決。
- 理由二：認領已經讓重試與重複送達都不會重做，`MaximumRetryAttempts: 0` 能多省的只是一次約百毫秒、只讀一次打包文件的呼叫（估計）。
- 理由三：兩個執行角色沒有 `lambda:PutFunctionEventInvokeConfig`，要先改帳戶基礎模板並在本機部署。這和 change `expire-and-clean-regular-extraction` 的決策「不設定 EventInvokeConfig，不調高暫存空間」的理由相同（該決策也寫了「worker 開始前的檢查已經讓重試無害」）；change `log-ignored-worker-events` 的 Non-Goals「不設定 `EventInvokeConfig`」是那個 change 的範圍限制。
- `MaximumEventAgeInSeconds` 也不設：排隊超過期限才開始執行的事件，會在認領時以 `deadline_passed` 收斂並結束。
- 後續：#203 實作時，以新 change 的 design 用 Supersedes 標明取代這個決策；`PackagerFunction` 的註解換成實際的設定，design 與 spec 裡「被停掉之後 Lambda 會重試，重試在認領時結束」的說明改成「不重試，但仍可能收到重複的事件」。這次的期限、收斂與認領仍然需要（#203 的「和 #195 的關係」）。

### worker 不依剩餘時間提早結束

不比照擷取 worker 的完成期限與計時器（change `expire-and-clean-regular-extraction` 的決策「以背景計時在完成期限前寫回失敗」）。使用者 2026-12-20 確認這次不做。

- 它只涵蓋執行時限；記憶體用完、執行環境當掉仍要靠期限收斂，所以不能取代乙。
- 上傳是阻塞的 boto3 `upload_file`，只在批與批之間檢查剩餘時間擋不住上傳卡住；要涵蓋就要另開計時執行緒，並處理主執行緒與計時器誰負責寫入。
- 能多得到的只有：使用者早約 60 秒以上看到失敗，以及被停掉的那次執行的打包 log。依量測，約 2 GB 的打包 49.4 秒完成，打包的上限由 2 GiB 的暫存空間決定，正常情況不會撞到執行時限。
- 之後若正式日誌常出現 `error_code` 1004 的 `package_failed`，可以在這次的認領與條件寫入之上再加：計時器以 `store_worker_result` 寫入失敗，和收斂不會互相覆蓋。

### 期限與執行時限由合約測試綁在一起

新增 `infra/contract/shared/package_lifetime_test.go`（Backend CI 執行 `infra/contract` 的 `./shared`，觸發路徑含 `apps/backend/**` 與 `infra/photo-resources.yaml`），測試函式命名為 `TestPackageLifetimeOutlastsPackagerTimeout`：

- 讀 `apps/backend/src/packager/service.py` 的文字，以一行 `PACKAGE_LIFETIME_SECONDS = <整數>` 取出期限。找不到這一行、或值不是單一個整數字面值時，以說明要怎麼改的錯誤失敗，不略過。比照 `infra/contract/platform/go_handler_path_test.go` 讀 Go 原始碼常數的做法，Python 原始碼的路徑常數寫在這個測試檔裡。
- 以 `loadPhotoResources` 依測試與正式的參數檔各求一次 `PackagerFunction` 的 `Timeout`，要求期限至少比 `Timeout` 長 60 秒。
- 這樣只調高執行時限、忘了調期限時，Backend CI 會擋下。
- `infra/contract/shared/doc.go` 目前只說這個套件檢查共用模板；比照 `infra/contract/platform/doc.go` 對讀原始碼的測試的說明，補一段：這個測試讀 Python 打包規則的原始碼裡的常數（不執行 Python），兩邊不同步時由 Backend CI 擋下。
- 反向驗證時用 `go test -run TestPackageLifetimeOutlastsPackagerTimeout` 只跑這個測試：把 `Timeout` 暫時改成 130 時，既有的 `TestPackagerFunctionSettings` 也會失敗，一起跑分不出是誰擋下的。

替代方案：在 Python 的測試讀模板。後端沒有 YAML 套件，要像 `test_route_table_template.py` 一樣自己逐行解析；Go 端已有求值後的模板，比較簡單。

### #194 只記錄量測結論，不改程式

依 proposal 的量測：Python 行程最高 362.7 MiB（2048 MiB 的約 18%），Lambda 回報的 2037 MB 主要是頁面快取，頁面快取可回收（1 GiB 上限的容器照樣完成約 2 GB 的打包）。不調整併發數、記憶體，也不加「接近上限就停止下載」的檢查。記憶體真的用完而被停掉時，由期限收斂處理。

- **關閉時機**：這個 change 的 PR 合併後，在 #194 留言並關閉（tasks 7.1）。記憶體真的用完時改由期限收斂，是合併後才成立的事實，所以不在 PR 開出時關閉。
- **留言內容**：量測方法（容器設定、替身、走的路徑、aarch64 與 Lambda 的 x86_64 不同）、三種大小的表、頁面快取與行程用量的拆解、1 GiB 容器的對照、每批手動回收可降到 97.7 MiB 但這次不採用的理由（使用者 2026-12-20 確認）。量測腳本與原始結果只在暫存目錄，會被清掉，所以留言要能獨立讀懂。

### 版號：後端升 minor，模板只改註解

- **後端**：升 minor。理由：使用者看得到的行為改變（被停掉的打包會在約 3 分鐘內變成有錯誤代碼的失敗），屬於 minor。
  - **基準**：開 PR 當時 `origin/main` 上 `apps/backend/pyproject.toml` 的版號（2026-12-20 是 3.0.7，所以目前預期 3.1.0）。
  - **指令**：在 devcontainer 的容器內的 `apps/backend` 執行 `uv version --bump minor`，同時更新 `uv.lock` 記錄的專案版號；不在主機上執行，避免動到主機的 `apps/backend/.venv`。
  - **和平行的 change 撞號**：`fix-go-submission-edge-cases` 也會 bump 後端（patch，預期 3.0.8），它的 design 已寫好「這條線先合併時，它 rebase 後從新版號再 bump patch」。它先合併時，這個分支 rebase 到新的 `origin/main`，`pyproject.toml` 與 `uv.lock` 的衝突一律先取 `main` 的內容，再於容器內重新執行一次 `uv version --bump minor`（例如 3.0.8 → 3.1.0）。
  - **確認**：新版號比 `main` 的版號高一個 minor，也比最新的 `backend-v*` tag 新（根目錄 CLAUDE.md 的「版號管理與發布流程」）；`tests/test_build_config_versions.py` 確認 `pyproject.toml` 與 `uv.lock` 的版號相同。
- **模板**：`infra/photo-resources.yaml` 只在 `PackagerFunction` 的註解加上「不設定 `EventInvokeConfig` 的原因」與 #203，屬性不變。模板屬於後端的部署內容，隨這個版號一起部署；變更集預期沒有任何資源變動。
- **其他線不升版**：Go、平台、Web 都沒有改動。`infra/contract/shared` 的新測試與 `doc.go` 只在 CI 使用，不屬於任何部署內容。

### 演練與上線

**測試環境驗收**（apply 階段；部署或修改任何測試資源之前，每一步都先徵求使用者同意）：

- **部署**：以 Deploy Test 部署分支的映像（Deploy Test 只能從 `main` 執行，以 `main` 上的 workflow 建置指定的 commit，見 change `stream-package-zip-and-ci-followups` 的 tasks 5.2），部署完成後以 `gh workflow disable deploy-test.yml` 暫停 Deploy Test，避免演練到一半被別的部署蓋掉（`infra/README.md` 的慣例）。模板只改註解，不需要另外建立變更集。
- **正常打包**：用 Claude in Chrome 從本機 Web 開發伺服器（指向測試 API）完成一般任務 `edament/224238392216`（23 張）與 AI 任務 `b_melda/224502579003`（111 張）的「全部下載」。以 `naver-readonly` 讀打包文件，確認 `expires_at` 等於 `created_at` 加 180、有三個認領欄位，記錄 `worker_claimed_at` 減 `created_at`。
- **收斂**：以 `naver-test-deployer` 在測試儲存桶放一份 `processing`、`expires_at` 已過的合成打包文件，`GET /api/packages/{package_id}` 回 HTTP 500 與 `打包時發生錯誤，請稍後再試。（錯誤代碼：1004）`，打包服務的日誌群組有剛好一行 `error_code` 1004 的 `package_failed`。實際驗收時使用者改選不放合成文件，改用「被停掉與重試」產生的真實逾期打包驗證這三點（見 tasks 的 6.2）。
- **被停掉與重試**：先打包一個小任務（例如 23 張的一般任務）讓打包服務函式暖機，再以 `naver-test-deployer` 暫時把測試環境打包服務函式的執行時限調短（例如 3 秒，以變更集或函式設定，做法在驗收前和使用者確認），然後打包 111 張的 AI 任務。先暖機的原因：`POST /api/packages` 也在同一支函式執行，而且會同步呼叫任務服務（最多等 15 秒），冷啟動時 3 秒的時限可能讓 POST 本身就逾時。預期：被停掉的那次呼叫在日誌群組的 `REPORT` 行帶 `Status: timeout`（6.3 實測沒有另外印 `Task timed out`）；約 1 分鐘後的重試印 `package_worker_skipped`（`already_claimed`），那次呼叫的 Duration 遠小於 3 秒、沒有下載；建立後 180 秒之後查詢得到 `1004` 的失敗。結束後把執行時限改回 120 秒，並以 `naver-readonly` 確認。
- **紀錄**：每項的結果寫在 tasks 對應任務的下方；帳號 ID、API ID、ARN、預先簽名網址一律遮蔽。

**上線後**（正式確認）：

- Backend CD 部署 `backend-v<新版號>` 成功後，以 `gh workflow enable deploy-test.yml` 恢復 Deploy Test，再以 Deploy Test 部署 `main`（照樣先徵求使用者同意）。
- 正式送一篇一般任務與一篇 AI 任務並各打包一次（AI 任務會產生解析費用，送出前先徵求使用者同意），打包完成；以 `naver-readonly` 確認打包文件有 `expires_at` 與認領欄位；以這兩個 `package_id`、從部署完成到確認為止的時間範圍查打包服務的日誌群組，沒有 `package_failed`、`package_worker_skipped`、`package_result_ignored`（範圍限定在這兩個打包，避免被真實使用者的失敗干擾）。

## Implementation Contract

**行為**

- 新建立的打包文件多一個整數欄位 `expires_at` = `created_at` + 180。
- `GET /api/packages/{package_id}` 遇到 `processing`、有整數 `expires_at` 且已到期限的打包：回 HTTP 500、`{"package_id": ..., "status": "failed", "error": "打包時發生錯誤，請稍後再試。（錯誤代碼：1004）"}`，打包文件同步改成這個失敗，標準輸出剛好一行 `package_failed`（`error_type` `PackageDeadlineExceeded`、`error_code` 1004、`error_meaning` `打包沒有在期限內完成`）。之後再查詢不會再印。收斂的條件寫入連續 3 次被搶先時，回答最後一次讀到的狀態，不以錯誤結束。
- 打包 worker 每次執行先認領，認領在最外層錯誤處理之外。沒有認領到時（`package_not_found`、`not_processing`、`deadline_passed`、`already_claimed`、`claim_conflict`）：印剛好一行 `package_worker_skipped`，不呼叫任務服務、不發出圖片請求、不寫 ZIP、不上傳、不保存打包 log；只有 `deadline_passed` 會把打包收斂成 `1004` 的失敗。認領代號已經是這次的，當成認領成功。認領時讀寫打包文件遇到條件衝突以外的例外，讓這次呼叫以錯誤結束（Lambda 重試），不印 `package_failed`、不保存打包 log。
- 認領到的 worker 寫入結果前再判斷一次；打包已不是 `processing`（同一次執行已寫入相同結果的除外）、認領代號不符、已到期限或寫入連續被搶先時不覆蓋，印剛好一行 `package_result_ignored`（已到期限時先收斂成 `1004`）。
- 沒有整數 `expires_at` 的打包：狀態查詢不收斂，worker 照常認領並寫入結果。
- 既有的失敗訊息與錯誤代碼 1000–1003 不變；完成時回答的欄位不變；快取規則不變。

**資料形狀**（打包文件 `packages/{package_id}/{package_id}_results.json`）

- 建立時：`package_id`、`status: "processing"`、`job_id`、`indices`、`cache_key`、`result: null`、`created_at`（整數秒）、`expires_at`（整數秒）。
- 認領後多：`worker_claimed_at`（整數秒）、`worker_claim_token`（小寫 UUID 第 4 版）、`worker_request_id`（字串或 `null`）、`updated_at`。
- 結束後：`status` 是 `completed` 或 `failed`，`result` 和現在相同，`updated_at` 是寫入的時間。

**介面**

- `packager.service`：`PACKAGE_LIFETIME_SECONDS = 180`（單獨一行整數字面值，合約測試讀它）；`PackageClaimOutcome` 與 `PackageResultOutcome`（`StrEnum`，值如決策所列）；`claim_package(package_id, *, claim_token, request_id) -> PackageClaimOutcome`（`*` 之後只能以關鍵字傳入，下同）；`store_worker_result(package_id, *, claim_token, status, result) -> PackageResultOutcome`；`get_status(package_id)` 的簽名與 `PackageView` 不變。
- `packager.repository`：`create_package(job_id, indices, cache_key, *, created_at, expires_at)`；新增 `read_package_with_etag(package_id) -> tuple[dict | None, str | None]` 與 `write_package_if_match(package_id, package, etag)`（被搶先拋 `ConditionalWriteConflict`，以 `ConditionalWriteConflict = s3.ConditionalWriteConflict` 轉出）；刪除 `update_package`。`packager` 底下仍只有 `repository` 匯入 `storage`。
- `packager.error_codes`：`PackagingErrorCode.DEADLINE_EXCEEDED = 1004`，意思對照表多一列；`packaging_failure_message(code_value) -> str` 回 `打包時發生錯誤，請稍後再試。（錯誤代碼：<代碼>）`。
- 紀錄（都以 `helper.log_event` 印出，不受 `DEBUG_MODE` 影響）：`package_failed`（多一種來源；同一個打包可能有兩行，見決策「worker 的結果以條件寫入，晚到的結果不覆蓋」）、`package_worker_skipped`（`package_id`、`job_id`、`reason`）、`package_result_ignored`（`package_id`、`job_id`、`status`、`reason`）。

**驗收**

- `apps/backend` 的完整 unittest 與 `ruff check`、`ruff format --check` 在 devcontainer 通過；delta spec 的每個情境與範例列都有對應的測試。
- `cd infra/contract && go test -race -count=1 ./...` 通過；`TestPackageLifetimeOutlastsPackagerTimeout` 在期限改成 150、`Timeout` 改成 130、或刪掉常數那一行時失敗（實作時以 `go test -run` 只跑它、暫時修改確認後還原）。
- 測試環境驗收與正式確認依決策「演練與上線」，結果寫在 tasks。
- `spectra validate expire-and-claim-packages` 通過。

**範圍**

- 在範圍內：Decisions 列出的每一項、`apps/backend/CLAUDE.md` 打包服務一節的說明、`infra/contract/shared/doc.go` 的說明、#194 與 #195 的留言。
- 不在範圍內：`EventInvokeConfig`（#203）、帳戶基礎模板、打包服務的記憶體／執行時限／暫存空間、worker 的計時器、Web、任務的期限規則、快取規則、認領之後寫入結果遇到 S3 錯誤的處理。
- 文件的選擇性更新（Opus 審查綠 14，逐一判斷有沒有寫錯事實）：`apps/backend/README.md` 與 `apps/backend/docs/` 兩份 README 的 `GET /api/packages/{package_id}` 說明（「處理中只帶 `package_id` 與 `status`；打包失敗回 HTTP 500，帶 `error`」），以及 `infra/README.md` 打包服務一節的維運說明（任務服務被節流時打包標成 `failed`、錯誤是同一句忙碌訊息），在這次之後仍然正確，只是沒提到期限，所以不改；`infra/contract/shared/doc.go` 在新增讀 Python 原始碼的測試之後會和事實不符，所以改（見決策「期限與執行時限由合約測試綁在一起」）。

## Risks / Trade-offs

- [非同步事件排隊超過約 60 秒才開始，而打包又要接近 120 秒] → 期限先到，結果被略過（`package_result_ignored` 的 `deadline_passed`），使用者看到 `1004` 的失敗，重新打包即可。排隊時間平常是毫秒等級（估計），驗收記錄 `worker_claimed_at` 減 `created_at`；正式日誌常出現這個 `reason` 時再調長期限。
- [忙碌時段節流拉長排隊時間] → 帳戶的並行上限是 10、由所有函式共用；打包 worker 的非同步事件被節流時，會留在 Lambda 的佇列裡重試，開始時間可能晚到超過 180 秒，這時認領會以 `deadline_passed` 收斂，使用者看到 `1004`。正式日誌出現 `package_worker_skipped`（`deadline_passed`）時，對照打包服務函式的 `Throttles` 指標確認是不是這個原因。
- [認領之後、寫入結果之前被停掉] → 打包由期限收斂，使用者最晚約在建立後 183 秒看到失敗（180 秒加一次輪詢）。比原本的約 10 分鐘短，但比 worker 自己寫入慢；見決策「worker 不依剩餘時間提早結束」。
- [被停掉的那次執行沒有打包 log] → 和現在相同（`finally` 不會執行）。原因從打包服務日誌群組裡同一個 request id 的 `REPORT` 行查：撞到執行時限時帶 `Status: timeout`（6.3 實測沒有另外印 `Task timed out`），記憶體用完時帶 `Status: error` 與 `Error Type: Runtime.OutOfMemory`（不會印 `Runtime exited`），再對照 `package_failed` 的 `1004`。
- [期限之後的非預期失敗印兩行 `package_failed`] → 使用者看到 1004，真正原因在較早的那一行；維運依 `package_id` 去重（見決策「worker 的結果以條件寫入，晚到的結果不覆蓋」）。
- [Lambda 仍會送出重試] → 重試只讀一次打包文件就結束，印 `package_worker_skipped`；驗收記錄它的 Duration。#203 會替所有非同步呼叫的函式統一設定 `EventInvokeConfig`。
- [狀態查詢多了寫入] → 只在逾期的 `processing` 打包發生，一個打包最多成功寫入一次；打包服務的角色本來就能寫 `packages/*`，不必改權限。
- [部署當下處理中的舊打包沒有 `expires_at`] → 不收斂，和現在相同；1 天後由生命週期規則刪除。
- [期限與執行時限不同步] → 合約測試擋下（決策「期限與執行時限由合約測試綁在一起」）。
- [量測環境與 Lambda 不同] → 容器的 cgroup 與 Firecracker 的記憶體統計方式不同；量測在 aarch64，Lambda 的打包服務函式是 x86_64（`PackagerFunction` 的 `Architectures`）。結論只依賴兩點：頁面快取可回收、行程本身的用量；兩者在 1 GiB 與 2 GiB 的容器都成立，架構不同只影響行程用量的細節，不影響頁面快取約等於 ZIP 大小。Lambda 的數字比容器多約 25–103 MB（實測差值：23／111／666 張分別是 54.8、102.6、24.8 MB），推測是 Lambda 執行環境本身與映像檔案的快取，沒有另外量測。

## Migration Plan

1. 分支完成任務，本機與 devcontainer 驗證通過。
2. 測試環境驗收（每一步先徵求使用者同意），依決策「演練與上線」記錄結果；部署後暫停 Deploy Test。
3. 開 PR（版號以開 PR 當時的 `origin/main` 為基準，見決策「版號：後端升 minor，模板只改註解」），等 Backend CI、Infra CI 與 PR AI Review。合併門檻沿用 change `stream-package-zip-and-ci-followups` 的決策「合併門檻」：只修 🟡 以上與文件寫錯事實的 🟢，其餘記到後續 issue。squash 合併。
4. 合併後在 #194 留言量測方法與結論並關閉；Backend CD 部署新版號，恢復 Deploy Test 並部署 `main`，依決策「演練與上線」做正式確認，之後在 #195 留言並關閉。
5. 回復：依 `infra/README.md` 的「標準回復」revert 這個 PR，再把版號改成比最新的 `backend-v*` tag 更新的 patch。舊程式讀得懂新寫入的打包文件（多出的欄位會被忽略），回復是安全的；回復後被停掉的打包又會停在 `processing`。

## Open Questions

無。原本的三項（期限 180 或 150 秒、是否接受不設定 `EventInvokeConfig`、是否這次不做提早結束）使用者已於 2026-12-20 照建議確認，`EventInvokeConfig` 另開 #203。
