## Context

一般任務的照片擷取在 `apps/backend/src/extraction/naver.py` 的 `download_images_from_naver_blog`：以 Playwright 啟動 Chromium，開啟文章的正規網址，等 `iframe#mainFrame` 裡的圖片元素出現，再讀出照片網址。起始網址由 `blog_url.normalize_blog_url` 檢查，之後瀏覽器會去哪裡、讀照片時停在哪一頁，都沒有檢查。

擷取的結果由 worker 以任務服務的 `fail` 或 `complete` 寫回，Web 以 `GET /api/jobs/{job_id}` 查詢。這條路由由 Python 的任務服務回應，一般任務與 AI 任務共用。Go 的 AI 解析器自己以 HTTP 讀文章頁，已經會確認讀到的是同一篇文章，但不分辨「文章不存在」與「暫時讀不到」。

相關的既有決定（以 `spectra decisions` 查詢）：

- `switch-web-to-resource-routes`（2026-12-16）的「接受失敗回 500 的語意」：失敗的任務與打包一律回 HTTP 500。使用者 2026-12-21 要求文章不存在時回 404，所以由下面的決策「文章不存在的任務回 404，其他失敗維持 500」取代。
- `validate-extraction-blog-url`（2026-12-13）與 `01-share-job-submission-rules`（2026-12-17）的 Non-Goals 都把「開啟之後的導覽與重新導向」明確留給 #142，就是這次的範圍。
- `fix-extraction-image-count-and-order`（2026-12-20）的 Non-Goals「不擋任何資源類型」：那是在說以 `page.route` 擋掉圖片、影片、字型來省記憶體。這次依主機限制，不依資源類型，不衝突。
- `unify-packaging-rules`（2026-12-11）的「被擋的主機以 JSON 紀錄」：只記協定與主機，不記路徑、查詢字串與帳密。這次的紀錄沿用同一個原則。

### 量測：主機限制（2026-12-21）

環境：以 repo 的 Dockerfile 建出的映像（`linux/arm64`，Chromium 159.0.8154.6），使用和正式程式相同的啟動參數（含 `--single-process`）。

**擋不擋得住**：本機起兩個伺服器，一個當核准主機、一個當外部主機，看外部主機有沒有收到請求。

| 前往外部主機的方式 | 不限制 | `context.route` 攔截 | `--host-resolver-rules` |
| --- | --- | --- | --- |
| HTTP 302 | 收到 | **收到** | 擋下 |
| 302 到核准主機，再 302 到外部主機 | 收到 | **收到** | 擋下 |
| iframe 的網址以 302 轉到外部主機 | 收到 | **收到** | 擋下 |
| WebSocket | 收到 | **收到** | 擋下 |
| meta refresh、JS 導覽、`window.open` | 收到 | 擋下 | 擋下 |
| iframe、圖片、`fetch` 直接指向外部主機 | 收到 | 擋下 | 擋下 |

**WebRTC 另外量**（審查 PR 時發現，2026-12-21）：在有網卡的容器裡監聽 UDP 與 TCP，讓頁面的程式以 WebRTC 指定那個 IP 位址。

| 方式 | 只有 `--host-resolver-rules` | 再加 `--force-webrtc-ip-handling-policy=disable_non_proxied_udp` |
| --- | --- | --- |
| STUN（UDP） | **收到** 4 個封包 | 擋下 |
| TURN（UDP） | **收到** 8 個封包 | 擋下 |
| 指定對方的位址（UDP） | **收到** 41 個封包 | 擋下 |
| TURN、TURNS（TCP）、WebTransport、`fetch` | 擋下 | 擋下 |

`page.route` 漏掉重新導向是 Playwright 寫明的行為，安裝的 1.65.3 版說明是「The handler will only be called for the first url if the response is a redirect.」。

**正常文章受不受影響**：比較不限制與限制在 `naver.com`、`pstatic.net` 的結果。`14bogang/224508317507`、`edament/224238392216`、`danharutravel/224192039897`、`b_melda/224502579003`、`agrippa0603/224502345639` 兩邊都是 12、23、14、111、4 張；`naver_search/224242858950` 兩邊都是等待圖片逾時。

