## Context

- 正式 API 是 `ap-northeast-1` 的 API Gateway HTTP API，stage 是 `default`，路由都以 `/api/` 開頭。
- Platform CD 以 `prod-photo-storage`、`prod-api-gateway` 的順序更新 stack，只更新已經存在的 stack，第一次建立都在本機進行。它只使用一個區域。
- `infra/account-bootstrap.yaml` 是 51,025 位元組，直接送出模板的上限是 51,200 位元組。
- `naver-blog.leoho.app` 目前以 CNAME 指到 `leoho0722.github.io`。2026-12-25 查詢 `naver-blog.leoho.app` 的 CAA 記錄，得到的是 `github.io` 的限制：只允許 DigiCert、Let's Encrypt 與 Sectigo 簽發，沒有 Amazon。`leoho.app` 本身沒有 CAA 記錄。
- 正式 API 的 ID 已經寫在 `infra/params/naver-account-bootstrap.json` 的 `ProdApiId`。

## Goals / Non-Goals

**Goals:**

- 以 CloudFormation 建立網站 bucket、CloudFront 與憑證，日常更新由 Platform CD 進行。
- 切換網域之前，就能用正式網域的名稱測試新主機。
- 不影響目前的網站與 API。

**Non-Goals:**

- 不發布網站、不改 Web 程式、不切換網域，這些在 `02-serve-web-and-api-from-cloudfront`。
- 不建立測試環境的網站主機：本機預覽連測試 API 的做法不變。
- 不擋直接呼叫 API Gateway 網址的請求，也不改 API 的節流與 CORS。
- 不加 WAF、存取記錄或自訂的安全標頭。
- 不把 Cloudflare DNS 納入 IaC。

## Decisions

### 網站改放 S3，由 CloudFront 提供網站與 /api

**Supersedes**: serve-web-on-custom-domain / 不搬離 GitHub Pages，也不使用 Cloudflare 的 proxy、快取或 Pages 服務。

使用者選擇全部留在 AWS，沿用現有的 CloudFormation、部署角色與發版線。

- Cloudflare Worker 只轉發 `/api`：網站仍在 GitHub Pages，但 DNS 要改成 proxied，可能影響 GitHub 憑證續簽。
- Cloudflare Worker 同時放網站：要維護的東西最少，但要多管理一個平台與它的部署金鑰。

### 憑證使用 *.leoho.app，單獨放在 us-east-1 的 stack

CloudFront 只接受 `us-east-1` 的 ACM 憑證。

憑證機構簽發前會檢查 CAA，而且會跟著 CNAME 查。`naver-blog.leoho.app` 還指向 GitHub 時，只為它申請的憑證會被 `github.io` 的 CAA 擋下。萬用字元 `*.leoho.app` 檢查的是 `leoho.app`，它沒有 CAA 記錄，所以能在切換網域之前簽好，之後續簽也不受影響。代價是憑證涵蓋所有一層子網域；ACM 的這張憑證不能匯出私鑰，只能用在同一個 AWS 帳戶裡。

憑證 stack 分開，Platform CD 就只需要處理一個區域。憑證建立後幾乎不會改，由本機部署。它的 ARN 含帳號 ID，以 `NoEcho` 參數 `CertificateArn` 在第一次建立 `prod-web-hosting` 時給定，之後沿用前值，和現有的受保護值相同。

### 網站主機放在平台發版線

`infra/platform/web-hosting.yaml` 由 Platform CD 最後更新。它和 API Gateway 都是共用的入口，而且 Web CD 不必取得修改 AWS 資源的權限，只負責上傳檔案。

### API ID 以參數檔傳入，不從 API Gateway stack 匯入

`prod-web-hosting.json` 的 `ApiId` 必須和 `naver-account-bootstrap.json` 的 `ProdApiId` 相同，由合約測試確認。這個值本來就在 repo 裡，而現有規則刻意不匯出 API ID。

### /api/* 不快取，錯誤回應也不快取

`/api/*` 使用 AWS 受管的 `CachingDisabled` 與 `AllViewerExceptHostHeader`，來源路徑是 `/default`，所以 `/api/photos` 會送到 API 的 `/default/api/photos`。`Host` 不能照轉，否則 API Gateway 不認得這個網域。

CloudFront 預設會把來源的錯誤回應快取 10 秒，而且對多數狀態碼忽略 `no-store`。查詢任務狀態是 GET，不處理的話，一次 500 或 503 會在 10 秒內一直重複。所以 CloudFront 支援設定的每個 4xx 與 5xx 狀態碼，都把錯誤快取時間設成 0，而且不設定替代頁面，API 的錯誤內容才會原樣送回瀏覽器。

來源回應逾時設成 60 秒，比 API Gateway 的 30 秒長，逾時由 API Gateway 回應。

