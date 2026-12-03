# Backend (AWS Lambda)

[繁體中文](docs/README_zh-TW.md) | [English](docs/README_en-US.md)

部署於 AWS Lambda（容器映像模式）的工具 API，透過模組化路由架構支援多個端點：`/api/photos`（Naver Blog 圖片擷取 + 圖片打包下載，採非同步 Polling）與 `/api/whatsNew`（依 App 版號與語系回傳新功能介紹）。

> 產品定位、系統架構、非同步 Polling 設計脈絡請參閱 monorepo root [README.md](../../README.md)。
> 共用規範（正體中文註解、Conventional Commits、版號管理）請參閱 monorepo root [CLAUDE.md](../../CLAUDE.md)。

## 專案架構

```text
.
├── src/                        # 原始碼
│   ├── app.py                  #   Lambda 入口點，路由分派
│   ├── router.py               #   輕量級路由器（@route 裝飾器）
│   ├── routes/                 #   路由模組套件
│   │   ├── __init__.py         #     匯入所有路由模組
│   │   ├── photos.py           #     /api/photos — 圖片擷取
│   │   └── whats_new.py        #     /api/whatsNew — 新功能介紹
│   ├── data_models.py          #   JobStatus / PackageStatus / PhotoAction enum、DownloadResult dataclass
│   ├── job_store/              #   S3 儲存套件（OOP 架構）
│   │   ├── base.py             #     BaseStore（ABC）
│   │   ├── job.py              #     JobStore — 任務 CRUD
│   │   ├── log.py              #     LogStore — debug log
│   │   ├── package.py          #     PackageStore — 打包任務 CRUD + ZIP 上傳 + 快取索引
│   │   └── whats_new.py        #     WhatsNewStore — 新功能介紹資料
│   ├── helper.py               #   輔助函數（時間計算、除錯輸出）
│   └── response_builder.py     #   HTTP Response Builder
├── tests/                      # 測試
│   └── api.http                #   REST Client API 測試檔
├── mock/                       # 測試用 mock 資料
├── scripts/                    # 管理腳本
│   └── manage_whats_new.py     #   管理 S3 上的 whatsNew JSON（上傳、列出）
├── Dockerfile                  # 容器映像定義
├── requirements.txt            # Python 依賴套件
└── pyproject.toml              # Ruff linter 設定與後端版號
```

> 後端沒有部署腳本或 Makefile 部署目標：Lambda、S3、IAM 與 API Gateway 都由 monorepo 的 [`infra/`](../../infra/README.md) CloudFormation 模板定義，部署流程見下方「部署」。

## 環境變數設定

將 `.env.example` 複製為 `.env`（`.env` 不進版控），只需要填本機開發與管理工具用到的值：

```bash
# AWS 區域（tests/api.http 與 scripts/manage_whats_new.py 使用）
AWS_REGION=your_aws_region

# API Gateway ID（tests/api.http 的 REST Client 測試使用）
API_GATEWAY_ID=your_api_gateway_id

# S3 設定（非同步任務儲存；scripts/manage_whats_new.py 也會讀取）
S3_BUCKET_NAME=your_s3_bucket_name
```

**`.env` 不放 AWS 金鑰。** 部署已全面改走 CloudFormation 與 GitHub OIDC，本機不再需要部署用的金鑰。Lambda 執行時用的環境變數（`S3_BUCKET_NAME`、`DEBUG_MODE`、`AI_IMAGE_HOSTS` 等）由 `infra/photo-resources.yaml` 設定，不在這個檔案裡。

## 部署

後端不從本機部署。所有 AWS 資源都由 [`infra/`](../../infra/README.md) 的 CloudFormation 模板管理，部署由 GitHub Actions 或有核准身分的本機操作完成：

| 環境 | 怎麼部署 | 說明 |
|------|----------|------|
| 正式 | 合併到 `main`，由 **Backend CD** 自動部署 | 以 GitHub OIDC 取得正式部署角色，建好映像後經 CloudFormation 依序更新 `prod-photo-resources` 與 `prod-api-gateway`，兩個 stack 都成功才建立 tag 與 Release。Go 版 AI 解析器（`prod-ai-parser`）有自己的版號與 **Backend Go CD**，不在這裡部署，見 [`apps/backend-go/README.md`](../backend-go/README.md) |
| 測試 | 手動執行 **Deploy Test** workflow（`.github/workflows/deploy-test.yml`） | 輸入要部署的分支或 commit，映像取自該 commit，模板與參數檔一律取自 `main`；合併到 `main` 不會部署測試環境 |
| 帳戶基礎（部署角色、執行角色、ECR repository） | 本機以暫時啟用的 `naver-prod-deployer` 部署 | 不由 CD 部署；步驟見 [`infra/README.md`](../../infra/README.md) |

測試環境的手動觸發方式：

```bash
gh workflow run deploy-test.yml --ref main -f ref=<要部署的分支或 commit>
```

