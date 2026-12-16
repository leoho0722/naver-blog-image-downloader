## 1. 實作（Web 1.8.2 → 1.9.0）

- [x] 1.1 依 spec「API client with timeout, retry, and dual-layer JSON parsing」與設計「查詢改用 GET：用戶端新增 apiGet，移除 apiPost 的 readOnly 選項」「不設定 fetch 的 cache 選項，依賴伺服器的 Cache-Control: no-store」：`apps/web/src/lib/api/client.ts` 把逾時、重送、錯誤分類、Lambda proxy 解析與「HTTP 500 帶 `status` 就回給呼叫端」抽成檔案內共用的函式；新增 `apiGet<T>(path)`（method `GET`，不帶請求內容、不設定任何請求標頭、不設定 `cache`，一律依唯讀規則重送）；`apiPost` 的選項只剩 `headers`，只有帶 `Idempotency-Key` 才重送；更新檔案內的註解，其中 `IDEMPOTENCY_KEY_HEADER` 的註解寫明「到 #69 之前 Python 的 `POST /api/photos` 不看這把鍵，重送可能多建立一個一般任務」。移除 `readOnly` 後，`photos.ts` 兩種查詢的改寫由 1.2 接著完成（1.1 與 1.2 依序進行，中間不需要能編譯）。驗證：`apps/web/src/__tests__/lib/api/client.test.ts` 的用戶端測試改寫並補上 spec 情境（GET 不帶內容與 `Content-Type`、`Idempotency-Key`；GET 遇 503 依 1 秒、2 秒退避重送；GET 遇 502 三次後丟錯；GET 收到 HTTP 500 帶 `status` 時回傳內容；GET 的回應處理丟出 `TypeError` 時只送一次並原樣丟出；不帶鍵的 POST 遇 502–504、網路錯誤、逾時都只送一次），每個情境測試上方加 `spectra-scenario:` 註解；內容審閱。實際執行測試由 2.1 負責。
- [x] 1.2 [after: 1.1] 依 spec「Web users can choose AI photo extraction」「Download triggers backend packaging API」「Poll packaging status until completion」與設計「一般任務的提交只送 blog_url，帶 Idempotency-Key 並照常重送」「打包請求不帶鍵、只送一次」「保留 photos.ts 的檔名與五個函式」「接受失敗回 500 的語意」：`apps/web/src/lib/api/photos.ts` 的 `submitJob` 送 `POST /api/photos`，內容只有 `{"blog_url": ...}`（不帶 `action`），每次呼叫產生新的 UUID 放進 `Idempotency-Key`，函式註解寫明到 #69 之前 Python 不看這把鍵；`checkJobStatus` 改成 `apiGet` 送 `GET /api/jobs/{job_id}`；`requestPackage` 改送 `POST /api/packages`（內容 `{"job_id": ...}`，有 `indices` 才帶）；`checkPackageStatus` 改成 `apiGet` 送 `GET /api/packages/{package_id}`；路徑參數以 `encodeURIComponent` 編碼；檔頭加一段五個函式各自的路由與負責的服務（照片函式、Go 函式、任務服務、打包服務）；五個函式的簽名與回傳型別不變，兩個 store 不改。驗證：改寫斷言舊路由與舊請求內容的測試（`apps/web/src/__tests__/lib/api/client.test.ts` 的擷取與打包流程、`apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx`，以及以 grep 找到的其他斷言 `/api/photos` 加 `action` 的測試），並補上 spec 情境：一般提交的內容只有 `blog_url`、沒有 `action`，帶 UUID 鍵；網路錯誤後以同一把鍵重送、下一次主動送出換新鍵；兩種提交都以 `GET /api/jobs/{job_id}` 輪詢；`GET /api/jobs/{job_id}` 回 HTTP 500 帶 `status: "failed"` 時顯示 `result.errors`；全部下載與選取下載送出的 `POST /api/packages` 內容；打包請求遇網路錯誤只送一次；打包輪詢是 `GET /api/packages/p1` 且沒有內容；`GET /api/packages/p1` 回 HTTP 500 帶 `status: "failed"` 時顯示 `error`。每個情境測試上方加 `spectra-scenario:` 註解；以 grep 確認 `apps/web/src` 的程式（不含測試）不再出現 `action:`；內容審閱。實際執行測試由 2.1 負責。
- [x] 1.3 依 spec「Naver URL validator ported from mobile」與設計「網址檢查照 Go 規則、以原始字串解析」：`apps/web/src/lib/services/url-validator.ts` 的 `isValid` 改成 spec 列出的規則：先去掉前後空白；直接切原始字串，先以第一個 `#` 切出片段，查詢是第一個 `?` 到片段之間，不使用 `URL` 解析器；`https` 與主機的大小寫比對只把 ASCII 的 `A`–`Z` 當成小寫（可用不帶 `u` 旗標的 `i` 正規表示式，或只轉換 `A`–`Z`），不使用同時帶 `i` 與 `u` 旗標的正規表示式；路徑只做百分比解碼、結尾最多去掉一個 `/`、不解析 `.` 與 `..`；查詢以 `&` 切開，名稱與值以 `application/x-www-form-urlencoded` 解碼（`+` 換成空白再做百分比解碼）後才比對，名稱分大小寫；`decodeURIComponent` 的例外攔下並回傳 `false`；`blogId` 以 `/^[\p{L}\p{N}][\p{L}\p{N}_-]{0,63}$/u` 檢查（這個正規表示式不帶 `i`），`logNo` 是 1 到 20 位 ASCII 數字且不全是 0；任何字串都不丟例外；`normalize` 不變。四個語系的 `errorInvalidUrl`（`apps/web/src/lib/i18n/messages/` 的 `zh-TW.json`、`en.json`、`ja.json`、`ko.json`）改成提示要貼單篇文章的網址，zh-TW 是 `請貼上單篇 Naver Blog 文章的網址`。驗證：`apps/web/src/__tests__/lib/services/url-validator.test.ts` 把 spec 案例表寫成一份資料陣列（網址、預期、說明），逐筆產生測試（`true` 與 `false` 都有），並對照 `apps/backend-go/http_test.go` 中 `NormalizeBlogURL` 的接受與拒絕案例補上缺少的寫法；四個語系文字內容審閱。實際執行測試由 2.1 負責。
- [x] 1.4 [after: 1.2, 1.3] 依 spec「URL validation before submission」：在 `apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx` 補上表單層級的四個情境：送出 `https://blog.naver.com/user/12345` 時發出一次提交請求（Submit valid URL）；送出 `https://example.com` 時不發出任何請求並顯示 `errorInvalidUrl`（Submit invalid URL）；送出 `https://blog.naver.com/user` 時不發出任何請求，zh-TW 顯示 `zh-TW.json` 的 `請貼上單篇 Naver Blog 文章的網址`（Submit a blog home page URL 與它的 Example）；空白時不發出任何請求並顯示 `errorEmptyUrl`（Submit empty URL）。實作時確認表單層級原本沒有送出 `https://example.com` 與空白網址的測試（錯誤類型的測試直接設定 store，沒有經過送出），所以四個情境都在這裡補上。驗證：測試上方加 `spectra-scenario:` 註解；內容審閱。實際執行測試由 2.1 負責。
- [x] 1.5 依設計「Web 版號升 minor 到 1.9.0」：`apps/web/package.json` 的 `version` 從 1.8.2 改成 1.9.0。驗證：`node -p "require('./apps/web/package.json').version"` 輸出 `1.9.0`；`git tag --list 'web-v1.9.0'` 沒有輸出。
- [x] 1.6 依設計「回復平台之前要先回復 Web」與 Implementation Contract 的範圍更新文件：
  - `infra/README.md`：「三條發版線的部署順序」的回復順序、「回復的下限」的 `prod-api-gateway` 與 `backend-v2.3.0` 映像下限兩列、「平台的緊急回復」的表格與「限制」段，依設計改成 Web 1.9.0 起要先把 Web 回復成舊 action 的寫法才能把平台退到 1.3.0 之前，`prod-api-gateway` 最早可用的 tag 是 `platform-v1.3.0`。
  - `apps/web/CLAUDE.md`：「API 整合」改寫成 `apiGet`（唯讀查詢）與 `apiPost`，「CORS 注意」的打包改寫成 `POST /api/packages`。
  - `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`：寫著「Web 改用新路由是 #68」（英文版的對應句）的地方改成 Web 1.9.0 起使用三條新路由、舊 action 只剩舊頁面使用，到 #69 下架。
  - 根目錄 `README.md`：架構圖與流程中 Web 以 `action: "status"`、`package`、`package_status` 呼叫的說法，改成 1.9.0 的三條新路由與不帶 `action` 的提交。
  - 驗證：對整個 repo（排除 `openspec/changes/`）grep，確認不再出現「Web 改用新路由是 #68」與英文版的對應句；`grep -n "platform-v1.0.0\|1.3.0 之前" infra/README.md` 逐筆檢視，留下的都是歷史紀錄或已註明要先回復 Web；修改前後各文件中 `\u` 跳脫的數量相同；內容審閱。並行名額「還沒實測」的段落由 2.3 依量測結果改寫。