### 網站路徑以 CloudFront Function 對應到 index.html

最後一段沒有副檔名的路徑（例如 `/privacy`、`/gallery/abc123`）改成讀取 `/index.html`。函式只掛在網站的行為上。

不用「錯誤時改回 index.html」的設定：那個設定套用到整個 distribution，會把 API 的 403 與 404 換成網頁。

### 部署權限放在新的 naver-web-account-bootstrap stack

- 受管政策 `naver-cfn-exec-prod-web` 附加到既有的 `naver-cfn-exec-prod`，只涵蓋名稱是 `prod-web-hosting-` 開頭的 bucket 與 CloudFront Function，以及網站的 CloudFront 資源。CloudFront 不支援以名稱限定的動作，以標籤條件限定；連標籤也不支援的才使用 `*`，並逐一寫明原因。
- 發布角色 `naver-publish-prod-web` 只信任 `production` environment，只能讀 `prod-web-hosting` 的輸出，以及列出與寫入網站 bucket；不能刪除物件，也不能修改任何 stack。

不精簡現有模板的註解來騰出空間：這次要加的內容遠超過 175 位元組。

## Implementation Contract

`prod-web-hosting` 完成後的行為：

| 請求 | 結果 |
| --- | --- |
| `https://naver-blog.leoho.app/api/...` | 轉到正式 API 的相同路徑，方法、內容、查詢字串與標頭（`Host` 除外）不變，回應不快取 |
| 沒有副檔名的其他路徑 | bucket 的 `index.html` |
| 有副檔名的其他路徑 | bucket 裡的同名檔案；不存在時回 404 |
| `http://` | 轉到 `https://` |
| 直接存取 bucket | 拒絕 |

- 網域別名只有 `naver-blog.leoho.app`，最低 TLS 版本是 `TLSv1.2_2021`，支援 IPv6 與 HTTP/2、HTTP/3，並壓縮回應。
- bucket 封鎖所有公開存取，只有這個 distribution 能讀取；`s3:ListBucket` 也允許，檔案不存在才會是 404 而不是 403。開啟版本保留，舊版本 30 天後刪除。
- stack 輸出 bucket 名稱 `SiteBucketName` 與 distribution 網域 `DistributionDomainName`，都不 export。
- 所有資源都是 `RetainExceptOnCreate` 加上 `UpdateReplacePolicy: Retain`：保留下來的 distribution 仍在使用存取控制、函式與 bucket 政策，CloudFront 會拒絕刪除使用中的存取控制與函式。
- `prod-web-hosting.json` 只有 `Environment`、`ApiId`、`ApiStageName` 與 `DomainName`；`Environment` 只接受 `prod`。

驗收：合約測試、`cfn-lint` 與 `actionlint` 通過；切換網域之前，以 `curl --connect-to naver-blog.leoho.app:443:<distribution 網域>:443` 確認上表。

範圍外：`apps/`、Web CD、GitHub Pages 的設定與 Cloudflare 的 `naver-blog` 記錄都不改。

## Risks / Trade-offs

- [Platform CD 在 `prod-web-hosting` 建立之前執行會失敗] → 先合併模板與權限的 PR，本機建立 stack 之後，才合併把它加進 Platform CD 的 PR。
- [執行角色缺少某個 CloudFront 動作，建立失敗] → 第一次建立就使用正式執行角色；失敗會回滾，不影響現有資源，補上權限後重試。
- [`naver-prod-deployer` 的政策不涵蓋新的 stack 名稱、`us-east-1` 與 ACM] → 擁有者先新增政策版本，內容在執行前先給使用者看。
- [Cloudflare 的憑證驗證記錄被刪除，憑證無法續簽] → `infra/README.md` 寫明要長期保留。
- [多了 CloudFront 與 S3 的費用] → 依目前的使用量估計很小，但沒有實測；切換後一個月以 AWS 帳單確認。

## Migration Plan

1. PR A：三份模板、參數檔、合約測試與文件，不改 Platform CD 更新的 stack 清單與平台版號。`infra/platform/` 底下的檔案必須列在 Platform CD 的 Release Notes 與略過說明清單（既有的合約測試會檢查），所以這兩份清單與 Platform CI 的觸發路徑在這個 PR 就加入網站主機，不會因此部署任何東西。
2. 本機依序部署 `naver-web-account-bootstrap`、`prod-web-certificate`（擁有者在 Cloudflare 加驗證記錄）、`prod-web-hosting`。
3. PR B：Platform CD 的 stack 清單加入 `prod-web-hosting`，平台版號升到 1.5.0。

這三步都不影響使用者。退回時還原 PR B 並升平台版號；不再需要的 stack 由本機刪除，保留的資源依 `infra/README.md` 的「清除保留下來的資源」處理。
