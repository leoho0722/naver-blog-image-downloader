## Context

- 路由切換分四步（#75）。步驟 A（#67，change `add-job-and-package-routes`）已在 2026-12-16 上線：`backend-v2.3.0` 讓任務服務回應 `GET /api/jobs/{job_id}`、打包服務回應 `POST /api/packages` 與 `GET /api/packages/{package_id}`，`platform-v1.3.0` 在 API Gateway 設定這三條路由，兩個環境的 CORS 允許方法加上 `GET`。新路由的狀態碼與回應內容和舊 action 相同，兩條 GET 路由多帶 `Cache-Control: no-store`。
- 前置的 #158（模板與 Python 路由對照表的比對測試，PR #162）與 #63（Web 由 Web CD 在版號關卡之後部署）都已完成。
- Web 目前所有請求都經 `lib/api/client.ts` 的 `apiPost`。`lib/api/photos.ts` 的五個函式：`submitJob`（`POST /api/photos` 加 `action: "download"`，不帶鍵，只送一次）、`submitAiPhotoJob`（`POST /api/photos/agent`，帶新的 `Idempotency-Key`，結果不確定時重送）、`checkJobStatus`、`requestPackage`、`checkPackageStatus`（都是 `POST /api/photos` 加 action；兩種查詢標為 `readOnly`，結果不確定時重送）。兩個 store（`use-blog-input-store`、`use-download-store`）只呼叫這五個函式，不知道路由。
- `apiPost` 的重送規則來自 change `fix-ai-parser-pr-review-findings` 的決策「502、503、504 只重送帶鍵或唯讀的請求」：只有帶 `Idempotency-Key`（後端依鍵去重）或唯讀的請求，在網路錯誤、逾時或 502–504 時重送。
- Python 的提交：`apps/backend/src/routes/photos.py` 以 `body.get("action", PhotoAction.DOWNLOAD)` 取 action，主 spec `backend-photo-extraction` 寫明沒有 `action` 的請求和 `action: "download"` 一樣當成提交，`apps/backend/tests/test_extraction_flow.py` 有沒有 `action` 的案例。
- 網址檢查（`lib/services/url-validator.ts`）只看開頭是不是 `https://blog.naver.com/` 或 `https://m.blog.naver.com/`，部落格首頁也會送出。Go 後端（`apps/backend-go/http.go` 的 `NormalizeBlogURL`）只接受四種單篇文章網址；Python 的 `blog_url.check_blog_url` 只檢查主機，到 #69 才改成只接受單篇文章。
- 正式 API 的 CORS 只允許 GitHub Pages 的來源，允許的標頭有 `content-type` 與 `idempotency-key`，方法有 `GET`、`POST`、`OPTIONS`（`infra/platform/api-gateway.yaml` 的 Mappings）。測試 stage 整個 stage 節流在每秒 2 個請求、突發 5 個（同一份模板的 `DefaultRouteSettings`）。
- 函式被拒絕執行時的回應：`infra/README.md`「AI 費用的緊急關閉」記錄 2026-12-03 把正式 Go 函式的保留並行數設成 0 時，AI 請求回 HTTP 503。那次沒有記錄回應有沒有帶 CORS 標頭。

## Goals / Non-Goals

**Goals:**

- Web 的兩種查詢改用不帶請求內容、不帶自訂標頭的 GET，輪詢不再送 CORS 預檢；打包改用 `POST /api/packages`。
- 一般任務的提交只送 `blog_url` 並帶 `Idempotency-Key`，讓 #69 要求建立任務一律帶鍵時，Web 已經在送，而且不留下 #69 要相容的 `action` 欄位。
- 網址檢查只接受單篇文章網址，規則和 Go 後端相同，錯誤訊息提示要貼單篇文章的網址。
- 實測三條新路由在函式沒有並行名額時的回應（狀態碼、CORS 標頭、Web 實際顯示的訊息），記錄下來。
- 回復程序與提到「Web 改用新路由是 #68」、「狀態碼還沒實測」的文件都改成 1.9.0 之後的狀態。

**Non-Goals:**