- 兩邊的耗時沒有可見的差別（單次量測，每篇相差 0.6 秒以內）。
- 照片與正文需要的主機都在這兩個網域底下。被擋掉的只有 Naver 的錯誤回報（`navercorp.com`）與部落格側欄的小工具（`blog.naverblogwidget.com`，一頁最多出現 5 次）。
- `Page.goto` 因為重新導向被擋而拋錯時，10 次裡 10 次都已經先收到 `requestfailed` 事件，所以能分辨「頁面離開 Naver」和其他載入錯誤。

### 量測：看不到的文章（2026-12-21）

從韓文維基百科引用過的 Naver 文章隨機抽 400 篇，直接讀 `/PostView.naver`。313 篇回 200、沒有提示；其餘 87 篇是：

| 情況 | 篇數 | 狀態碼 | 頁面做的事 |
| --- | --- | --- | --- |
| 文章不存在 | 18 | 404 | 跳出刪除說明，轉到這個部落格的文章列表 |
| 部落格不存在 | 8 | 404 | 顯示錯誤頁 |
| 文章已刪除或網址已變更 | 24 | **200** | 跳出同一句刪除說明，轉到 `section.blog.naver.com` |
| 不公開 | 37 | 200 | 跳出 `비공개 글 입니다.`，轉到這個部落格的文章列表 |

刪除說明是 `게시물이 삭제되었거나 다른 페이지로 변경되었습니다.`。只限鄰居閱讀的文章沒有抽到明確的例子。

在真實的瀏覽器裡，現在的擷取程式會得到：

| 文章 | 情況 | 現在的結果 |
| --- | --- | --- |
| `ecopiagp/221501832866` | 文章不存在 | 完成，406 張文章列表的照片 |
| `edament/999999999999` | 文章不存在 | 完成，34 張文章列表的照片 |
| `korailblog/10147348429` | 不公開 | 完成，22 張文章列表的照片 |
| `savethechildrenkr/222008694535` | 不公開 | 完成，13 張文章列表的照片 |
| `dangjin_fc/222208540065` | 部落格不存在 | 15.9 秒之後「等待圖片元素超時」 |
| `afreecatvblog/222091129181` | 刪除說明，狀態碼 200 | 16.4 秒之後「等待圖片元素超時」 |

- 能分辨的訊號（文章文件的狀態碼、提示視窗的文字）在開始擷取後約 1 秒內就都出現了。
- 100 篇正常文章的 `iframe#mainFrame` 網址，經 `normalize_blog_url` 整理之後全部等於文章的正規網址。
- 以 Go 解析器的 User-Agent 讀 10 篇（三種不存在的情況、不公開與正常），桌面版與 `/PostView.naver` 的狀態碼和刪除說明都和上表相同。手機版對不存在的文章回 404，或轉到 `/MobileErrorView.naver`；對不公開的文章回 200 與一頁說明。

## Goals / Non-Goals

**Goals:**

- 擷取用的瀏覽器連不到核准網域以外的任何主機，不論用哪一種方式前往。
- 一般任務不會回傳別篇文章的照片。
- 文章不存在時，兩種任務的查詢都回 404，使用者看得懂原因。
- 正常文章的擷取結果（照片網址、順序、張數）不變。
- 文章頁面被帶離 Naver 時，使用者看到看得懂的說明，維運人員查得到是哪個主機。

**Non-Goals:**

