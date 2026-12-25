## 1. PR A：模板與權限

- [x] 1.1 依決策「網站改放 S3，由 CloudFront 提供網站與 /api」、「API ID 以參數檔傳入，不從 API Gateway stack 匯入」、「/api/* 不快取，錯誤回應也不快取」與「網站路徑以 CloudFront Function 對應到 index.html」，完成需求「網站與 API 由同一個 CloudFront distribution 提供」：新增 `infra/platform/web-hosting.yaml` 與 `infra/params/prod-web-hosting.json`，內容符合 design 的 Implementation Contract。先寫 `infra/contract/platform/web_hosting_test.go`（分流、快取、錯誤設定、bucket 政策、別名、參數檔與 `ProdApiId` 相同、刪除政策），標上 `spectra-scenario` 標記並確認先失敗；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與主機的 `cfn-lint` 通過。
- [x] 1.2 依決策「憑證使用 *.leoho.app，單獨放在 us-east-1 的 stack」，完成需求「CloudFront 憑證在切換網域之前簽發」：新增 `infra/web-certificate.yaml` 與 `infra/params/prod-web-certificate.json`。先寫 `infra/contract/account/web_certificate_test.go` 檢查網域、驗證方式、沒有 CD workflow 部署它，以及 repo 裡沒有憑證 ARN，並確認先失敗；驗證：同 1.1 的兩項檢查。
- [x] 1.3 [after: 1.1] 依決策「部署權限放在新的 naver-web-account-bootstrap stack」，完成需求「網站的部署權限以最小範圍授予」：新增 `infra/web-account-bootstrap.yaml` 與 `infra/params/naver-web-account-bootstrap.json`。以 AWS 的服務授權參考文件逐一確認 CloudFront 動作支援的資源與條件鍵。先寫 `infra/contract/account/web_account_bootstrap_test.go` 並確認先失敗；驗證：同 1.1 的兩項檢查，加上模板不超過 51,200 位元組。
- [x] 1.4 [after: 1.2, 1.3] `infra/README.md` 寫明三個 stack 的內容、建立順序、`CertificateArn` 這個受保護值、Cloudflare 驗證記錄要長期保留、選用萬用字元憑證的原因，以及清除方式；驗證：逐項對照三份模板與 design，指令使用的 stack 名稱與檔案路徑都存在。
- [x] 1.5 [after: 1.4] 合併 PR A；驗證：CI 通過，合併後沒有任何正式 stack 改變，也沒有新的 release tag。

## 2. 本機建立 stack

- [x] 2.1 [after: 1.5] 擁有者讓 `naver-prod-deployer` 能操作 `naver-web-account-bootstrap`、`us-east-1` 的 `prod-web-certificate` 與它的 ACM 憑證；政策差異與模擬結果先給使用者看過。驗證：政策模擬允許這些操作，對其他專案的資源仍拒絕。
- [x] 2.2 [after: 2.1] 取得使用者同意後，在本機建立 `naver-web-account-bootstrap`；驗證：變更集只有新增一個政策與一個角色，stack 是 `CREATE_COMPLETE` 並已開啟 termination protection。
- [x] 2.3 [after: 2.1] 取得使用者同意後，在本機建立 `prod-web-certificate`，擁有者在 Cloudflare 新增 ACM 給的驗證 CNAME（Proxy status 是 DNS only）；驗證：憑證狀態是 `ISSUED`，這時 `dig +short CNAME naver-blog.leoho.app` 仍是 `leoho0722.github.io.`。
  - spectra-exclude: infrastructure-environments / 網域仍指向 GitHub Pages 時簽發憑證 | 只能在真實環境觀察
- [x] 2.4 [after: 2.2, 2.3] 取得使用者同意後，在本機以正式執行角色建立 `prod-web-hosting`，並放一個測試用的 `index.html`（`Cache-Control: no-cache`）；驗證：以 `curl --connect-to` 逐項確認 spec 範例表的回應，另外在 10 秒內連續送兩次 `GET /api/not-a-route`，兩次回應的 `apigw-requestid` 標頭不同，代表錯誤沒有被快取；目前的網站與 API 仍正常。
  - spectra-exclude: infrastructure-environments / 切換網域之前的實際回應 | 只能在真實環境觀察
  - spectra-exclude: infrastructure-environments / 切換網域之前的實際回應 / 各種路徑的回應 | 只能在真實環境觀察

## 3. PR B：納入平台發版線

- [x] 3.1 [after: 2.4] 依決策「網站主機放在平台發版線」，完成需求「Platform CD deploys the shared infrastructure through CloudFormation」與「部署前確認正式 stack 已經存在」：Platform CD 依序更新 `prod-photo-storage`、`prod-api-gateway`、`prod-web-hosting`，Platform CI 在網站主機的模板或參數檔變更時執行，`infra/platform/VERSION` 升到 1.5.0。先更新 `infra/contract/workflows/platform_cd_test.go` 與 `platform_ci_test.go` 並確認先失敗；驗證：Dev Container 內 `infra/contract` 的 `go test -race -count=1 ./...` 與主機的 `actionlint` 通過，`infra/README.md` 的「Platform CI 與 Platform CD」列出三個 stack。
  - spectra-exclude: delivery-pipelines / Release a platform version / Take over the imported photo storage stack without changes | 只能在真實環境驗證；證據是 change move-photo-bucket-to-storage-stack 任務 4.6。
- [x] 3.2 [after: 3.1] 合併 PR B 並由 Platform CD 部署 1.5.0；驗證：`platform-v1.5.0` tag 存在，`prod-web-hosting` 回報沒有變更或只有預期的變更，再確認一次 2.4 的回應，目前的網站仍可擷取與下載。