- 後端與平台的任何修改：不改 Python、Go、模板，也不升它們的版號。一般任務的提交路由、Python 依鍵去重、舊 action 下架都屬於 #69。
- 改變輪詢的行為：輪詢中遇到一次無法重送的錯誤仍然停止並顯示錯誤，和現在相同（決策「不重構 Zustand store 架構或 polling 機制」仍然有效）。
- 把網址規則與案例放到 Python、Go、Web 共用的檔案：#69 會在 `contracts/job` 建立共用的規則與案例，這次 Web 只照 Go 的規則與測試案例實作，交接事項寫進 #69。
- 改變失敗任務與失敗打包的狀態碼（維持 HTTP 500，見決策「接受失敗回 500 的語意」）。
- 調整函式的並行上限或設定保留並行數（實測只在測試環境暫時設定，量完還原）。

## Decisions

### 查詢改用 GET：用戶端新增 apiGet，移除 apiPost 的 readOnly 選項

`client.ts` 把現有的請求流程（逾時、重送、錯誤分類、Lambda proxy 解析、HTTP 500 帶狀態時回給呼叫端）抽成檔案內共用的函式，對外提供兩個函式：`apiPost<T>(path, body, options?)` 與新增的 `apiGet<T>(path)`。`apiGet` 一律視為唯讀：結果不確定時重送；它不帶請求內容，也不設定任何請求標頭（包括 `Content-Type`），瀏覽器就把它當成不需要預檢的簡單請求。

改用 GET 之後，沒有任何 POST 請求是唯讀的，所以移除 `ApiPostOptions.readOnly`：「唯讀」改由 HTTP 方法表達，`apiPost` 只剩「帶鍵才重送」一條規則，不會有人把建立東西的 POST 誤標成唯讀。決策「502、503、504 只重送帶鍵或唯讀的請求」的規則不變，只是唯讀請求現在都是 GET。

`IDEMPOTENCY_KEY_HEADER` 的註解目前寫「後端會把同一把鍵的重送當成同一件事」，1.9.0 起對 Python 提交暫時不成立，註解要寫明到 #69 之前 Python 不看鍵。

替代方案：保留 `readOnly` 並讓 `apiPost` 支援 GET。不採用，因為 GET 不能帶請求內容，方法與內容的組合要額外檢查，選項也沒有呼叫者。

### 不設定 fetch 的 cache 選項，依賴伺服器的 Cache-Control: no-store

兩條 GET 路由的每個回應（含錯誤回應）都由後端帶 `Cache-Control: no-store`（#67），瀏覽器與中間的快取不會重用舊的進度。`apiGet` 不另外設定 `fetch` 的 `cache` 選項：依 Fetch 標準，`no-store` 模式可能讓瀏覽器加上 `Cache-Control` 與 `Pragma` 請求標頭，要確認它不會觸發預檢需要另外驗證，收益又只是重複後端已經做的事。`apps/web` 沒有 service worker，不會有另一層快取。

### 一般任務的提交只送 blog_url，帶 Idempotency-Key 並照常重送

新路由沒有提交任務的路由（#69 才把 `POST /api/photos` 改接任務服務），所以 `submitJob` 仍送 `POST /api/photos`，但請求內容只有 `{"blog_url": ...}`，不帶 `action`；和 `submitAiPhotoJob` 一樣，每次主動送出產生一把新的 UUID 放在 `Idempotency-Key`，重送沿用同一把。#69 會要求建立任務一律帶鍵，而 B 和 C 要分開上線，所以 Web 必須在 C 之前就送出鍵。

不帶 `action` 的理由（擁有者 2026-12-16 依架構審查決定）：Python 現在就把沒有 `action` 的請求當成提交（見 Context），送出的效果和帶 `action: "download"` 相同。反過來，1.9.0 若帶著 `action`，上線後已開啟的頁面就改不了送出的內容，#69 的任務服務得一直容忍一個自己不認識的欄位；若比照 Go 的提交路由拒絕不認識的欄位（`apps/backend-go/http.go` 以 `DisallowUnknownFields` 解析請求），1.9.0 的提交會全部回 400。現在拿掉，1.9.0 送出的是 `{"blog_url"}` 加鍵，和 AI 路由同形，#69 沒有相容負擔。

Python 到 #69 之前不看這把鍵。依 `apiPost` 的規則，帶鍵的請求在網路錯誤、逾時或 502–504 時會重送，這段期間的重送可能讓 Python 多建立一個一般任務。擁有者 2026-12-16 決定接受，理由：只有結果不確定時才重送，很少發生；多出來的任務只會在背景多跑一次一般擷取（Playwright，不呼叫付費的 AI），使用者只會看到最後一次回應的任務；函式被節流時函式沒有執行，重送不會多建任務；#69 讓任務服務依鍵去重後就不再發生。這不推翻決策「502、503、504 只重送帶鍵或唯讀的請求」，它的規則照舊；它的前提「後端依鍵去重」對 Python 提交要到 #69 才成立，這段落差與它佔用的並行名額記在 Risks。