- 提交時不檢查文章存不存在，`POST /api/photos` 與 `POST /api/photos/agent` 的狀態碼不變。同步檢查會讓每次提交多等一次 Naver 的回應，任務服務也要新增對外連線；而且只有「狀態碼 404」查得快，另外近半數要讀頁面內容。
- 不改重送的規則。文章不存在的任務都被 worker 認領過，以同一把 `Idempotency-Key` 重送時照舊算已受理，兩條提交路由回 202，用戶端接著查詢才得到 404。Web 收到 202 就開始查詢，所以看到的說明相同。
- 不特別分辨不公開的文章，也不為它新增說明或狀態碼：使用者要做的事和「讀不到」一樣，是確認網址。
- 不限制協定與連接埠：核准的是主機。
- 不改打包服務，它有自己的核准主機清單；不改 Go 讀取頁面的順序與核准主機。
- 不改瀏覽器的其他啟動參數、等待步驟與圖片元素的選取方式，也不依資源類型阻擋請求。
- 不改 CI。
- 不把 `naver.py` 的頁面擷取與 worker 流程拆成兩個模組。`fix-extraction-image-count-and-order` 的 Non-Goals 把時機寫成「做 #142，或出現第二種擷取方式時」；這次只把新的程式放進自己的模組，不搬動既有程式，讓行為的差異在審查時一眼看得完。拆分以獨立的重構 PR 進行。

## Decisions

### 以 host-resolver-rules 在瀏覽器的網路層限制主機

啟動 Chromium 時多帶兩個參數。第一個讓核准網域以外的主機名稱一律解析失敗，第二個不讓 WebRTC 直接送 UDP：

```text
--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE naver.com, EXCLUDE *.naver.com, EXCLUDE pstatic.net, EXCLUDE *.pstatic.net
--force-webrtc-ip-handling-policy=disable_non_proxied_udp
```

理由：TCP 的連線在建立之前都要經過主機解析，所以不必逐一列舉「前往外部主機的方式」，上面量測的每一種都擋得住。IP 位址也會經過同一套規則，`169.254.169.254`、`127.0.0.1` 與 `[::1]` 都實測擋下。WebRTC 是例外：它對 IP 位址送 UDP 時不經過主機解析，所以要第二個參數。Naver 的文章不需要 WebRTC，量測的文章張數不變。

兩個參數放在同一個常數 `LAUNCH_ARGUMENTS`，呼叫端不會只帶其中一個。

替代方案：

- `page.route` 或 `context.route`（#142 原本的建議）：不採用。HTTP 重新導向與 WebSocket 擋不住，而重新導向正是這個 issue 要擋的主要情況。
- 在 `route` 的處理函式裡自己送出請求、逐跳檢查 `Location`，再把結果交給瀏覽器：不採用。要重做瀏覽器的 cookie 與重新導向處理，正常文章的載入也會變成走這條路，出錯的面積大得多。
- 監聽 `request` 事件，看到外部主機就關閉頁面：不採用。事件發生時請求已經送出，只能事後處理。
- 把照片函式放進 VPC，以網路規則限制對外連線：不採用。需要 NAT 或防火牆的固定費用，只為了一支函式不划算。

### 核准整個 naver.com 與 pstatic.net 網域

清單只有兩個網域，含所有子網域，不逐一列出主機。

理由：量測的 7 篇文章合計用到 27 個 Naver 主機，圖片、程式、樣式與字型分散在不同的子網域。擷取要等的 `egjs-visible` 標記是頁面自己的程式加上的（依類別名稱推斷），漏列一個必要的主機就可能讓所有文章都擷取失敗，而 Naver 可能隨時增減子網域。這兩個網域都由 Naver 管理，要擋的是「Naver 以外」。

替代方案：文件導覽只准 `blog.naver.com`。不採用：量測的文章確實只用到它，但要對文件與子資源用不同的規則，就得回到擋不住重新導向的 `route`。

### 網域清單只寫一份，放在新模組 extraction/browser_hosts.py

新模組持有核准網域的清單，提供三樣東西：由清單組出的啟動參數、判斷主機是否核准的函式，以及記下被擋導覽的物件。啟動參數與 Python 端的判斷都由同一份清單產生，不會改了一邊忘了另一邊。

