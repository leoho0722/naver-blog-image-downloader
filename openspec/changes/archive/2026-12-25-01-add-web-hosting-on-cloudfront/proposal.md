## Why

要讓網站以 `https://naver-blog.leoho.app/api` 呼叫 API，網站與 API 必須由同一個網域提供。GitHub Pages 只能放靜態檔案，不能把 `/api` 轉給 API Gateway，所以改用 S3 放網站、CloudFront 在前面依路徑分流。

這是兩個 change 的第一個：先把 AWS 上的主機、憑證與部署權限準備好。網域仍指向 GitHub Pages，使用者不會看到任何變化。第二個 change `02-serve-web-and-api-from-cloudfront` 才發布網站並切換網域。

## What Changes

- 新增模板 `infra/web-certificate.yaml`（stack `prod-web-certificate`，區域 `us-east-1`）：CloudFront 使用的 TLS 憑證，網域是 `*.leoho.app`。
- 新增模板 `infra/platform/web-hosting.yaml`（stack `prod-web-hosting`，區域 `ap-northeast-1`）：不公開的網站 bucket 與 CloudFront distribution。`/api/*` 轉給正式 API Gateway 而且不快取，其他路徑由 bucket 提供。
- 新增模板 `infra/web-account-bootstrap.yaml`（stack `naver-web-account-bootstrap`）：讓正式執行角色能管理網站主機，並新增只能寫入網站 bucket 的發布角色。現有的帳戶基礎模板離大小上限只剩 175 位元組，放不下。
- 平台發版線多更新 `prod-web-hosting`，平台版號升到 1.5.0。
- 三個 stack 第一次都在本機建立；憑證的驗證記錄由擁有者在 Cloudflare 新增。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `infrastructure-environments`：新增網站主機、憑證與發布角色的需求。
- `delivery-pipelines`：Platform CD 更新的 stack 從兩個變成三個，Platform CI 檢查的檔案增加。

## Impact

- Affected specs: `infrastructure-environments`、`delivery-pipelines`
- Affected code:
  - New:
    - infra/web-certificate.yaml
    - infra/web-account-bootstrap.yaml
    - infra/platform/web-hosting.yaml
    - infra/params/prod-web-certificate.json
    - infra/params/prod-web-hosting.json
    - infra/params/naver-web-account-bootstrap.json
    - infra/contract/platform/web_hosting_test.go
    - infra/contract/account/web_account_bootstrap_test.go
    - infra/contract/account/web_certificate_test.go
  - Modified:
    - infra/platform/VERSION
    - infra/contract/deletion.go
    - infra/contract/deletion_test.go
    - infra/contract/platform/paths.go
    - infra/contract/account/paths.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/contract/workflows/platform_ci_test.go
    - .github/workflows/platform-cd.yml
    - .github/workflows/platform-ci.yml
    - infra/README.md
  - Removed: (none)