## 2. 合併前的驗證與實測

- [x] 2.1 [after: 1.1, 1.2, 1.3, 1.4, 1.5, 1.6] 在 devcontainer `boring_dijkstra` 的 `apps/web` 執行 `pnpm test`、`pnpm build`、`pnpm format:check`。驗證：三個指令都成功，在本任務下記錄測試數量；以 grep 確認每個新寫或改寫的情境測試上方都有 `spectra-scenario:` 註解。
  - 2026-12-16 結果：`pnpm test` 27 個測試檔、428 個測試全部通過；`pnpm build`（含 `tsc -b`）成功；`pnpm format:check` 通過；`spectra coverage` 顯示 delta spec 的 44 個情境與範例都有 `spectra-scenario:` 註解、沒有缺漏。執行方式：掛載的 `apps/web/node_modules` 是 macOS 安裝的，而且容器沒有讀取 GitHub Packages 的憑證，所以在容器家目錄的 `~/web-verify` 另放一份 `apps/web`（不含 `node_modules`、`.env`），LeoKit 改由 LeoKit repo 的 `v0.1.0` tag 在容器內建置後以本機路徑安裝（版本與 lockfile 相同），`VITE_API_BASE_URL`、`VITE_API_STAGE` 用假值（測試全部攔下 fetch，不連任何 API）。CI 會以正式的安裝方式再跑一次。