主機的比對規則：不分大小寫，主機等於核准網域，或以「`.` 加核准網域」結尾才算核准。`evilnaver.com`、`naver.com.evil.test`、`navercorp.com` 與結尾帶句點的 `blog.naver.com.` 都不算，和 Chromium 對規則的解讀一致（14 個主機逐一實測，兩邊結果相同）。

清單是程式裡的常數，不做成環境變數：這是安全邊界，要改就要經過審查與發版。

### 文章頁面離開 Naver 時回固定說明

在瀏覽器環境（context）監聽 `requestfailed` 事件。請求是導覽，而且主機不在核准網域時，記下主機，以及它是不是文章頁面的最上層框架。

擷取結束時，最上層框架的導覽曾經被擋、而且沒有取得任何照片網址，結果就改成三個張數都是 0、`errors` 只有「文章頁面轉往 Naver 以外的網站，無法擷取照片。」一筆。已經取得照片時結果不變，因為照片是在離開之前從文章讀到的。

理由：不處理的話，使用者會看到 `Page.goto: net::ERR_NAME_NOT_RESOLVED at https://blog.naver.com/…` 與後續的英文紀錄。

iframe 被擋時不改結果。文章內容所在的 `iframe#mainFrame` 若被帶離 Naver，會變成「等待圖片元素超時」或「無法讀取這篇文章」：事件發生時這個框架還沒有名稱，無法可靠地和側欄小工具的 iframe 分辨，為了這種情況多一套辨識不划算。紀錄裡仍看得到被擋的主機。

監聽函式不能拋出例外：讀不到請求所屬的框架時，當成不是最上層框架。

### 被擋的導覽每次擷取最多印一行

瀏覽器關閉之後，有任何導覽被擋才以 `helper.log_event` 印一行：

```json
{"event": "extraction_navigation_blocked", "job_id": "…", "main_frame": false, "hosts": ["blog.naverblogwidget.com"]}
```

- `main_frame`：這次擷取是否有最上層框架的導覽被擋。
- `hosts`：被擋的主機，去除重複，依第一次出現的順序，最多 5 個。

理由：側欄小工具一頁會觸發 5 次，逐次印會淹沒真正要看的事件；頁面內容由部落格作者控制，不設上限等於讓外人決定日誌量。`main_frame` 是 `true` 才代表文章頁面被帶走，是值得追查的那一種。子資源被擋不記，因為幾乎每篇文章都有。

紀錄要帶 `job_id`，所以 `download_images_from_naver_blog` 多一個必填參數 `job_id`，只用在這行紀錄。測試裡取代這個函式的替身要跟著接受它。

### 照片只從這篇文章的框架讀取

等到圖片元素之後、讀取之前，確認要讀的框架仍是這篇文章：框架網址經 `normalize_blog_url` 整理之後，等於這次開啟的正規網址。不相等就不讀，任務以「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」失敗。等不到圖片元素時也用同一個檢查決定說明，同一種文章才不會因為文章列表剛好有沒有照片而看到不同的說明。

理由：這一個檢查不需要認得 Naver 的任何提示文字，就能擋下所有「被帶到別頁」的情況，不公開的文章與以後新增的情況都包含在內。文章規則已經認得 `/PostView.naver?blogId=…&logNo=…`，不用另外寫一套比對。

替代方案：只處理不存在的文章，不公開的維持現狀。不採用：兩者走的是同一條路（都被帶到文章列表），抽樣到的不公開文章（37 篇）比狀態碼 404 的（26 篇）還多，留著等於只修一半。

### 文章不存在的依據是 404 或 Naver 的刪除說明

一般任務在瀏覽器環境監聽 `response` 事件與頁面的 `dialog` 事件：文章文件（網址整理後等於正規網址的導覽回應）的狀態碼是 404，或跳出過含有刪除說明的提示視窗、而且要讀的框架已經離開這篇文章或內容就是刪除說明，就記成不存在。放在新模組 `extraction/article_page.py`，和 `browser_hosts.py` 一樣不匯入 `playwright`。

