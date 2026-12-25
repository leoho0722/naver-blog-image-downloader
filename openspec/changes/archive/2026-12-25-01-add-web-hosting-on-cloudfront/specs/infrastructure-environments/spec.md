## ADDED Requirements

### Requirement: 網站與 API 由同一個 CloudFront distribution 提供

正式網站主機 SHALL 定義在 `infra/platform/web-hosting.yaml`，只有正式環境，`Environment` 參數只接受 `prod`。模板 SHALL 定義一個放網站檔案的 S3 bucket 與一個 CloudFront distribution，distribution 的網域別名 SHALL 只有 `naver-blog.leoho.app`。

- **網站檔案**：bucket SHALL 封鎖所有公開存取，bucket 政策 SHALL 只允許這個 distribution 讀取（發布角色的權限見需求「網站的部署權限以最小範圍授予」）。最後一段沒有副檔名的路徑 SHALL 提供 `index.html`；有副檔名但不存在的檔案 SHALL 回 404。
- **API**：`/api/*` SHALL 轉到正式 API Gateway 的 `default` stage 的相同路徑。瀏覽器送出的方法、內容、查詢字串與 `Host` 以外的標頭 SHALL 照樣轉送。成功與錯誤的回應都 SHALL NOT 快取，API 的狀態碼與內容 SHALL 原樣送回，SHALL NOT 換成網頁。
- **連線**：`http://` 的請求 SHALL 轉到 `https://`，TLS 最低版本 SHALL 是 1.2。

參數檔的 `ApiId` SHALL 和帳戶基礎參數檔的 `ProdApiId` 相同。bucket 與 distribution 在 stack 刪除或資源被取代時 SHALL 保留，建立失敗回滾時 SHALL 刪除。

#### Scenario: 依路徑分流

- **WHEN** 以 `infra/params/prod-web-hosting.json` 檢查網站主機模板
- **THEN** `/api/*` 的來源是正式 API Gateway，而且停用快取；其他路徑的來源是網站 bucket

#### Scenario: 不公開網站 bucket

- **WHEN** 檢查網站主機模板
- **THEN** bucket 封鎖所有公開存取，bucket 政策只允許同一份模板的 distribution 讀取

#### Scenario: 錯誤回應不快取也不替換

- **WHEN** 檢查 distribution 的錯誤回應設定
- **THEN** CloudFront 支援設定的每個 4xx 與 5xx 狀態碼，快取時間都是 0，而且沒有替代頁面

#### Scenario: 切換網域之前的實際回應

<!-- 只能在真實環境驗證，沒有自動化測試；範例表的組合也是。證據：change 01-add-web-hosting-on-cloudfront 任務 2.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `prod-web-hosting` 已建立，bucket 裡只有測試用的 `index.html`
- **WHEN** 以 `naver-blog.leoho.app` 為主機名稱直接連到 distribution
- **THEN** 憑證有效，而且回應如表列

##### Example: 各種路徑的回應

| 請求 | 回應 |
| --- | --- |
| `GET /` | 200，`index.html` |
| `GET /gallery/abc123def456` | 200，`index.html` |
| `GET /missing.js` | 404 |
| `POST /api/photos`，內容 `{}` | 和直接呼叫 API Gateway 相同的狀態碼與內容 |
| `GET /api/not-a-route` | API Gateway 的 404，不是網頁 |

### Requirement: CloudFront 憑證在切換網域之前簽發

CloudFront 使用的憑證 SHALL 定義在 `infra/web-certificate.yaml`，部署在 `us-east-1`，網域 SHALL 是 `*.leoho.app`，以 DNS 驗證。憑證 stack SHALL 由本機部署，SHALL NOT 由任何 CD workflow 部署。憑證的 ARN SHALL 以 `NoEcho` 參數傳給網站主機模板，SHALL NOT 寫進 repository。

#### Scenario: 憑證模板與 CD 分開

- **WHEN** 檢查憑證模板、參數檔與所有 CD workflow
- **THEN** 憑證的網域是 `*.leoho.app`、驗證方式是 DNS，沒有任何 CD workflow 部署 `prod-web-certificate`，repository 裡沒有憑證 ARN

#### Scenario: 網域仍指向 GitHub Pages 時簽發憑證

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 01-add-web-hosting-on-cloudfront 任務 2.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `naver-blog.leoho.app` 的 CNAME 仍是 `leoho0722.github.io`
- **WHEN** 擁有者在 Cloudflare 新增 ACM 給的驗證記錄
- **THEN** 憑證的狀態變成 `ISSUED`

### Requirement: 網站的部署權限以最小範圍授予

網站主機的部署權限 SHALL 定義在 `infra/web-account-bootstrap.yaml`，由本機部署，SHALL NOT 由任何 CD workflow 部署。

- 附加到正式執行角色的網站政策 SHALL 只允許管理名稱是 `prod-web-hosting-` 開頭的 bucket 本身、同樣前綴的 CloudFront Function，以及網站主機的其他 CloudFront 資源；SHALL NOT 允許讀寫 bucket 裡的物件。AWS 無法再縮小的例外有兩個：存取控制（origin access control）涵蓋帳戶內全部；替 distribution 加標籤時只能檢查標籤值，所以擋不住替其他 distribution 加上網站標籤。
- 發布角色 `naver-publish-prod-web` SHALL 只信任這個 repository 的 `production` environment，條件和正式部署角色相同。它只用來上傳網站檔案，不是需求「Deployments use short-lived role credentials」所說的 deployment role，不傳遞執行角色；該需求對短期憑證與持有 OIDC 權限的 job 的限制仍然適用。它 SHALL 只能讀取 `prod-web-hosting` stack，以及列出、讀取與寫入網站 bucket 的物件；SHALL NOT 能刪除物件、修改 bucket 設定、修改 CloudFront 或更新任何 stack。

#### Scenario: 發布角色只能寫入網站檔案

- **WHEN** 檢查發布角色的信任條件與政策
- **THEN** 只接受 subject `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578:environment:production` 與 audience `sts.amazonaws.com`，允許的動作只有讀取 `prod-web-hosting` stack 與列出、讀取、寫入網站 bucket 的物件

#### Scenario: 執行角色不能讀寫網站檔案

- **WHEN** 檢查附加到正式執行角色的網站政策
- **THEN** S3 的資源只有 `prod-web-hosting-` 開頭的 bucket 本身，不含物件；每個使用 `*` 的 CloudFront 動作，都有標籤條件或寫明不支援限定範圍的原因