- [x] 2.2 [after: 2.1] 在測試環境演練：以 `naver-readonly` 從 `test-api-gateway` 的 Outputs 取得測試 API 網址寫進 `apps/web/.env`（不印出 API ID），確認 4173 埠沒有被占用（被占用時先告知擁有者，不自行停止別人的程式），以 `pnpm dev --port 4173 --strictPort` 啟動，用 Claude in Chrome 依序操作：一般任務的擷取與全部下載、AI 任務的擷取與選取下載、送出部落格首頁網址被擋下。驗證：在本任務下記錄每一步的畫面結果，並從網路紀錄確認：一般提交的內容沒有 `action` 且帶 `Idempotency-Key`；輪詢是 `GET /api/jobs/...` 與 `GET /api/packages/...`；同一份紀錄裡看得到 `POST /api/photos` 或 `POST /api/packages` 的 `OPTIONS`，而兩種 GET 沒有 `OPTIONS`；打包是 `POST /api/packages`；首頁網址沒有發出任何請求。開發伺服器留給 2.3 使用，不在這裡停止。
  - 2026-12-16 結果：4173 埠被 `naver-web-test-preview` 容器（`vite preview`，提供 `apps/web/dist`）占用，經擁有者同意不停它，改把這個分支以 `apps/web/.env`（原本就指向測試 API，未修改）建置的結果換進 `apps/web/dist`，由它在 4173 提供 1.9.0；原本的 `dist` 已備份，2.3 結束後還原。
    - 首頁網址 `https://blog.naver.com/edament`：畫面顯示「請貼上單篇 Naver Blog 文章的網址」，沒有發出任何請求。
    - 一般任務 `https://blog.naver.com/edament/224238392216`：`POST /api/photos` 的內容只有 `{"blog_url": …}`，帶 36 字元的 UUID `Idempotency-Key`，回 202；以 `GET /api/jobs/{job_id}` 輪詢，沒有內容也沒有標頭；相簿 23 張。全部下載：`POST /api/packages` 的內容是 `{"job_id": …}`，標頭只有 `content-type`、沒有鍵，回 202；`GET /api/packages/{package_id}` 輪詢到 `completed`（23 個檔案、82,847,249 bytes）；畫面「打包好了！共 23 張照片已壓縮成 ZIP」。
    - AI 任務 `https://blog.naver.com/b_melda/224502579003`：`POST /api/photos/agent` 帶新的鍵，回 202；以 `GET /api/jobs/{job_id}` 輪詢；相簿 111 張。選取第 1、4、8 張下載：`POST /api/packages` 的內容是 `{"job_id": …, "indices": [0,3,7]}`，`GET /api/packages/{package_id}` 回 `completed`（3 個檔案）；畫面「打包好了！共 3 張照片已壓縮成 ZIP」。
    - 下載連結：為了不把 ZIP 存進電腦，頁面上的記錄器把回應的 `download_url` 換成 `javascript:void(0)`，只確認回應帶了下載連結；觸發下載的程式這次沒有改動。
    - 預檢：Claude in Chrome 的網路紀錄不含 CORS 預檢，改用 chrome-devtools 的網路紀錄（同樣是 `http://localhost:4173` 來源，走一般任務的擷取與選取一張下載）確認：`POST /api/photos` 與 `POST /api/packages` 之前各有一個 `OPTIONS`（204），兩次 `GET /api/jobs/{job_id}` 與 `GET /api/packages/{package_id}` 都沒有 `OPTIONS`；GET 的請求沒有 `content-type`、`cache-control`、`pragma`，回應帶 `access-control-allow-origin: http://localhost:4173` 與 `cache-control: no-store`。
