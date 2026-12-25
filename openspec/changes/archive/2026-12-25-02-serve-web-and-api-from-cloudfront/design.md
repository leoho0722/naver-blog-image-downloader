## Context

- 前置條件：`merge-landing-into-downloader-home` 與 `01-add-web-hosting-on-cloudfront` 都已部署並封存。這份 delta spec 以前者改完的內容為準（`/` 是下載器，舊路徑還有轉址）。
- `apps/web/src/lib/config/api.ts` 把 `VITE_API_BASE_URL` 與 `VITE_API_STAGE` 接成前綴，後面再接 `/api/...`。兩個值都來自 repo 的 secret，缺一個就丟錯。
- Web CD 的順序是版號檢查、`deploy-pages.yml`、`release-component.yml`。
- 網域目前由 Cloudflare 的 CNAME 指到 GitHub Pages，正式 API 的 CORS 只允許 `https://naver-blog.leoho.app`。

## Goals / Non-Goals

**Goals:**

- 正式網站只使用 `https://naver-blog.leoho.app` 一個網域。
- 切換網域時網站與 API 不中斷；停用 GitHub Pages 之前，能以改回 DNS 退回。
- 遷移完成後，專案不再使用 GitHub Pages。

**Non-Goals:**

- 不改 API 的路由、內容、節流與 CORS。停用 GitHub Pages 之前，退回時還會用到 CORS；之後要移除時另開 change。
- 不保留舊網址 `https://leoho0722.github.io/naver-blog-image-downloader/` 的轉址：使用者在 2026-12-25 決定不需要。
- 不擋直接呼叫 API Gateway 網址的請求。
- 不改本機開發連測試 API 的做法。
- 不清理網站 bucket 裡的舊檔案。

## Decisions

### API 使用網站自己的網域

**Supersedes**: serve-web-on-custom-domain / 不把 API 掛到自訂網域：使用者看不到 API 網址，`VITE_API_BASE_URL` 與 `VITE_API_STAGE` 不變。

正式建置使用 `VITE_API_BASE_URL=/`，程式把它當成「網站自己的網域」，請求是 `/api/photos`，瀏覽器實際送到 `https://naver-blog.leoho.app/api/photos`。不寫死完整網址，切換網域之前就能用 CloudFront 的網域完整測試。

`VITE_API_STAGE` 改成選填，本機現有的 `.env` 不用改。`VITE_API_BASE_URL` 仍是必填，漏設時不會悄悄打到錯的地方。

值不是秘密，直接寫在 workflow；Web CI 的測試與建置也改用同一個值。切換完成後刪除兩個 repo secret。

### Web CD 改成上傳到 S3

**Supersedes**: 02-align-web-delivery-pipeline / Deploy Pages 改成只由 Web CD 呼叫的 reusable workflow

`deploy-pages.yml` 換成 `deploy-web.yml`，仍只能由 Web CD 呼叫，並保留來源檢查與「拒絕較早嘗試的版號檢查」。

- `build` job 沒有 AWS 權限：安裝套件、建置、確認結果不含 `execute-api`，再上傳成 artifact。
- `publish` job 使用 `production` environment 與 `naver-publish-prod-web` 角色：只下載 artifact，從 `prod-web-hosting` 的輸出取得並遮蔽 bucket 名稱，再上傳檔案；不取出 repo，也不執行 repo 的程式。

### 先上傳資源，最後才換 index.html，不清除快取

`index.html` 是 `no-cache`，CloudFront 最多保留它 1 秒；資源檔名含雜湊，內容改變就是新檔名。所以部署後不需要清除 CloudFront 快取，發布角色也不需要 CloudFront 權限。最後才換 `index.html`，上傳到一半失敗時使用者仍看到完整的舊網站。不刪除舊檔案，開著舊版網頁的分頁才不會壞掉。

### 先發布到 CloudFront，驗證後才切換 DNS

Web CD 部署 1.13.0 時，網域仍指向 GitHub Pages 的 1.12.0，使用者不受影響。以指定連線目標的方式測過新主機之後，擁有者才修改 Cloudflare 的 CNAME，Proxy status 維持 DNS only。DNS 快取期間，兩邊都能正常使用。

### 切換確認後停用 GitHub Pages，不保留舊網址

**Supersedes**: 02-serve-web-and-api-from-cloudfront / GitHub Pages 保留自訂網域設定，只用來轉址

使用者在 2026-12-25 決定不保留舊網址的轉址，也不保留 GitHub Pages 的自訂網域設定。任務 3.3 確認正式網站正常後，移除自訂網域並停用整個 Pages 網站。