部署出問題時的回復、緊急程序與發版前檢查清單，請看 [`infra/README.md`](../../infra/README.md) 的「回復與緊急程序」與「發版檢查清單」。

### 管理 What's New 內容

`/api/whatsNew` 的內容放在 S3 的 `whatsnew/`，用 `scripts/manage_whats_new.py` 管理，需要寫入權限，所以改用暫時啟用的 `naver-prod-deployer`（平時停用，使用前須取得核准）：

1. **先移除本機 `.env` 中舊的 AWS 金鑰**（`AWS_ACCESS_KEY_ID`、`AWS_SECRET_ACCESS_KEY`、`AWS_SESSION_TOKEN`）。這個腳本會先採用 `.env` 的設定，`.env` 裡有金鑰時，會蓋掉下面的 `AWS_PROFILE`，等於沒有用到 `naver-prod-deployer`。
2. 暫時啟用 `naver-prod-deployer` 的 access key（啟用與停用的方式見 [`infra/README.md`](../../infra/README.md) 的「本機操作身分」）。
3. 以 `AWS_PROFILE` 指定身分執行：

```bash
AWS_PROFILE=naver-prod-deployer uv run --with boto3 scripts/manage_whats_new.py list
AWS_PROFILE=naver-prod-deployer uv run --with boto3 scripts/manage_whats_new.py upload -v 1.5.0 -d mock/
```

4. 用完立刻停用 access key。

## API 使用方式

### `POST /api/photos` — 圖片擷取

#### 提交下載請求

```json
{
  "action": "download",
  "blog_url": "https://blog.naver.com/username/post_id"
}
```

回應（HTTP 202）：

```json
{
  "job_id": "uuid-string",
  "status": "processing"
}
```

#### 查詢任務狀態

```json
{
  "action": "status",
  "job_id": "uuid-string"
}
```

回應（完成，HTTP 200）：

```json
{
  "job_id": "uuid-string",
  "status": "completed",
  "result": {
    "total_images": 10,
    "successful_downloads": 10,
    "failure_downloads": 0,
    "image_urls": [
      "https://postfiles.pstatic.net/...",
      "https://postfiles.pstatic.net/..."
    ],
    "errors": [],
    "elapsed_time": 15.23
  }
}
```

### `POST /api/photos` — 圖片打包（Web 端下載用）

瀏覽器因 CORS 限制無法直接下載 Naver CDN 圖片，透過此功能在伺服器端打包為 ZIP 並產生 pre-signed 下載連結。支援快取：相同 job_id + indices 的重複請求會直接回傳現有 ZIP 的下載連結。

#### 提交打包請求

```json
{
  "action": "package",
  "job_id": "uuid-string",
  "indices": [0, 2, 4]
}
```

`indices` 為選填，省略時打包全部圖片。

回應（新任務，HTTP 202）：

```json
{
  "package_id": "uuid-string",
  "status": "processing"
}
```

回應（快取命中，HTTP 200）：

```json
{
  "package_id": "uuid-string",
  "status": "completed",
  "download_url": "https://s3...presigned-url",
  "file_count": 10,
  "file_size": 52428800
}
```

#### 查詢打包狀態

```json
{
  "action": "package_status",
  "package_id": "uuid-string"
}
```

回應（完成，HTTP 200）：

```json
{
  "package_id": "uuid-string",
  "status": "completed",
  "download_url": "https://s3...presigned-url",
  "file_count": 10,
  "file_size": 52428800
}
```

### `POST /api/whatsNew` — 新功能介紹

依 App 版號與語系從 S3 取得對應的新功能介紹資料。

S3 路徑格式：`whatsnew/<version>/whats_new_<locale>.json`

```json
{
  "version": "1.4.0",
  "locale": "zh-TW"
}
```

回應（HTTP 200）：

```json
{
  "version": "1.4.0",
  "onboarding": [...],
  "whatsNew": [...]
}
```

### 回應欄位說明（photos）

| 欄位 | 說明 |
|------|------|
| `job_id` | 任務 ID（用於輪詢查詢） |
| `status` | 任務狀態（`processing` / `completed` / `failed`） |
| `result.total_images` | 文章中找到的圖片總數 |
| `result.successful_downloads` | 成功取得 URL 的圖片數量 |
| `result.failure_downloads` | 處理失敗的圖片數量 |
| `result.image_urls` | 圖片 URL 清單 |
| `result.errors` | 錯誤訊息清單 |
| `result.elapsed_time` | 處理時間（秒） |

## CI/CD（GitHub Actions）