- [x] 2.3 [after: 2.2] 經擁有者同意後，依設計「並行名額實測：測試環境暫時把兩支服務函式的保留並行數設成 0」的六個步驟實測：暫停 Deploy Test；模板取自 `git show origin/main:infra/photo-resources.yaml`，複本放在 repo 外的 scratchpad，只加上任務服務與打包服務函式的 `ReservedConcurrentExecutions: 0`；先在 2.2 的 Web 完成一個一般任務並停在相簿頁，再以 `naver-test-deployer` 對 `test-photo-resources` 建立變更清單，確認只修改這兩個屬性後執行；以 curl 帶 `Origin: http://localhost:4173` 呼叫 `GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}`（量到 429 時先排除測試 stage 的節流，間隔數秒重量）；在 Web 按「全部下載」，另外提交一篇文章看任務輪詢；恢復 Deploy Test 並以它部署 `main`，失敗時以 `main` 未修改的模板建立變更清單還原；以 `naver-readonly` 確認兩支函式沒有保留並行數、三條路由回到正常回應；刪除模板複本，停止 2.2 啟動的開發伺服器。量到的狀態碼不是 500 也不是 503，或畫面訊息和設計的預期不同時，先回報擁有者再決定。結果（狀態碼、有沒有 `access-control-allow-origin`、瀏覽器顯示的訊息）寫進 `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md` 描述三條路由並行名額的段落，以及 `infra/README.md`「模板與 stack 一覽」的並行名額說明。驗證：在本任務下記錄變更清單內容、三個請求的狀態碼、回應內容與 CORS 標頭（不印出 API ID 與帳號 ID）、畫面訊息、Deploy Test 的 run，以及還原後兩支函式的並行設定；以 grep 確認上述五份文件不再有「還沒實測」「還沒量測」與「見 #68」的並行名額說法；修改前後 `\u` 跳脫的數量相同；`git status` 不含模板的修改。
  - 2026-12-16 結果（時間為 UTC）：
    - 暫停：`gh workflow disable deploy-test.yml`，當時沒有執行中的 run；stack 先前由 Deploy Test 部署的 `b856e21` 與 `origin/main`（`1b0f66f`）的模板、參數檔相同。
    - 模板複本：取自 `git show origin/main:infra/photo-resources.yaml`，放在 scratchpad，diff 確認只多 `PackagerFunction` 與 `JobServiceFunction` 的 `ReservedConcurrentExecutions: 0` 兩行。
    - 變更清單 `concurrency-zero-test-268`（`naver-test-deployer`，8 個參數都 `UsePreviousValue`，執行角色 `naver-cfn-exec-test`）：只有 `JobServiceFunction`、`PackagerFunction` 兩項 Modify，`Properties.ReservedConcurrentExecutions`、`DirectModification`、不重建。執行後 `UPDATE_COMPLETE`，兩支函式的保留並行數是 0，照片函式沒有設定。
    - curl（05:38，帶 `Origin: http://localhost:4173`，以 bash 執行）：`GET /api/jobs/{job_id}`、`POST /api/packages`、`GET /api/packages/{package_id}` 都回 HTTP 503 `{"message":"Service Unavailable"}`，都帶 `access-control-allow-origin: http://localhost:4173`；沒有量到 429。對照組 `POST /api/photos`（內容 `{}`）回 400「缺少 blog_url 參數」，照片函式不受影響。第一次在 zsh 量時，可省略參數的展開把標頭與內容併成一個參數，兩個 POST 的請求格式不對，以 bash 重量的結果為準。
    - Web（預覽容器提供這個分支的 1.9.0）：先完成一般任務 `https://blog.naver.com/edament/224238392216` 停在相簿頁（23 張）。節流後按「全部下載」：`POST /api/packages` 只送一次（503），對話框顯示「伺服器暫時無法使用，請稍後再試」。另外提交同一篇：`POST /api/photos` 202，`GET /api/jobs/{job_id}` 在 05:39:04、05:39:05、05:39:07 共送 3 次都是 503，表單下方顯示「伺服器暫時無法使用，請稍後再試」。與設計預期（503 帶 CORS 標頭 → `errorServerUnavailable`，POST 不重送）相同。
    - 還原：`gh workflow enable deploy-test.yml` 後觸發 Deploy Test run 49728219765（`ref=main`），兩個 job 都成功，stack 在 05:43:31 `UPDATE_COMPLETE`。以 `naver-readonly` 確認任務服務、打包服務與照片函式都沒有保留並行數；stack 目前的模板沒有 `ReservedConcurrentExecutions`，和 main 的模板相同（CloudFormation 取回的模板中文字都變成 `?`，正式 stack 也一樣，是原本就有的現象，比對時把非 ASCII 字元換成 `?` 後完全相同）。curl：`GET /api/jobs/{job_id}` 200 `completed`、`POST /api/packages` 202、`GET /api/packages/{package_id}` 200，兩條 GET 帶 `access-control-allow-origin` 與 `cache-control: no-store`；Web 重新提交同一篇回到相簿頁。
    - 清理：模板複本已刪除。2.2 沒有啟動開發伺服器（用既有的預覽容器），`apps/web/dist` 已從備份還原（11 個檔案，預覽容器回到原本的建置結果）；瀏覽器分頁已關閉。
    - 文件：五份文件寫入實測結果；grep 確認不再有「還沒實測」「還沒量測」「見 #68」；`\u` 跳脫數量前後相同（4、3、3、3、0）；`git status` 的 `infra/` 只有 `infra/README.md`。
    - 另外觀察到（與本 change 無關）：節流前先提交的另一篇文章，測試照片函式兩次都以 `Runtime.OutOfMemory`（2048 MB）結束，任務停在處理中，所以改用上面那篇。