替代方案：帶鍵但先不重送（在 `apiPost` 加暫時的開關），會打破「帶鍵就重送」的設計，#69 還要記得拿掉；先讓 Python 依鍵去重，要多一個後端 PR 並先發版。兩者都由擁有者在 2026-12-16 否決。保留 `action: "download"` 也是替代方案，因上一段的相容負擔不採用。

### 打包請求不帶鍵、只送一次

`requestPackage` 改送 `POST /api/packages`，請求內容是 `{"job_id": ...}`，選了照片時加上 `"indices": [...]`。和現在一樣不帶鍵，所以網路錯誤、逾時與 502–504 都不重送：打包服務每次都可能建立新的打包，沒有鍵就無法去重。

### 網址檢查照 Go 規則、以原始字串解析

`isValid` 改成實作 Go 的 `NormalizeBlogURL` 的規則（spec「Naver URL validator ported from mobile」列出完整規則與案例），只回傳是否合格，不改變送出的網址；`normalize` 照舊只把 `m.blog.naver.com` 換成 `blog.naver.com`，送給後端的網址和現在相同。

解析時直接切原始字串，不交給瀏覽器的 `URL` 解析器：`URL` 會解析 `.` 與 `..`、把全形句點等字元換成 `.`、把主機的 `%` 解碼，這些都會讓 Web 接受 Go 會拒絕的網址。切法與比對依 Go 的行為逐項寫進 spec，避免照字面實作時比 Go 寬鬆：

- 先以第一個 `#` 切出片段，查詢是第一個 `?` 到片段之間（Go 的 `url.Parse` 先切片段；否則 `user#?logNo=…` 會被當成有 `logNo`）。
- 查詢以 `&` 切開，名稱與值以 `application/x-www-form-urlencoded` 解碼（`+` 是空白）後才比對，名稱分大小寫（Go 的 `url.ParseQuery`；否則 `logNo=1&%6CogNo=2` 會被當成只有一個 `logNo`）。
- 路徑只以百分比解碼（`+` 不變），結尾最多去掉一個 `/`（Go 只去一個；否則 `12345//` 會被接受）。
- `https` 與主機的大小寫比對只把 ASCII 的 `A`–`Z` 當成對應的小寫：同時帶 `i` 與 `u` 旗標的正規表示式會讓 `ſ`（U+017F）比對成 `s`，`httpſ://` 就會通過，而 Go 與 Python 都拒絕它。

規則只允許比 Go 嚴格，不允許比 Go 寬鬆：Web 擋下的網址最多是使用者重貼一次；Web 放行、Go 拒絕的網址，AI 提交會回 400，一般任務則由 Python 照現在的主機規則處理。比 Go 嚴格的地方都是少見的寫法：主機寫成 `blog.naver.com:`（空的連接埠）、兩段路徑寫法的查詢含 `;` 或格式錯誤的 `%` 跳脫，查詢或片段含反斜線（Go 只檢查路徑裡的反斜線，spec 要求整個網址都不能有）、片段含控制字元（Go 只檢查 `#` 之前的部分）、查詢的跳脫解碼後不是合法的 UTF-8（例如 `%FF`；Go 把它當成原始位元組），以及非 ASCII 的部落格 ID 後面接 `%2F`（例如 `/한글%2F12345`：路徑有非 ASCII 字元時 Go 的 `EscapedPath()` 會重新編碼，看不到 `%2F` 而接受，這是 Go 端的缺口）。這份清單是實作時以 Go `NormalizeBlogURL` 的複本逐列跑 Web 的 151 個案例實測得到的：11 列 Web 拒絕、Go 接受，都在這份清單裡，沒有任何一列 Web 接受、Go 拒絕。

`url-validator.test.ts` 的案例寫成一份資料陣列（網址、預期、說明），逐筆產生測試；#69 在 `contracts/job` 建立三方共用的案例時，可以整份搬過去。