- 頁面載入之後、等到 `mainFrame` 之後各看一次，已經確定不存在就不再等待。擷取應該約 2 秒就結束（推估，驗收時以結果的 `elapsed_time` 確認），現在要 10 到 16 秒。
- 提示視窗不能單獨當成證據：Playwright 分不出它是哪個框架跳的。文章裡嵌入另一篇已刪除的文章時，那一篇也會跳出同一句說明，只看提示視窗會把讀得到的文章說成不存在（審查 PR 時發現，在真實的 Chromium 重現過）。
- 監聽 `dialog` 之後，Playwright 不再自動關閉提示視窗，所以處理函式一定要關閉每一個視窗，否則頁面會停住。

理由：只看 404 會漏掉 50 篇裡的 24 篇。刪除說明是 Naver 的固定句子；以後 Naver 改了文字，那一類文章會變成「無法讀取這篇文章」與 500，不會回傳錯的照片，也不會把存在的文章說成不存在。

替代方案：被帶到 `section.blog.naver.com` 就當成不存在。不採用：登入頁、年齡確認頁這類導向也可能離開文章，憑目的地推論會把讀得到的文章說成不存在。

### Go 在讀不到正文之後才看不存在的證據

`readArticleCandidates` 的讀取順序不變（桌面版、`mainFrame`、手機版），途中只記下有沒有證據：核准主機的文章頁回 404，或頁面含有刪除說明，而且最終網址仍是這篇文章。桌面版、`mainFrame` 與手機版都看。走到原本要回 `errArticleRead` 的地方時，有證據就改回新的 `errArticleNotFound`；讀到正文時證據不影響結果。

理由：既有需求規定桌面版沒有合用的 `mainFrame` 時要讀手機版，保留順序就不必改那個需求；偶發的 404 若手機版讀得到，照樣能完成。代價是不存在的文章會多讀一次手機版。

桌面版轉到另一篇文章時照舊直接失敗，不算證據。

### 失敗種類寫在任務結果的 failure_category

worker 以 `fail` 送出的 `result` 多一個欄位 `failure_category: "article_not_found"`，任務服務原樣保存，查詢路由讀它來決定狀態碼。Python 的常數放在 `data_models.py`，Go 沿用 `worker.go` 既有的失敗分類名稱與紀錄欄位 `failure_category`。這個欄位只在文章不存在時出現。

理由：`fail` 本來就接受任何 JSON 物件的 `result` 並原樣保存，內部 API 的形狀、錯誤代號與檢查都不用改。兩個後端先部署哪一個都可以：舊的任務服務遇到新欄位照常保存、照舊回 500；舊的 worker 不送這個欄位，新的任務服務也照舊回 500。

替代方案：

- 在 `fail` 的請求加新欄位：不採用。任務服務與兩個 worker 要依順序部署，任務文件也要多一個欄位。
- 查詢路由比對 `errors` 的文字：不採用。改一個字就會讓狀態碼失效。

`contracts/job/operations.json` 新增一個 `fail` 的範例，讓 Python 與 Go 的測試都看守這個欄位的名稱與值。

### 文章不存在的任務回 404，其他失敗維持 500

**Supersedes**: switch-web-to-resource-routes / 接受失敗回 500 的語意

`GET /api/jobs/{job_id}` 對 `result.failure_category` 是 `article_not_found` 的失敗任務回 HTTP 404，內容帶 `job_id`、`status: "failed"`、`result` 與最上層的 `error`。其他失敗的任務，以及 `GET /api/packages/{package_id}` 查到的失敗打包，照原本的決定回 HTTP 500 並帶 `status: "failed"`，理由不變：Web 已經把「500 帶 `status`」當成狀態處理。

- 需要最上層的 `error`，因為 Web 對 404 只讀它；帶了之後 Web 不用改，會停止輪詢並原樣顯示說明。
- 「任務不存在」也是 404，但只有 `error`、沒有 `status`，用戶端以此分辨。

理由：文章不存在是請求的對象有問題，不是伺服器出錯。回 500 會讓呼叫端以為可以稍後再試。