## 3. 合併與上線確認

- [x] 3.1 [after: 2.1, 2.2, 2.3] 開 PR 前以 `git diff --stat origin/main -- infra/` 確認 `infra/` 底下只改了 `infra/README.md`；開 PR，以 `/code-review high` 審查，處理影響部署或維運的問題並回覆、解決 LKAIKit 的審查對話後合併；確認 Web CI 成功、Web CD 部署 GitHub Pages 並建立 `web-v1.9.0` 與 Release，Backend CD、Backend Go CD、Platform CD 都沒有部署。驗證：在本任務下記錄 `infra/` 的 diff 統計、PR、各 workflow run 與 tag。
  - 2026-12-16 結果（時間為 UTC）：
    - `git diff --stat origin/main -- infra/`：只有 `infra/README.md`（8 行新增、8 行刪除）。
    - PR #164，兩個 commit：`b5e9fe8` 是實作、文件與 change；`175ffea` 修正 LKAIKit 指出的兩處說法。
    - 審查：
      - `/code-review high` 只找到一項：大寫的手機版主機。design 已記錄並決定只記錄不改，所以不修。
      - LKAIKit 兩輪都是「沒有擋合併的問題」，也沒有審查對話。後端 CLAUDE.md 的打包路徑說法與規格的退避時間已修正；`hasJobStatus` 命名與 `.`、`..` 識別碼兩項記到 #81；其餘可選建議依合併門檻不修。
      - 處理方式留言在 PR 上。
    - 合併：squash 合併成 `8150d1e`，刪除分支。合併前 13 項檢查都成功或略過。
    - `8150d1e` 觸發的 workflow：
      - Web CI 49730904473、Backend CI 49730904193、Infra CI 49730904285 都成功。
      - Web CD 49730998677 成功：Check Version、Build Pages artifact、Deploy to GitHub Pages、Release Notes & GitHub Release 都成功。tag `web-v1.9.0` 指向 `8150d1e`，Release「Web v1.9.0」在 06:02:37 發布。
      - Backend CD 49731036535 結束狀態是 success，但只有 Build image 執行：notice 說版號沒有 bump，Deploy to production 與 release 都是 skipped，也沒有「部署內容還沒部署」的 warning。
      - Backend Go CI 與 Platform CI 沒有觸發，所以 Backend Go CD、Platform CD 沒有執行。