錯誤訊息 `errorInvalidUrl` 的四個語系改成提示要貼單篇文章的網址（zh-TW：`請貼上單篇 Naver Blog 文章的網址`），否則貼部落格首頁的人看到「請輸入有效的 Naver Blog 網址」會不知道哪裡錯。

替代方案：在這次就建立三方共用的網址案例檔。不採用：Web CI 只監聽 `apps/web/**`，共用檔放在 `apps/web` 之外時要同時改 Web CI、Backend CI、Backend Go CI 的觸發路徑，以及 `infra/contract/workflows` 看守觸發路徑的合約測試（其中有「Web 的路徑不能觸發 Backend CI」的反例），而 #69 本來就要為 Python 與 Go 建立 `contracts/job` 的規則與案例，到時再讓 Web 的測試讀同一份。

### 接受失敗回 500 的語意

`GET /api/jobs/{job_id}` 對失敗的任務、`GET /api/packages/{package_id}` 對失敗的打包，沿用舊 action 回 HTTP 500 並帶 `status: "failed"`（change `add-job-and-package-routes` 的 Risks「失敗回 500 的語意會定型」）。擁有者 2026-12-16 決定接受：Web 的用戶端已經把「HTTP 500 帶 `status`」當成狀態處理，不必改後端，新舊路由的回應也維持一致。之後要改成 200 時，兩個 store 看的是內容的 `status`，200 帶 `failed` 現在就處理得了，所以只要改後端，Web 不必先發版。

### 並行名額實測：測試環境暫時把兩支服務函式的保留並行數設成 0

新路由由 API Gateway 直接呼叫任務服務與打包服務，函式沒有並行名額時，回應由 API Gateway 產生，程式不會執行。預期狀態碼是 503（2026-12-03 對正式 Go 函式做同樣設定時量到的值，見 Context），但這次的三條路由沒有實測過，也不知道這種回應有沒有帶 `access-control-allow-origin`：沒帶的話，瀏覽器讀不到狀態碼，`fetch` 直接丟出 `TypeError`，Web 會當成網路錯誤。所以實測同時量 API 的回應與瀏覽器裡的 Web 顯示什麼。實測在 2.2 的瀏覽器演練之後進行，沿用 2.2 啟動的開發伺服器，經擁有者同意後才開始：

1. 暫停 Deploy Test（`gh workflow disable deploy-test.yml`），避免量測期間被別的部署蓋掉。
2. 模板取自 `git show origin/main:infra/photo-resources.yaml`，複本放在 repo 外的 scratchpad，只多兩行：任務服務與打包服務函式的 `ReservedConcurrentExecutions: 0`。不改工作目錄裡的模板，量完刪除複本；這兩行一旦跟著 PR 進 `main`，下一次後端升版就會把正式的兩支函式設成 0。
3. 先在 2.2 的 Web 完成一個一般任務並停在相簿頁，再以 `naver-test-deployer` 用這份複本對 `test-photo-resources` 建立變更清單（測試執行角色 `naver-cfn-exec-test` 有 `test-*` 函式的 `lambda:PutFunctionConcurrency` 與 `lambda:DeleteFunctionConcurrency`），列出變更內容，確認只修改這兩個屬性後執行。
4. 以 curl 對測試 API 呼叫 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`，三個請求都帶 `Origin: http://localhost:4173`，記錄狀態碼、回應內容與有沒有 `access-control-allow-origin`（不印出 API ID）。量到 429 時先排除測試 stage 的節流（每秒 2 個、突發 5 個），間隔數秒重量。
5. 在 Web 按「全部下載」，另外提交一篇文章看任務輪詢，記錄畫面顯示的訊息。
6. 恢復 Deploy Test，以 Deploy Test 部署 `main`；Deploy Test 失敗時（它會先重建並推送映像，建置或推送失敗時 stack 不會更新），以 `naver-test-deployer` 用 `main` 未修改的模板再建立一次變更清單還原。以 `naver-readonly` 確認兩支函式沒有保留並行數、三條路由回到正常回應，之後才停止 2.2 的開發伺服器。