替代方案：回 200 帶 `status: "failed"`。不採用：使用者要的是能從狀態碼看出文章不存在。

### 真實 Chromium 的測試手動在映像裡執行，不放進 CI

假的 Playwright 只能證明「有帶參數」與「事件有處理」，證明不了瀏覽器真的這樣運作。新的測試 `apps/backend/tests/test_extraction_in_chromium.py` 直接呼叫 `download_images_from_naver_blog`，用真實的 Chromium 開啟本機伺服器上的文章：

- 以 `docker run --rm` 在連不到外網的 Docker 內部網路（`docker network create --internal`）執行，用 `--add-host` 把 `blog.naver.com`、`section.blog.naver.com` 與 `external.test` 都指到 `127.0.0.1`。正式的啟動參數原封不動，外部主機在沒有限制時是連得到的，所以拿掉限制測試就會失敗。
- 文章網址規則只接受 HTTPS，所以本機伺服器在 443 埠以當場產生的自簽憑證提供服務，測試只替 `new_context` 多加 `ignore_https_errors`。2026-12-21 在映像裡試過，每篇約 1.5 秒，並重現了「不存在的文章回傳文章列表的照片」。
- 只有環境變數 `REAL_BROWSER_TESTS` 是 `1` 才執行，否則略過：devcontainer 與 CI 的 `test` job 都沒有 Chromium。

執行時機寫進 `apps/backend/CLAUDE.md`：升級 Playwright，或修改擷取的瀏覽器設定、導覽與等待步驟時，要在新的映像裡跑一次。

替代方案：在 Backend CI 建好映像之後自動執行。不採用（使用者 2026-12-21 質疑必要性之後收回）：限制只有升級 Chromium 時才可能失效，而升級 Playwright 是少見而且刻意的動作，為了它放寬「`image` job 只能 `docker build`」的看守不划算。

## Implementation Contract

**行為**

- 擷取 worker 啟動的 Chromium 帶有上面那兩個參數，其他啟動參數不變；核准網域以外的主機收不到這個瀏覽器的任何請求。
- 文章不存在：任務 `failed`，`errors` 是「找不到這篇文章，可能已被刪除，或網址有誤。」，查詢回 404。一般任務與 AI 任務相同。
- 不公開的文章：一般任務 `failed`，`errors` 是「無法讀取這篇文章，請確認網址是否正確，或稍後再試。」，查詢回 500。AI 任務原本就是這樣。
- 正常文章的 `image_urls`、順序與三個張數和修改前相同。

**介面**

- 查詢回應（文章不存在）：

  ```json
  {
    "job_id": "00000000-0000-4000-8000-000000000011",
    "status": "failed",
    "error": "找不到這篇文章，可能已被刪除，或網址有誤。",
    "result": {
      "total_images": 0,
      "successful_downloads": 0,
      "failure_downloads": 0,
      "image_urls": [],
      "errors": ["找不到這篇文章，可能已被刪除，或網址有誤。"],
      "failure_category": "article_not_found",
      "elapsed_time": 1.4
    }
  }
  ```

- `extraction.browser_hosts`：核准網域的常數、由它組出的啟動參數、「主機是否核准」的判斷函式，以及記錄 `requestfailed` 事件的物件。只匯入標準函式庫與 `helper`。
- `extraction.article_page`：記錄 `response` 與 `dialog` 事件、回報文章是否不存在的物件，以及「框架是否仍是這篇文章」的判斷函式。只匯入標準函式庫與 `blog_url`。
- `download_images_from_naver_blog(blog_url, job_id)`：`job_id` 必填，回傳型別不變。`DownloadResult` 多一個選填的 `failure_category`，沒有值時 `to_dict()` 不輸出這個欄位。
- Go 的 `JobResult` 多一個 `failure_category`，空值時不輸出。
- 紀錄 `extraction_navigation_blocked`：剛好四個欄位 `event`、`job_id`、`main_frame`、`hosts`，不受 `DEBUG_MODE` 影響，也會收進擷取 log。