- **Backend CI**（`.github/workflows/backend-ci.yml`）：`apps/backend/**`、兩份共用模板（`infra/photo-resources.yaml`、`infra/api-gateway.yaml`）、四份對應的參數檔與 `infra/contract/shared/**` 有變動時觸發，包含三個 job：
  - Ruff lint + format 檢查。PR 事件下若檢查失敗會自動 `ruff --fix` 並 commit 回 PR branch；`push` 事件下若偵測到未 format 程式則直接 fail（防繞過）。
  - Python 單元測試。
  - 模板檢查：對兩份共用模板執行 `cfn-lint`，並執行 `infra/contract` 的 `shared` 一致性測試，作為部署到正式環境前的關卡。
- **Backend CD**（`.github/workflows/backend-cd.yml`）：Backend CI 成功後透過 `workflow_run` 觸發。檔案本身只剩觸發條件、來源條件、workflow 層級的權限與 `concurrency`，以及一個傳入 Python 元件設定的呼叫 job；`build`、`deploy`、`release` 三個 job 的步驟在可重複使用的 workflow `.github/workflows/deploy-backend-component.yml`（Backend Go CD 也呼叫它）。每個 job 都只處理「本 repo 推送到 `main` 的 commit」：CI 必須成功、由 `push` 觸發、來源 repository 是本 repo（不是 fork）、分支是 `main`，而且 checkout 的 commit 必須是 `origin/main` 的祖先，否則 job 失敗。
  1. **build**（只有 `contents: read`，沒有任何 AWS 權限）：從 `apps/backend/pyproject.toml` 讀取 `project.version`，組成 `backend-v<semver>` tag；該 tag 已存在即 fail（強制發版前先 bump version）；建構 Docker 映像（context = `apps/backend`）並存成 artifact（保存 1 天）。
  2. **deploy**（`environment: production`，唯一能申請 OIDC token 的 job）：載入 build 建好的映像，以標籤 `<version>-<commit 前 12 碼>` 推送到正式 ECR；再以映像 digest、`infra/params/` 的參數檔與正式 CloudFormation 執行角色，依序更新 `prod-photo-resources` 與 `prod-api-gateway`。這個 job 不安裝任何套件，也不執行該 commit 的腳本。
  3. **release**（只有 `contents: write`）：取得自上次 tag 以來的 commit 記錄（路徑含 `apps/backend`、兩份共用模板與參數檔）；在 macOS runner 以 LKAIKit 的 `lkai`（供應商與模型設定於 `.github/lkai.json`）生成正體中文 Release Notes（fallback: 原始 commit log）；在已部署的 commit 上建立 git tag `backend-v<semver>` 並發布 GitHub Release（title = `Backend v<semver>`）。

**GitHub 設定**：`production` environment（部署分支只允許 `main`）的 secret `AWS_ACCOUNT_ID`；repository secret `LKAI_ANTHROPIC_API_KEY`（Release Notes）。Backend CD 不再使用任何 AWS 金鑰。區域與帳號 ID 的來源：
- **區域**（`ap-northeast-1`）由 `backend-cd.yml` 以輸入 `aws_region` 傳給可重複使用的 workflow，不再讀 `production` environment 的變數 `AWS_REGION`（呼叫端的 job 不能使用 environment，讀不到它）。
- **帳號 ID** `AWS_ACCOUNT_ID` 只存在 `production` environment 的 secret，兩個呼叫端（`backend-cd.yml` 與 `backend-go-cd.yml`）都以同名運算式指名傳入（依 GitHub 文件，呼叫端仍須傳入 secret，即使它只存在 environment 也可以指名傳入）；被呼叫的 workflow 裡宣告 `environment: production` 的 `deploy` job 拿到的是 environment 的值，並在取得 AWS 憑證前檢查它是 12 位數字。沒傳入時 secret 會解析為空字串而不報錯，所以可重複使用的 workflow 把它宣告為 `required: true`（只檢查呼叫端有沒有傳入，不檢查值）。呼叫端另以指名的方式傳入 Release Notes 用的三個 `LKAI_*` 金鑰，不使用 `secrets: inherit`。

**發版流程**：修改 `apps/backend/pyproject.toml` 的 `project.version` → 經 PR merge 到 main → Backend CI 綠 → Backend CD 自動部署並建立 `backend-v<version>` release。程式、共用模板或參數檔有變動都要 bump 版號，沒有 bump 時 Backend CD 在 build job 失敗、不部署。

## Lambda 函式設定

函式的記憶體、逾時、環境變數與執行角色權限都由 `infra/photo-resources.yaml` 管理，每次部署都會套用模板的值；不要在主控台或用 `aws lambda update-function-configuration` 手動改，下次部署會被蓋回。要調整就改模板，經 PR 審查後 bump 後端版號部署。

- **Memory**: 2048 MB
- **Timeout**: 120 秒
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

## 注意事項

1. 圖片擷取（download/status）僅回傳圖片 URL，不下載圖片；打包服務（package/package_status）會實際下載圖片並打包為 ZIP
2. 使用 Chromium 瀏覽器進行網頁操作，會消耗較多記憶體
3. 處理時間取決於文章中的圖片數量
4. S3 中的任務記錄會在 1 天後自動過期清除