只移除自訂網域不夠：Pages 上最後一版的檔案路徑以 `/` 開頭，舊網址會載入不到 JS 與 CSS，只剩空白頁。停用後，舊網址顯示 GitHub 的 404 頁面。

順序是先改 DNS、再停用 Pages。反過來做，網域會在切換完成前中斷。停用之後不再有退回的目的地，所以以 3.3 的驗證結果作為停用的條件，不另外設觀察天數。

擁有者也可以刪除 Cloudflare 上 GitHub 用來驗證網域的 TXT 記錄。它不影響網站，刪不刪都可以。

### GitHub Pages 保留自訂網域設定，只用來轉址

已由上一個決策取代，以下保留原文供查詢。

Pages 停止更新，但不停用，讓舊的 `github.io` 網址繼續轉到新網域，也保留退回的目的地。GitHub 在網域不再指向它之後是否繼續轉址，沒有查到明確保證，所以切換後立即實測。如果停止轉址，就改用 Pages 放一個只做轉址的靜態頁，並移除自訂網域設定。

### 移除所有舊路徑的轉址

**Supersedes**: merge-landing-into-downloader-home / 所有舊路徑都轉到首頁

使用者在 2026-12-25 決定，遷移後可以清除 `routes.tsx` 的 `LEGACY_PATHS`。連同清單與轉址一起刪除，舊路徑交給既有的 `*` 路由，顯示 404 頁面。

這項修改放在 1.13.0：這一版只發布到 CloudFront，切換 DNS 之後使用者才看得到，剛好等於遷移後才生效。切換前與退回時，使用者看到的都是還有轉址的前一版。

`web-legacy-redirects` 這個規格保留，因為直接開啟網址的規定也在裡面；它的 Purpose 改成說明目前的行為。

### 不再依類型決定舊路徑的轉址方式

**Supersedes**: unify-landing-in-apps-web / 舊 URL 相容策略分類

原本把舊路徑分成可以直接開啟與需要記憶體資料兩類，分別決定轉址目的地。轉址全部移除後，這個分類不再需要。

## Implementation Contract

- `routes.tsx`：可以開啟的路徑只有 `/`、`/gallery/:blogId` 與 `/privacy`，其他路徑都由 `*` 路由顯示 404 頁面，沒有 `LEGACY_PATHS`，也沒有轉址用的 `<Navigate>`。
- `API_BASE_URL`：去掉基底網址結尾的 `/`，有 stage 才接 `/<stage>`。`/` 且沒有 stage 時是空字串。
- Web CD：版號沒有 tag 時，建置、上傳到 S3、建立 tag 與 Release；任何一步失敗都不建立 tag。`index.html` 最後上傳。
- 快取：`assets/` 是一年 `immutable`，`index.html` 是 `no-cache`，其他檔案 5 分鐘；`manifest.webmanifest` 的類型是 `application/manifest+json`。
- 隱私政策四個語系的 `thirdParty` 與 `dataTransfer` 都說明 CloudFront，「最後更新」改成修改當天。

驗收：Web 測試、合約測試與 `actionlint` 通過；切換前後以 Chrome 完成擷取與下載，網路請求只送到 `naver-blog.leoho.app/api/` 與照片來源。

範圍外：`apps/backend`、`apps/backend-go` 與 `infra/platform` 都不改。

## Risks / Trade-offs

- [切換後、停用 Pages 之前發現問題] → 把 CNAME 改回 `leoho0722.github.io`。Pages 仍是切換前的版本，直接呼叫 API Gateway，CORS 也還允許。
- [停用 Pages 之後發現問題] → 不能再靠改 DNS 退回；修正或還原程式、升版號，由 Web CD 重新部署到 S3。
- [`/app` 等舊路徑的書籤顯示 404 頁面] → 使用者已接受；頁面上的「回首頁」會到下載器。
- [舊網址的書籤與外部連結失效] → 使用者已接受。repo 裡指到舊網址的連結在任務 2.3 一併改掉。
- [API 請求多經過 CloudFront 一層，可能變慢] → 任務 3.3 比較切換前後查詢任務狀態的時間；目前沒有量測。
- [CloudFront 的逾時或錯誤讓 Web 顯示不同的訊息] → 錯誤內容原樣送回，Web 的重試與錯誤處理不變；任務 3.2 以不存在的路由確認。

## Migration Plan

1. 合併 PR，Web CD 把 1.13.0 發布到 S3。
2. 以 CloudFront 驗證新主機。
3. 擁有者把 Cloudflare 的 `naver-blog` CNAME 改成 distribution 網域。
4. 驗證正式網站。
5. 移除 GitHub Pages 的自訂網域設定並停用 Pages，再刪除不用的 secret。