- [x] 3.2 [after: 3.1] 在正式網站（GitHub Pages）以 Claude in Chrome 走一次一般任務的擷取與全部下載，並送出一次部落格首頁網址。驗證：在本任務下記錄畫面結果、網路紀錄（一般提交沒有 `action` 且帶鍵；輪詢是 GET；同一份紀錄裡看得到 POST 的 `OPTIONS`，而 GET 沒有；打包是 `POST /api/packages`；預先簽名的下載網址要遮蔽），以及上線後到確認時為止，任務服務與打包服務的日誌群組沒有 `ERROR`、`Traceback`、`http_route_unknown`（以 `naver-readonly` 讀取）。
  - 2026-12-16 結果（時間為 UTC）：
    - 正式網站 `https://leoho0722.github.io/naver-blog-image-downloader/app` 顯示 v1.9.0。
    - 部落格首頁網址 `https://blog.naver.com/edament`：表單下方顯示「請貼上單篇 Naver Blog 文章的網址」，沒有發出任何請求。
    - 一般任務 `https://blog.naver.com/edament/224238392216`（Claude in Chrome，頁面上的記錄器遮蔽 API 主機與鍵的值）：
      - 06:05:32 `POST /api/photos` 內容只有 `{"blog_url"}`，標頭是 `content-type` 與 36 字元的 `Idempotency-Key`，回 202。
      - `GET /api/jobs/{job_id}` 三次，沒有請求內容也沒有標頭，回 200 並帶 `cache-control: no-store`。
      - 相簿 23 張。
    - 按「下載全部」：
      - 06:06:00 `POST /api/packages` 內容 `{"job_id"}`，只有 `content-type`、沒有鍵，回 202。
      - `GET /api/packages/{package_id}` 三次，回 200 並帶 `no-store`，最後一次是 completed（23 個檔案、82,847,249 bytes）。
      - 對話框顯示「打包好了！共 23 張照片已壓縮成 ZIP」。
      - 下載連結在頁面上換成無作用的連結，沒有真的下載，也沒有記錄預先簽名網址。
    - 預檢的正向對照（chrome-devtools，隔離的瀏覽器環境 `prod-route-check-164`，同一份網路紀錄，頁面已關閉）：
      - `OPTIONS /api/photos` 204 之後是 `POST /api/photos` 202。
      - 兩次 `GET /api/jobs/{job_id}` 200 前面都沒有 `OPTIONS`。
    - 日誌（`naver-readonly`，06:00 到 06:07）：`prod-photo-resources-python-jobs`（7 次呼叫）與 `prod-photo-resources-python-packager`（5 次呼叫）都沒有 `ERROR`、`Traceback`、`http_route_unknown`。