Web 不依結果分支。設計預期的訊息：503 且帶 CORS 標頭時，兩種查詢會重送最多 3 次，仍失敗就顯示 `errorServerUnavailable`；500 且內容沒有 `status`（API Gateway 的 `{"message":"Internal Server Error"}`）時不重送，顯示 `errorServerError`；沒帶 CORS 標頭時當成網路錯誤，兩種查詢一樣重送最多 3 次後顯示 `errorNetworkError`。`POST /api/packages` 在三種情況都只送一次。這和舊路由在照片函式本身沒有並行名額時相同（那時回應也由 API Gateway 產生）；唯一的差別是舊路徑上打包服務被節流時，照片函式回 503「打包服務忙碌中，請稍後再試。」，新路由改顯示目前語系的通用訊息。

量到的狀態碼不是 500 也不是 503，或畫面顯示的訊息和上面的預期不同時，先回報擁有者再決定，不直接寫進文件了事。結果同時記錄「狀態碼與 CORS 標頭」與「瀏覽器實際顯示的訊息」，寫進 `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/` 的兩份翻譯與 `infra/README.md`「模板與 stack 一覽」描述並行名額的段落。

替代方案：不實測，只在文件寫「500 或 503」。不採用：#68 要求實測，而且回應決定使用者看到哪一則訊息；之後有人回報看到「網路錯誤」，文件要能讓人判斷是不是節流。

### 回復平台之前要先回復 Web

Web 1.9.0 上線後，`prod-api-gateway` 若回復到 `platform-v1.3.0` 之前，三條路由消失，輪詢與打包都會得到 API Gateway 的 404。`infra/README.md` 有四處目前會教人這樣做，都要改：

- 「三條發版線的部署順序」：「回復後端時，若平台路由已經上線，要先回復平台」改成 Web 1.9.0 起要先把 Web 回復成舊 action 的寫法（revert 加 bump，由 Web CD 部署），才能回復平台。
- 「回復的下限」：`prod-api-gateway` 那一列最早可用的 tag 改成 `platform-v1.3.0`；`backend-v2.3.0` 映像下限那一列「要退得更早，必須先把 `prod-api-gateway` 回復到平台 1.3.0 之前的版本」補上同樣要先回復 Web。
- 「平台的緊急回復」：表格中 `prod-api-gateway` 最早可用的 tag 改成 `platform-v1.3.0`，它的「限制」段（退到 `platform-v1.0.0` 之前的做法）註明 Web 1.9.0 起不適用，除非先回復 Web。

### Web 版號升 minor 到 1.9.0

只換路由對使用者看不出差別，但網址檢查變嚴格（部落格首頁在送出前就被擋下）與錯誤訊息的文字是使用者看得到的行為調整，依 CLAUDE.md 屬於 minor。#68 原本寫 patch，擁有者 2026-12-16 改成 minor。

### 保留 photos.ts 的檔名與五個函式

兩個 store 與測試都經 `photos.ts` 的五個函式呼叫 API，函式名稱與回傳型別不變，只改各自送出的請求。這樣 store 不需要知道路由，這次的修改集中在 `client.ts`、`photos.ts` 與 `url-validator.ts`。檔名 `photos.ts` 已經不只處理照片路由，檔頭加一段「函式、路由、負責的服務」的對照，讀者不必猜；之後要拆檔只是搬移，測試在 `fetch` 層攔截、不 mock 模組，不受影響。

## Implementation Contract

**行為（上線後使用者與呼叫端看到的）：**

- 送出文章：AI 開關關閉時送 `POST /api/photos`，內容只有 `{"blog_url": <normalize 後的網址>}`，沒有 `action`，標頭帶一把新的 UUID `Idempotency-Key`；開啟時照舊送 `POST /api/photos/agent`。兩種提交在網路錯誤、逾時或 502–504 時以同一把鍵重送，最多 3 次。
- 輪詢任務：每 3 秒送 `GET /api/jobs/{job_id}`（`job_id` 以 `encodeURIComponent` 放進路徑），沒有請求內容、沒有 `Content-Type` 與其他自訂標頭。
- 送出打包：`POST /api/packages`，內容 `{"job_id": ...}`，選了照片時加 `"indices": [...]`；不帶鍵，只送一次。
- 輪詢打包：每 3 秒送 `GET /api/packages/{package_id}`，條件同任務輪詢。
- 網址檢查：只接受 spec 列出的四種單篇文章網址；不合格時不送任何請求，顯示改寫後的 `errorInvalidUrl`。
- 畫面、狀態流程、錯誤訊息的對照（除了 `errorInvalidUrl` 的文字）都不變。

**介面：**

