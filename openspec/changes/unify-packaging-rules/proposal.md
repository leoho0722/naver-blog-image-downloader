## Why

一般任務與 AI 任務的 ZIP 打包規則不同（GitHub issue #64）：一般任務直接把網址最後一段解碼後當檔名，下載不限主機並自動跟著轉址，打包前也不檢查任務狀態。後果是同名的兩張照片（或 `indices` 重複）只留下一張，`..%2F` 解碼後可能寫出暫存資料夾、ZIP 裡也出現 `../` 開頭的項目，而後端沒有檢查 `blog_url` 的網域（#93），所以一般任務會去下載任意主機的網址。#61 已把打包程式拆到 `apps/backend/src/packager/`，現在統一規則只要改這一處，而且要在拆出打包服務（#65）之前完成。

2026-12-10 啟用前的調查（14 篇真實文章，11 篇擷取完成、共 302 張照片）發現，一般擷取也會產生 `blogfiles.pstatic.net` 的照片（1 篇文章中 14 張有 3 張），它不在原本的核准清單內；照原計畫上線，這類照片會下載失敗。使用者決定把它加進核准清單。補跑 5 篇後，另一篇業配文章開頭嵌了一張 `www.revu.net`（韓國部落客業配平台）的活動聲明圖；它不是 Naver 的圖片主機，使用者決定不加進清單，依設計擋下。

## What Changes

- 一般任務改用 AI 任務那一套 ZIP 內檔名規則：清掉危險字元、大小寫不重複、檔名不超過 255 個 UTF-8 位元組；無法使用原始檔名時叫 `photo_<相簿位置>.jpg`，編號是照片在相簿中的位置，不再是這次選取範圍裡的順序。
- 一般任務的下載也只限核准的 HTTPS 圖片主機：每次轉址都重新檢查，最多跟隨 4 次，不再自動跟隨轉址。
- 核准的圖片主機從兩個擴充為三個：`postfiles.pstatic.net`、`mblogthumb-phinf.pstatic.net`，加上 `blogfiles.pstatic.net`。Python 與 Go 的核准清單、模板裡的主機清單都跟著改。
- 被擋下的網址或轉址目的地，在 CloudWatch 留下一行 JSON 紀錄（`event: "image_host_blocked"`，不受 `DEBUG_MODE` 影響），也寫進打包 log。
- **行為變更**：打包前要求任務已完成，一般任務沒有完成時同樣回 HTTP 409，訊息依任務種類與狀態決定（AI 任務的訊息不變）；原本一般任務在這種情況回 202、之後打包失敗。
- 圖片主機清單的環境變數從 `AI_IMAGE_HOSTS` 改名為 `IMAGE_HOSTS`，Python 與 Go 都改。Deploy Test 的模板一律取自 `main`，所以分兩個 PR：
  - 第一個 PR 讓兩份模板同時提供新舊兩個名稱：新名稱 `IMAGE_HOSTS` 是擴充後的三個主機，舊名稱 `AI_IMAGE_HOSTS` 維持原本兩個。Go 的核准清單同時加入 `blogfiles.pstatic.net`（環境設定只能從核准清單挑選）。程式仍讀舊名稱，實際使用的清單不變，行為不變。後端升為 patch 2.0.6，Go 升為 patch 1.0.4。
  - 第二個 PR 讓程式改讀新名稱並移除舊名稱，同時統一打包規則、Python 的核准清單加入 `blogfiles.pstatic.net`。後端升為 minor 2.1.0，Go 升為 patch 1.0.5。
- 啟用前先在測試環境用 12 篇以上、來自不同部落格、擷取完成的真實文章，確認一般擷取產生的 Naver 圖片主機都在核准清單內；部落客嵌入的外部網站圖片依設計擋下，只列在結果表。

使用者會看到的變化：
- 檔名裡的空白、括號等字元改成 `_`。例如 `IMG 1234 (1).jpg` 變成 `IMG_1234__1.jpg`：結尾的 `_` 會和其他開頭結尾的 `.`、`_`、`-` 一起去掉，所以不是 issue 寫的 `IMG_1234__1_.jpg`。
- 同名照片的第二張加上 `_2`。
- 網址沒有副檔名時，檔名補上 `.jpg`。例如 `photo?type=w3840&ext=.png` 從 `2.png` 變成 `photo.jpg`。
- 任務還沒完成就要求打包，會立刻收到 409。
- 放在 `blogfiles.pstatic.net` 的照片（例如只以 `src` 嵌入的 GIF、PNG），一般任務與 AI 任務都照常下載。
- 部落客嵌入的外部網站圖片（例如 `www.revu.net` 的業配活動聲明圖）不再打包進一般任務的 ZIP：該張算下載失敗，其他照片照常打包。AI 任務原本就不收這類圖片。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-image-packaging`：
  - 「Package action accepts job_id and optional indices」：已完成的檢查與 409 改為適用所有任務。
  - 「Python validates downloads from AI extraction jobs」：改名，並擴大成適用所有任務，核准主機加入 blogfiles.pstatic.net，加入被擋主機的結構化紀錄。
  - 「Regular jobs are packaged without a status check」：改名，只保留打包 worker 的失敗原因，以及打包文件不存在時不建立它。

## Impact

- 受影響的 spec：`backend-image-packaging`
- 受影響的程式碼：
  - `apps/backend/src/packager/fetcher.py`（主機清單與核准主機、網址與轉址檢查、下載、被擋主機的紀錄）
  - `apps/backend/src/packager/filenames.py`（移除一般任務的檔名規則，統一為一套）
  - `apps/backend/src/packager/worker.py`（不再依任務種類選擇規則，傳入紀錄用的欄位）
  - `apps/backend/src/packager/service.py`（拒絕訊息依任務種類決定）
  - `apps/backend/src/jobs/service.py`（`get_packageable` 對所有任務檢查已完成）
  - `apps/backend/src/helper.py`（一律印出的 JSON 紀錄）
  - `apps/backend/src/routes/photos.py`（拒絕訊息傳入任務種類）
  - `apps/backend-go/parser.go`（PR 1：核准清單 `approvedImageHosts` 加入 `blogfiles.pstatic.net`；PR 2：改讀 `IMAGE_HOSTS`，設定錯誤訊息跟著改名）
- 受影響的模板：
  - `infra/photo-resources.yaml`、`infra/ai-parser.yaml`（PR 1 加上三個主機的 `IMAGE_HOSTS`，PR 2 移除 `AI_IMAGE_HOSTS`）
- 受影響的測試：
  - `apps/backend/tests/test_packaging_flow.py`、`apps/backend/tests/test_ai_packaging.py`、`apps/backend/tests/test_ai_image_download.py`、`apps/backend/tests/flow_wiring.py`
  - `apps/backend-go/secret_test.go`、`apps/backend-go/infra_contract_test.go`
  - `infra/contract/shared/photo_resources_test.go`、`infra/contract/aiparser/ai_parser_test.go`
- 受影響的文件：
  - `apps/backend/CLAUDE.md`、`apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`
  - `apps/backend-go/README.md`、`apps/backend-go/worker.go` 的註解
  - `infra/README.md`
- 版號：
  - 後端：`apps/backend/pyproject.toml` 先從 2.0.5 升到 2.0.6，再升到 2.1.0
  - Go：`apps/backend-go/VERSION` 先從 1.0.3 升到 1.0.4，再升到 1.0.5
- 不受影響：Web（只在任務完成後才提供打包，409 時照常顯示後端訊息）、API 路由、S3 存放位置、打包快取鍵。
