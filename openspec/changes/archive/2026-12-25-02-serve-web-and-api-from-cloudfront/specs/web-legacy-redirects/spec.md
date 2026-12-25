## REMOVED Requirements

### Requirement: Legacy URL redirects via React Router Navigate

**Reason**: 使用者在 2026-12-25 決定，網站遷移到 CloudFront 後不再保留舊路徑的轉址。
**Migration**: `routes.tsx` 移除所有舊路徑。開啟舊路徑會看到 404 頁面，使用者按「回首頁」就能到 `/`。

### Requirement: No redirect for deep links that require SPA state

**Reason**: 這條需求只限制舊路徑的轉址目的地；轉址全部移除後，就沒有要限制的對象。
**Migration**: 不需要。直接開啟 `/gallery/:blogId` 時仍依 `web-app-foundation` 的規定回到 `/`。

## RENAMED Requirements

FROM: `### Requirement: SPA fallback for direct URL entry on GitHub Pages`
TO: `### Requirement: SPA fallback for direct URL entry`

## MODIFIED Requirements

### Requirement: SPA fallback for direct URL entry

使用者直接開啟 `/api/` 以外、最後一段沒有副檔名的路徑時（SPA 的路徑都是這種形式），正式網站 SHALL 以狀態碼 200 回傳 `index.html`，讓 React Router 在瀏覽器端顯示對應的頁面。沒有對應路由的路徑（包含以前的舊路徑）SHALL 顯示自訂的 `NotFoundPage`。這些路徑 SHALL NOT 顯示 CloudFront 或 S3 的錯誤頁面。最後一段有副檔名的路徑視為檔案，檔案不存在時回 404（見 `infrastructure-environments`）。`/api/` 底下的路徑由 API 回應，不回傳 `index.html`。

#### Scenario: 直接開啟隱私政策

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/privacy`（不是在網站內點選）
- **THEN** CloudFront 以狀態碼 200 回傳 `index.html`，網站顯示 `PrivacyPolicyPage`

#### Scenario: Unknown path renders custom NotFoundPage

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 02-serve-web-and-api-from-cloudfront 任務 3.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 使用者直接開啟 `https://naver-blog.leoho.app/nonexistent`
- **THEN** CloudFront 回傳 `index.html`，SPA 載入，React Router 對應到 `*` 路由，並在 `PublicLayout` 裡顯示自訂的 `NotFoundPage`；使用者不會看到 CloudFront 或 S3 的錯誤頁面

#### Scenario: 舊路徑顯示 404 頁面

- **WHEN** 使用者開啟以前的路徑
- **THEN** 網址不變，`PublicLayout` 裡顯示 `NotFoundPage`，頁面有回到 `/` 的按鈕

##### Example: 不再轉址的舊路徑

| 舊路徑 | 結果 |
| --- | --- |
| `/app` | `NotFoundPage` |
| `/app/web` | `NotFoundPage` |
| `/web/app` | `NotFoundPage` |
| `/web` | `NotFoundPage` |
| `/intro/web` | `NotFoundPage` |
| `/intro/mobile` | `NotFoundPage` |
| `/app/gallery/abc123def456` | `NotFoundPage` |
| `/app/web/gallery/abc123def456` | `NotFoundPage` |
| `/web/app/gallery/abc123def456` | `NotFoundPage` |