- `lib/api/client.ts`：`apiGet<T>(path: string): Promise<T>`；`apiPost<T>(path: string, body: Record<string, unknown>, options?: { headers?: HeadersInit }): Promise<T>`（拿掉 `readOnly`）；`ApiError`、`ApiFailureType`、`IDEMPOTENCY_KEY_HEADER` 不變（`IDEMPOTENCY_KEY_HEADER` 只改註解）。
- `lib/api/photos.ts`：`submitJob(blogUrl)`、`submitAiPhotoJob(blogUrl)`、`checkJobStatus(jobId)`、`requestPackage(jobId, indices?)`、`checkPackageStatus(packageId)` 的簽名與回傳型別不變。
- `lib/services/url-validator.ts`：`isValid(url: string): boolean` 與 `normalize(url: string): string` 的簽名不變。

**失敗情況：**

- `apiGet` 收到 502–504、網路錯誤或逾時：重送最多 3 次（1 秒、2 秒退避），仍失敗就丟出對應類型的 `ApiError`。
- `apiGet` 收到 HTTP 500：內容帶 `status` 字串就回給呼叫端（失敗的任務或打包），否則丟出 `serverError`。
- 404（例如任務不存在）照舊丟出 `other` 並帶後端的 `error` 字串。
- `isValid` 對任何字串都不丟例外（包括格式錯誤的 `%` 跳脫，`decodeURIComponent` 的例外要攔下並回傳 `false`）。

**驗收：**

- `apps/web` 的 `pnpm test`、`pnpm build`（含 TypeScript 檢查）與 `pnpm format:check` 通過，在 devcontainer 執行。
- `client.test.ts` 涵蓋：GET 不帶內容與標頭、GET 的重送與 500 帶狀態、`apiPost` 不帶鍵時不重送；`url-validator.test.ts` 以資料陣列逐列涵蓋 spec 的案例表；提交、輪詢與打包的請求形狀由 store 或元件層級的測試斷言（方法、路徑、內容、`Idempotency-Key`，一般提交沒有 `action`）。
- 每個對應 delta spec 情境的測試上方加 `spectra-scenario:` 註解。
- 測試環境以 `pnpm dev --port 4173 --strictPort` 連測試 API，用 Claude in Chrome 走完一般任務與 AI 任務的擷取、打包下載。「GET 沒有預檢」要有正向對照：同一份網路紀錄裡看得到 `POST /api/photos` 或 `POST /api/packages` 的 `OPTIONS`，而兩種 GET 沒有，才算確認。
- 合併後 Web CD 部署 `web-v1.9.0`，在正式網站走一次一般任務的擷取與打包下載，條件同上。

**範圍：**

