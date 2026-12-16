## Why

Web 現在查任務進度、送出打包、查打包進度，都以 `POST /api/photos` 帶 `action` 送到照片函式；查詢是帶 JSON 的 POST，每 3 秒輪詢一次都要先送一次 CORS 預檢。依「後端與 CI/CD 對齊計畫」的路由切換，步驟 A（#67）已讓三條依資源分的路由在 2026-12-16 上線（`backend-v2.3.0`、`platform-v1.3.0`），前置的 #158（路由名稱比對測試）與 #63（Web 經版號關卡部署）也都完成，現在進行步驟 B（#68）：讓 Web 改用新路由。步驟 C（#69）會移除舊 action，並要求建立任務一律帶 Idempotency-Key、只接受單篇文章網址，所以 Web 要在 C 之前先送出這些內容，B 和 C 也要分開上線，讓開著舊頁面的人有時間重新整理。

## What Changes

- 查任務進度改用 `GET /api/jobs/{job_id}`（任務服務），查打包進度改用 `GET /api/packages/{package_id}`（打包服務）。兩種查詢都不帶請求內容與自訂標頭，瀏覽器不再為輪詢送 CORS 預檢。
- 送出打包改用 `POST /api/packages`，請求內容是 `{"job_id": ..., "indices": [...]}`（全部下載時不帶 `indices`）。
- 一般任務的提交仍送 `POST /api/photos`（新路由沒有提交路由，提交在 #69 才改接任務服務），但請求內容只有 `{"blog_url": ...}`，不再帶 `action`：Python 本來就把沒有 `action` 的請求當成提交（`apps/backend/src/routes/photos.py` 的預設值、主 spec `backend-photo-extraction`），所以 1.9.0 送出的提交和 AI 提交同形，#69 不必為它保留 `action` 欄位。每次主動送出都帶一把新的 UUID 作為 `Idempotency-Key`，重試沿用同一把；規則和 AI 提交一致。Python 到 #69 之前不看這把鍵，所以結果不確定時的自動重送可能多建立一個一般任務（擁有者 2026-12-16 同意接受，見 design）。
- API 用戶端新增唯讀的 GET 請求：沿用 30 秒逾時、Lambda proxy 回應的解析、HTTP 500 帶任務狀態時回給呼叫端，以及唯讀請求的自動重送規則。
- 文章網址檢查改成和 Go 後端相同的規則：只接受 `blog.naver.com` 或 `m.blog.naver.com` 上指向單一文章的四種網址寫法，部落格首頁這類網址在送出前就被擋下，不呼叫任何 API；錯誤訊息改成提示要貼單篇文章的網址。這是使用者看得到的行為調整，Web 版號升 minor（1.8.2 → 1.9.0，擁有者 2026-12-16 決定，#68 原本寫 patch）。
- 接受「任務或打包失敗時回 HTTP 500、內容帶 `status: "failed"`」的語意隨新路由定型（擁有者 2026-12-16 決定，#67 留給這一步）。
- 在測試環境實測函式沒有並行名額時，三條新路由由 API Gateway 產生的回應：狀態碼、回應有沒有帶 `access-control-allow-origin`，以及瀏覽器裡的 Web 實際顯示哪一則訊息，記錄在文件裡。
- 回復程序配合 Web 1.9.0 改寫：`prod-api-gateway` 最早可用的 tag 從 `platform-v1.0.0` 改成 `platform-v1.3.0`；要把平台退到 1.3.0 之前，必須先把 Web 退回舊 action 的寫法。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `web-app-foundation`：API 用戶端多了唯讀的 GET 請求；網址檢查服務改成只接受單篇文章網址。
- `web-blog-input`：送出前的網址檢查只接受單篇文章網址；一般任務的提交不帶 `action`、帶 `Idempotency-Key`；兩種提交都以 `GET /api/jobs/{job_id}` 輪詢。
- `web-download-flow`：打包改用 `POST /api/packages`，輪詢改用 `GET /api/packages/{package_id}`。

## Impact

- Web 程式：apps/web/src/lib/api/client.ts、apps/web/src/lib/api/photos.ts、apps/web/src/lib/services/url-validator.ts、四個語系的 apps/web/src/lib/i18n/messages/*.json（`errorInvalidUrl`）；兩個 store（apps/web/src/lib/stores/use-blog-input-store.ts、apps/web/src/lib/stores/use-download-store.ts）不改。
- Web 測試：apps/web/src/__tests__/lib/api/client.test.ts、apps/web/src/__tests__/lib/services/url-validator.test.ts、apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx，以及其他斷言舊路由請求內容的測試。
- 版號：apps/web/package.json 升到 1.9.0；合併後由 Web CD 部署 GitHub Pages 並建立 `web-v1.9.0`。後端與平台都不升版號、不部署。
- 文件：
  - apps/web/CLAUDE.md（API 整合與 CORS 注意）。
  - apps/backend/CLAUDE.md、apps/backend/README.md、apps/backend/docs/README_zh-TW.md、apps/backend/docs/README_en-US.md（「Web 改用新路由是 #68」與並行名額「還沒實測」的段落）。
  - infra/README.md（「模板與 stack 一覽」的並行名額說明、「三條發版線的部署順序」的回復順序、「回復的下限」、「平台的緊急回復」的表格與限制）。
  - 根目錄 README.md（架構圖與流程中 Web 以 `action: "status"` 輪詢的說法）。
- 系統：正式環境的 Web 開始呼叫三條新路由；`prod-api-gateway` 從此不能在 Web 仍是 1.9.0 寫法時回復到 `platform-v1.3.0` 之前，`prod-photo-resources` 的映像下限維持 `backend-v2.3.0`。舊 action 照常可用，開著舊頁面的人不受影響。
- 測試環境：實測並行名額時會暫時修改 `test-photo-resources`，量完以 Deploy Test 部署 `main` 還原（失敗時以未修改的模板建立變更清單還原）；修改用的模板複本放在 repo 外，不進 PR。
- issue：#68 完成後更新 #75 的步驟表（B 的版號欄改成 minor）與 #69 的交接事項（1.9.0 送出的提交形狀、共用網址案例、拒絕訊息、C 的上線訊號、Web 的回復下限）。