- [x] 3.3 [after: 3.2] 依 roadmap 的做法更新 issue：
  - #68 勾選範圍並留言記錄上線結果後關閉。
  - #75 的步驟表把 B 標成完成，寫上 `web-v1.9.0`，版號欄改成 Web minor。
  - #69 寫入交接事項：
    1. Web 1.9.0 送出的提交是 `POST /api/photos`，內容只有 `{"blog_url"}`，帶 `Idempotency-Key`；任務服務依鍵去重後，Python 提交多建立任務的風險消失。
    2. 建立 `contracts/job` 的網址規則與案例時，讓 Web 的 `url-validator` 測試讀同一份（Web 的案例已是資料陣列）；Web CI 的觸發路徑，以及 `infra/contract/workflows` 的 `web_ci_test.go`、`release_lines_test.go` 要一起改。
    3. Web 比 Go 嚴格的寫法：空的連接埠、兩段路徑寫法的查詢含 `;` 或格式錯誤的 `%`、查詢或片段含反斜線、片段含控制字元、查詢的跳脫解碼後不是合法的 UTF-8（例如 `%FF`）、非 ASCII 的部落格 ID 後面接 `%2F`（Go 的 `EscapedPath()` 重新編碼後看不到 `%2F`，是 Go 端的缺口）；共用案例要能標示 Web 的預期不同，或讓後端一起收緊。
    4. 1.8.2 以前的頁面只呼叫 `POST /api/photos`，並原樣顯示 4xx 回應的 `error` 字串，所以拒絕缺鍵或舊 action 的訊息要寫「請重新整理頁面」。
    5. C 可以上線的訊號：1.9.0 之後只有舊頁面會每 3 秒送一次 `POST /api/photos` 查詢進度，正式 stage 這條路由的請求量降到提交的量級，就代表舊頁面已經走完。
    6. C 上線後 Web 不能退回 1.9.0 之前，`infra/README.md`「回復的下限」要加 Web 一列。
  - 驗證：寫入後讀回各 issue，確認內容與準備的一致。
  - 2026-12-16 結果：
    - #68：本文的「範圍」改寫成已完成的摘要，加上「實作時和下方範圍不同或補充的地方」與「留給後續 issue」，五項範圍都勾選；版號改成 web minor（1.9.0）。另外留言記錄上線結果後，以 completed 關閉。
    - #75：步驟表 B 標成「#68（2026-12-16 完成）」，版號欄改成「web minor（1.9.0）」，C 的前置改成「B（2026-12-16 完成）」。
    - #69：新增「#68 留給這一步的事項（2026-12-16）」的六項交接；時機改成 #68 已於 2026-12-16 完成。
    - #81：留言記下 PR #164 審查延後的兩項 Web 補強。
    - 驗證：三個 issue 的本文與 #68 的留言讀回後，和準備的內容相同（只差結尾空白）。