- 範圍內：`client.ts`、`photos.ts`、`url-validator.ts`、`errorInvalidUrl` 的四個語系、對應的測試、`apps/web/package.json` 的版號；文件 `apps/web/CLAUDE.md`、`apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、根目錄 `README.md`、`infra/README.md`（「模板與 stack 一覽」的並行名額、「三條發版線的部署順序」、「回復的下限」、「平台的緊急回復」）；測試環境的並行名額實測；#68、#69、#75 的更新。
- 範圍外：後端、Go、模板、workflow 的任何修改（PR 的 `infra/` 底下只有 `infra/README.md`）；store 的狀態流程與輪詢次數；其他畫面。

## Risks / Trade-offs

- [Python 到 #69 之前不看 Idempotency-Key] 一般任務提交的結果不確定時，Web 會用同一把鍵重送，Python 可能建立第二、第三個任務，背景多跑擷取。多出的任務不付費，會照常結束或逾期收斂，S3 物件依生命週期過期；但它們佔用並行名額：帳戶的 Lambda 並行上限 10 由所有函式共用（`infra/README.md`「不設定保留並行數」），照片函式的逾時是 120 秒（`infra/photo-resources.yaml`），一次提交最多多佔 2 個名額、每個最長 120 秒（上限由最多 3 次嘗試推得，沒有實測）。函式被節流時函式沒有執行，重送不會多建任務。→ 擁有者接受（見決策）；#69 讓任務服務依鍵去重後消失，交接寫進 #69。
- [函式沒有並行名額時的回應未知] 實測前不確定狀態碼（預期 503）與回應有沒有 CORS 標頭，所以不知道使用者看到 `errorServerUnavailable`、`errorServerError` 還是 `errorNetworkError`。→ 測試環境實測 API 回應與瀏覽器畫面並寫進文件；結果和預期不同時先回報擁有者；三種情況 Web 都不會壞。
- [輪詢遇到一次無法重送的錯誤就停止] 例如函式沒有並行名額時 API Gateway 回 500，任務可能其實還在處理，使用者要重新送出。→ 和現在相同，這次不改；之後要讓輪詢略過暫時性錯誤，另開 issue。
- [回復平台會讓 Web 壞掉] Web 1.9.0 上線後，`prod-api-gateway` 回復到 `platform-v1.3.0` 之前，三條路由消失，查詢與打包都會得到 API Gateway 的 404。→ 見決策「回復平台之前要先回復 Web」，`infra/README.md` 的四處都改。
- [回復後端映像到 2.3.0 之前] 舊程式對新路由回不含 `statusCode` 的 `bad_request` 物件，API Gateway 當成 HTTP 200 送出；Web 拿到沒有 `completed` 或 `failed` 的狀態，會一直輪詢到 200 次（每 3 秒一次，約 10 分鐘）才顯示逾時。→ 既有的下限 `backend-v2.3.0` 已經擋住這種回復，這次不變。
- [網址規則比 Go 嚴格的少見寫法] 主機寫成 `blog.naver.com:`、兩段路徑寫法的查詢含 `;` 或格式錯誤的 `%` 跳脫、查詢或片段含反斜線、片段含控制字元、查詢的跳脫解碼後不是合法的 UTF-8、非 ASCII 的部落格 ID 後面接 `%2F` 時，Web 會擋下 Go 會接受的網址。→ 都不是 Naver 分享按鈕產生的寫法；使用者可以改貼一般的文章網址。#69 建立共用案例時，要能標示這些案例 Web 的預期不同，或讓後端一起收緊。
- [開著舊頁面的人] 1.8.2 以前的頁面繼續用舊 action，不帶鍵也不擋首頁；它們會原樣顯示 4xx 回應的 `error` 字串（兩個 store 的 `toFetchError`、`toDownloadError`）。→ 舊 action 到 #69 才下架，B 和 C 分開上線，舊頁面在那之前照常可用；#69 拒絕缺鍵或舊 action 的訊息要寫「請重新整理頁面」，交接寫進 #69。
- [C 上線後 Web 不能退回 1.9.0 之前] revert 這次的 commit 會回到舊 action 的寫法，#69 下架舊 action 後就不能用。→ 交接寫進 #69：`infra/README.md`「回復的下限」要加 Web 一列。
- [記錄但這次不處理的觀察]
  - 大寫的手機版主機：`isValid` 接受 `HTTPS://M.BLOG.NAVER.COM/…`，但 `normalize` 只認小寫的 `://m.blog.naver.com/`，Python 的手機版轉換也只認小寫，這種網址會以手機版網址送到 Python。幾乎不會有人這樣貼，有人回報再處理。
  - 兩個手寫的輪詢迴圈（`use-blog-input-store.ts` 與 `use-download-store.ts`），而 `lib/hooks/use-polling.ts` 的 `usePolling` 只有它自己的測試在用。之後做「輪詢略過暫時性錯誤」時要同時改兩處，到時再決定抽共用函式或採用 `usePolling`。
  - 主 spec `web-unit-tests` 的「API client retry test」的 GIVEN 寫 "a read-only request"，改用 GET 後語意仍成立，封存時順手對齊成 GET。

## Migration Plan

1. 合併前：以本機的 Web 連測試 API 走完擷取與打包，接著在同一個開發伺服器上做並行名額實測（見決策），量完還原測試環境。
2. 合併後：Web CD 部署 GitHub Pages 並建立 `web-v1.9.0`；後端、Go、平台的 CD 都不會部署（沒有升版號）。
3. 上線後：在正式網站走一次一般任務的擷取與打包下載，確認輪詢是 GET、沒有預檢；更新 #68、#69、#75。#69 的提交路由只要接受 1.9.0 送出的 `{"blog_url"}` 加 `Idempotency-Key`，不必處理 `action`。
4. 回復：Web 有問題時，照 `infra/README.md` 的「標準回復」revert 並升 Web 的 patch 版號，由 Web CD 部署；舊 action 仍在，所以回到 1.8.x 的寫法立刻可用。後端與平台不受影響；平台要回復到 1.3.0 之前時，先完成 Web 的回復。
