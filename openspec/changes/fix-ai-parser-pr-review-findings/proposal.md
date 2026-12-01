## Problem

PR #39（`add-go-agent-photo-parser`，backend 1.6.0、web 1.7.0）的 LKAIKit 審查與後續核對找出以下問題，使用者決定在合併前一併修正：

1. `web-ci.yml` 在 workflow 層級設定 `contents: write`，又把 `github.token` 經 `NODE_AUTH_TOKEN` 交給 `pnpm install`；安裝時任何相依套件的安裝腳本都能讀到可寫入 repo 的 token。
2. `apps/web/.npmrc` 只設定 scope registry，沒有說明驗證從哪裡來，日後排查安裝失敗時容易誤判。
3. Go worker 失敗時把 `"AI 解析失敗：" + parseErr.Error()` 存進任務結果並顯示給使用者。目前解析器回傳的都是固定白話句子，但寫法讓日後任何底層錯誤文字都可能外露。
4. 相簿切換到另一篇結果時會重設下載狀態，但進行中的打包請求或狀態查詢回來後，仍會寫入結果並把瀏覽器導向舊任務的 ZIP。
5. 主規格 `backend-ai-photo-parser` 的情境「Fail fast when the secret cannot be accessed」被放在「Python can look up a stable AI extraction result」底下，與內容不符。
6. 打包時 `indices` 含小於 `-N` 的整數（N 為照片數）會讓整個打包失敗；含非整數時，打包入口計算快取 key 就會出錯。
7. Web 的 API client 把任何 `TypeError` 都當成網路錯誤，包括已收到回應後才發生的程式錯誤，畫面會誤顯示網路錯誤，帶鍵或唯讀的請求還會重送。
8. Web 輪詢到失敗任務時只讀 `result.errors`，後端以頂層 `error` 回報原因時，使用者只看到通用錯誤。
9. 已逾期、既未確認派送也未被認領的 AI 任務，以同一把鍵重送時永遠回 503；Web 會自動重試直到用完次數，最後顯示「服務暫時忙碌」，使用者無從得知要重新提交。

## Root Cause

1. 安裝套件所需的讀取權限與自動修正所需的寫入權限放在同一個 workflow 層級。
2. 驗證設定由 `actions/setup-node` 的 `registry-url` 在執行時產生，repo 內沒有記錄。
3. worker 以錯誤字串組合使用者說明，而不是依錯誤類型選擇固定說明。
4. 打包輪詢只在每次等待計時器後檢查狀態是否已被重設，網路請求的等待結束後沒有再檢查。
5. 第三輪審查補規格時，以「Reject a late completion after timeout」為插入點，該情境屬於另一條需求。
6. 打包入口沒有驗證 `indices` 的型別，worker 只過濾 `i < N`，沒有過濾下界。
7. 網路錯誤的判斷只看例外型別，沒有區分例外發生在 `fetch()` 本身還是之後的處理。
8. store 的失敗分支只處理 `result.errors` 這一種形態。
9. 提交入口的重送處理把「已逾期且未受理」歸入可重試的 503，而這種任務已不可能再被處理。

## Proposed Solution

1. `web-ci.yml` 的 workflow 層級權限降為 `contents: read` 與 `packages: read`，只在推送自動修正的步驟所在的 job 提高為 `contents: write`，且該 job 不把 token 交給安裝套件的步驟。
2. `apps/web/.npmrc` 加註解，說明驗證由 CI 的 `setup-node` `registry-url` 與 `NODE_AUTH_TOKEN` 提供、本機依 README 設定。
3. worker 依錯誤類型對應固定的正體中文說明存進任務，底層錯誤只以分類寫進結構化紀錄。
4. download store 每次開始打包時遞增世代編號，每個等待（計時器或網路請求）結束後都比對世代編號，不同就停止，不寫入結果也不導向 ZIP；`reset` 遞增世代編號。
5. 以 delta 規格把該情境移到「AI extraction records diagnostics and model usage」。
6. 打包入口在 `indices` 不是整數陣列時回 400；worker 略過不在 `-N` 到 `N-1` 範圍內的索引。
7. client 只把 `fetch()` 本身拋出的錯誤歸為網路錯誤，取得回應之後的例外照原樣拋出、不重送。
8. store 在 `result.errors` 為空且頂層 `error` 為非空字串時，顯示該字串。
9. 重送遇到已逾期且未受理的處理中任務時，以條件寫入把任務收斂為逾時失敗，回 500 與逾時說明；條件寫入競爭時重讀後依最新狀態回應。

以上都在原因所在處修正，不是只遮蔽症狀。

## Non-Goals

- 提升版號：PR #39 尚未合併、1.6.0 與 1.7.0 尚未發布，這些修正隨同一次發布上線。
- 處理審查中其餘 20 項可選優化（固定基底映像 digest、`isPublicAddress` 補充網段、文件用語等）；blogId 轉小寫一項因 Naver 對大寫 ID 回 404 而不採用。
- 修改已封存的 `openspec/changes/archive/2026-12-01-add-go-agent-photo-parser/`：封存內容保留歷史原貌。

## Success Criteria

- `web-ci.yml` 的 workflow 層級沒有 `contents: write`，安裝套件的步驟所在的 job 沒有寫入權限；`actionlint` 通過，PR #39 的 Web CI 仍能安裝 LeoKit。
- Go：解析器回傳含內部字樣的錯誤時，任務說明只有固定白話句子；重送已逾期未受理的任務得到 500 與逾時說明，任務變為 `failed`。
- Python：`indices` 含非整數時回 400；含超出範圍的整數時略過該索引，其餘照片照常打包。
- Web：重設後才回來的打包請求或狀態查詢不寫入結果、不導向；收到回應後才發生的 `TypeError` 不被當成網路錯誤；失敗任務只有頂層 `error` 時顯示該字串。
- `spectra coverage` 沒有缺少測試的情境；Go、Python、Web 全部測試通過。

## Impact

- Affected specs: backend-ai-photo-parser、backend-image-packaging、web-download-flow、web-app-foundation、web-blog-input
- Affected code:
  - Modified:
    - .github/workflows/web-ci.yml
    - apps/web/.npmrc
    - apps/backend-go/worker.go
    - apps/backend-go/submit.go
    - apps/backend-go/worker_claim_test.go
    - apps/backend-go/submit_test.go
    - apps/backend/src/routes/photos.py
    - apps/backend/tests/test_ai_packaging.py
    - apps/web/src/lib/stores/use-download-store.ts
    - apps/web/src/__tests__/components/download/DownloadProgress.test.tsx
    - apps/web/src/lib/api/client.ts
    - apps/web/src/lib/api/types.ts
    - apps/web/src/lib/stores/use-blog-input-store.ts
    - apps/web/src/__tests__/lib/api/client.test.ts
  - New: 無
  - Removed: 無