**失敗的情況**

- 沒有取得照片時，一般任務依序判斷：文章不存在、最上層框架被帶離 Naver、框架已經不是這篇文章、既有的錯誤。
- 最上層框架的導覽被擋、已有照片：結果不變，只多一行紀錄。iframe 或子資源被擋：結果不變。
- 監聽函式內部出錯：不影響擷取結果。
- 任務文件的 `result` 或 `failure_category` 形狀不對：查詢照舊回 500，不拋出例外。

**驗收**

- `test_browser_hosts`、`test_article_page`、`test_extraction_result`、`test_browser_cleanup`、`test_resource_routes`、`test_job_operation_contracts` 與後端全部單元測試通過；Go 全部測試通過。
- `test_extraction_in_chromium` 在本機映像通過；暫時拿掉啟動參數時「外部主機收不到請求」會失敗，暫時拿掉框架檢查時「不採用文章列表的照片」會失敗。
- 測試環境以真實文章驗收：正常文章的張數不變，不存在的三種情況都回 404，不公開的文章不再回照片。

**範圍**

- 包含：照片函式的瀏覽器與擷取流程、任務服務的查詢路由、Go 讀文章的失敗分類、共用契約的範例、測試、文件、兩個後端的 minor 版號。
- 不包含：Web、打包服務、CloudFormation 模板、CI、提交路由的狀態碼、`naver.py` 的拆分。

## Risks / Trade-offs

- [Naver 把照片或必要的程式搬到新的網域，所有文章都會擷取失敗] → 使用者會看到「等待圖片元素超時」。處理方式是把新網域加進清單並發 patch；要先止血時，照下方的回復方式處理。量測的文章只用到這兩個網域，判斷機率低。
- [Chromium 之後改掉或移除這個參數，限制會無聲失效] → 升級 Playwright 時要在映像裡跑真實瀏覽器的測試，步驟寫在 `apps/backend/CLAUDE.md`。CI 不會擋，漏跑就不會發現；這是不放寬 CI 看守所接受的代價。
- [Naver 改變文章頁的網址形式，正常文章會被當成「不是這篇文章」而全部失敗] → 使用者會看到「無法讀取這篇文章」，處理方式和上一種相同。抽樣的 100 篇都對得上，Go 也已經用同樣的規則在正式環境執行。
- [Naver 改掉刪除說明的文字] → 狀態碼是 200 的那一類會退回「無法讀取這篇文章」與 500，不會回傳錯的照片。
- [文章頁偶發 404 時，存在的文章會被說成不存在] → 說明是「可能已被刪除，或網址有誤」，重新提交就會重新擷取。抽樣沒有遇到這種情況。
- [只限鄰居閱讀的文章沒有量到] → 不論 Naver 怎麼回應，都不會回傳別篇文章的照片；只有 Naver 回 404 或刪除說明時才會被說成不存在。
- [側欄小工具的內容不再載入] → 擷取只讀文章裡的照片元素，量測的文章張數不變。
- [量測用 `linux/arm64`，正式環境是 `linux/amd64`] → 測試環境是 `linux/amd64`，驗收時會再確認一次。

## Migration Plan

1. 一個 PR 包含兩個後端的程式、測試、文件與版號。CI 通過後，以 Deploy Test 部署到測試環境驗收。
2. 合併後由 Backend CD 建立 `backend-v3.2.0`、Backend Go CD 建立 `backend-go-v1.1.0`，先後都可以：只有一邊更新時，文章不存在的任務照舊回 500 或 AI 任務照舊顯示「無法讀取這篇文章」，不會出錯。兩邊都完成後再抽查正式環境。
3. 回復：照 `infra/README.md` 的「標準回復」，revert 這個 PR 並各 bump 比最新 tag 更新的 patch；等不及時照「緊急回復（Python）」或「Go 的緊急回復」，只換有問題的那個後端的映像。已經保存的 `failure_category` 不影響舊版程式。
