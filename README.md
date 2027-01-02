# Naver Blog Image Downloader

輸入 Naver Blog 網址，自動擷取並批次下載文章中的所有照片。前端為免安裝的 Web App，後端採用 AWS Lambda + API Gateway v2 + 非同步 Polling 架構。

## 系統架構

```mermaid
graph TD
    Web["🌐 Web App<br/>(Vite + React)"]
    APIGW["API Gateway v2<br/>(HTTP)"]
    Photos["照片函式<br/>(Lambda Container)"]
    Jobs["任務服務函式<br/>(Lambda)"]
    Packager["打包服務函式<br/>(Lambda)"]
    S3["AWS S3"]
    S3Jobs["jobs/ — 任務狀態"]
    S3Pkg["packages/ — ZIP 打包"]

    Web -- "提交 / 輪詢 / 打包" --> APIGW
    APIGW -- "POST /api/photos<br/>(blog_url + Idempotency-Key)" --> Jobs
    APIGW -- "GET /api/jobs/{job_id}" --> Jobs
    APIGW -- "POST /api/packages<br/>GET /api/packages/{package_id}" --> Packager
    Packager -- "讀取任務" --> Jobs
    Jobs -- "派送擷取 worker" --> Photos
    Photos -- "認領與寫回結果" --> Jobs
    Jobs --> S3
    Packager --> S3
    S3 --- S3Jobs
    S3 --- S3Pkg
```

## 為何採非同步 Polling

Lambda 執行 Playwright 爬蟲時間常超過 API Gateway 29 秒硬限制，因此改為三段式流程：

1. **Submit**：Web `POST /api/photos`，內容只有 `blog_url`（不帶 `action`），標頭帶 `Idempotency-Key`；任務服務函式立即建立 S3 job → HTTP 202 + `job_id`
2. **背景執行**：任務服務以非同步呼叫派送照片函式的擷取 worker，Playwright 抓圖，結果經任務服務寫入 S3
3. **Polling**：Web 每 3 秒一次 `GET /api/jobs/{job_id}`（由任務服務函式回應），最多 10 分鐘；完成時取回 `image_urls` 清單

下載照片時，打包也是同樣的非同步流程：Web `POST /api/packages`（內容 `job_id`，選了照片時加 `indices`）送出打包，打包服務函式回 `package_id`；之後每 3 秒一次 `GET /api/packages/{package_id}` 輪詢，完成時取回 ZIP 的下載連結。

## Monorepo 結構

```text
apps/backend/     — Python AWS Lambda backend（詳見 apps/backend/README.md）
apps/backend-go/  — Go AI 照片解析服務（測試與正式環境都有部署，有自己的版號與 Backend Go CD，詳見 apps/backend-go/README.md）
apps/web/         — Vite + React 19 + TypeScript Web app（首頁是下載器與產品介紹，詳見 apps/web/CLAUDE.md）
infra/            — CloudFormation 模板、各環境參數檔與一致性測試（詳見 infra/README.md）
openspec/         — Spectra SDD specs 與 change proposals
```

> 行動版 App（Flutter iOS/Android）已於 2026-08-31 停止維護並自 repo 移除。
> 最後一版程式碼與規格保存在 `mobile-v1.6.1` tag，可用
> `git checkout mobile-v1.6.1 -- apps/mobile openspec/specs` 取回。

## 開發環境（Dev Container）

repo 根目錄的 Dev Container 會掛載整個工作區，提供 Node.js 26、pnpm 10、Python 3.12、uv、Go 1.27 與 AWS CLI v2；uv 的版本和 `apps/backend/pyproject.toml` 的 `[tool.uv] required-version` 相同。官方 Anthropic Go SDK v2.15.0 要求 Go 1.25 以上，Go 1.27 可供後續 Go 實作使用。

### 使用 VS Code

在 repo 根目錄開啟 VS Code：

```bash
code .
```

接著執行命令面板中的 `Dev Containers: Reopen in Container`。容器啟動後，在 VS Code 終端機執行下列版本檢查命令。

### 使用 Dev Container CLI

先切換到 repo 根目錄，再啟動並進入容器驗證版本：

```bash
devcontainer up --workspace-folder .
devcontainer exec --workspace-folder . node --version
devcontainer exec --workspace-folder . pnpm --version
devcontainer exec --workspace-folder . python --version
devcontainer exec --workspace-folder . uv --version
devcontainer exec --workspace-folder . go version
devcontainer exec --workspace-folder . aws --version
```

預期輸出分別以 `v26.`、`10.`、`Python 3.12.`、`uv <required-version 的版本>`、`go version go1.27.` 和 `aws-cli/2.` 開頭。這些命令只驗證工具版本，不會登入 AWS。Dev Container 設定不掛載主機 AWS 憑證，也不在映像或設定檔內保存 AWS、GitHub Packages 或 Anthropic 憑證；需要服務存取權時，請在執行階段使用核准的登入方式。

### 在 Dev Container 使用 uv

uv 不是用 Dev Container 的 feature 安裝，而是由 `.devcontainer/Dockerfile` 從固定版本的 uv 映像複製進來。這個映像參照（標籤與摘要）和 `apps/backend/Dockerfile` 逐字相同，`apps/backend/tests/test_build_config_dockerfile.py` 會檢查。升級 uv 時，`required-version`、`apps/backend/Dockerfile` 與 `.devcontainer/Dockerfile` 三處要一起改。

容器內的環境變數 `UV_PROJECT_ENVIRONMENT` 指向 `/home/vscode/.venvs/naver-backend`。在容器內的 `apps/backend` 執行 `uv sync --locked` 時，虛擬環境會建在容器使用者的家目錄，不會用到、也不會覆蓋主機在 `apps/backend/.venv` 建立的虛擬環境（工作區是從主機掛載進來的，兩邊共用同一個資料夾）。

改了 `.devcontainer/` 底下的設定，要重建容器才會生效：VS Code 執行命令面板中的 `Dev Containers: Rebuild Container`，或以 Dev Container CLI 執行 `devcontainer up --workspace-folder . --remove-existing-container`。

### 安裝 GitHub Packages 的 LeoKit

Web 依賴的 LeoKit 發布在 GitHub Packages。先透過核准的本機憑證注入方式，將唯讀套件 token 提供給容器終端機的 `NODE_AUTH_TOKEN` 環境變數。不要將 token 寫入 repo、指令或設定檔。

在 repo 根目錄執行下列命令。暫存的 npm 使用者設定只引用環境變數，不包含憑證值，並會在子 shell 結束時刪除：

```bash
cd apps/web
(
  set -eu
  npm_userconfig_file="$(mktemp)"
  trap 'rm -f "$npm_userconfig_file"' EXIT
  cat > "$npm_userconfig_file" <<'EOF'
//npm.pkg.github.com/:_authToken=${NODE_AUTH_TOKEN}
EOF
  NPM_CONFIG_USERCONFIG="$npm_userconfig_file" pnpm install --frozen-lockfile
)
```

在 Dev Container 內安裝時，pnpm 的套件快取會放在容器使用者家目錄的 `/home/vscode/.local/share/pnpm/store`（由 `.devcontainer/devcontainer.json` 的 `npm_config_store_dir` 指定），不會出現在 repo 內。快取內含 LeoKit 套件內容，根目錄 `.gitignore` 也已排除 `.pnpm-store/`，避免誤提交。

## 快速開始

```bash
# Backend（開發環境與測試；不從本機部署）
cd apps/backend
uv sync

# Web（本機一律連測試環境的 API，.env 的寫法見 apps/web/CLAUDE.md 的「開發規範」）
cd apps/web
pnpm install --frozen-lockfile
pnpm dev --port 4173 --strictPort   # 開發伺服器 http://localhost:4173（測試 API 只放行這個來源）
```

後端沒有本機部署指令：正式環境在合併到 `main` 後經 CloudFormation 自動部署（Python 由 Backend CD，Go AI 解析器由 Backend Go CD，平台的 API Gateway 由 Platform CD，三者各有自己的版號），測試環境由手動觸發的 Deploy Test workflow 部署，細節見 [`infra/README.md`](infra/README.md)。

各元件的完整設定、部署流程與細節請參閱：

- [`apps/backend/README.md`](apps/backend/README.md)
- [`apps/backend-go/README.md`](apps/backend-go/README.md)
- [`apps/web/CLAUDE.md`](apps/web/CLAUDE.md)
- [`infra/README.md`](infra/README.md)（基礎設施操作手冊：模板、參數、部署、回復程序）

## 技術棧速覽

| 元件    | 技術棧                                                   | 部署                         |
| ------- | -------------------------------------------------------- | ---------------------------- |
| Backend | Python 3.12 + Playwright + uv + Docker                   | AWS Lambda (Container) + ECR，經 CloudFormation 部署 |
| Web     | Vite + React 19 + React Router v7 + Zustand + Tailwind 4 | AWS S3 + CloudFront（靜態檔） |

## 版號管理與發布流程

各元件獨立管理 semver，CD workflow 依 version 檔案產生對應 tag 與 GitHub Release：

| 元件       | Version 檔案                  | Tag 格式                | 未 bump 時的 CD 行為       |
| ---------- | ----------------------------- | ----------------------- | -------------------------- |
| backend    | `apps/backend/pyproject.toml` | `backend-v<version>`    | Skip（notice）             |
| backend-go | `apps/backend-go/VERSION`     | `backend-go-v<version>` | Skip（notice）             |
| platform   | `infra/platform/VERSION`      | `platform-v<version>`   | Skip（notice）             |
| web        | `apps/web/package.json`       | `web-v<version>`        | Skip（notice），不部署網站 |

`<version>` 為 semver 三段。每次發版前須先 bump 對應元件的 version 檔案；沒有 bump 時，CD 不會建立 tag 與 Release，只輸出 notice；backend 與 backend-go 也不會建置與部署，platform 與 web 也不會部署（web 的任何修改都要 bump 才會上線），notice 還會逐一列出尚未部署的變更。backend 請在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`），`uv.lock` 裡記錄的專案版號會一併更新；只改 `pyproject.toml` 會讓 CI 的 `uv sync --locked` 失敗。

## CI/CD（GitHub Actions）

各元件皆有獨立的 CI/CD workflow，CI 成功後自動觸發 CD。Backend CD、Backend Go CD、Platform CD 與 Web CD 只處理「本 repo 推送到 `main` 的 commit」：fork 或 PR 觸發的 CI 就算成功，CD 的 job 也不會執行。發版時，Release Notes 直接列出這次範圍內的 commit，不需要 AI 金鑰；發版後在本機以 `release-notes` skill（`.claude/skills/release-notes/SKILL.md`）改寫成分類好的正體中文內容。PR 的審查使用 `/code-review`，規則見 [AGENTS.md](AGENTS.md) 的「程式碼審查」。

| Workflow | 觸發條件 | 說明 |
|----------|----------|------|
| Backend CI | `apps/backend/**`、photo-resources 模板（`infra/photo-resources.yaml`）與其參數檔（測試與正式）、`infra/contract` 的一致性檢查（`shared` 子套件與根套件）變動；`push` 與 PR 的觸發路徑相同 | Ruff lint + format 檢查、Python 單元測試、photo-resources 模板的 `cfn-lint` 與一致性測試 |
| Backend CD | Backend CI 成功（限本 repo 推送到 `main` 的 commit） | 呼叫可重複使用的部署 workflow：建置映像（無 AWS 權限）→ 以 GitHub OIDC 取得正式部署角色，經 CloudFormation 只更新 `prod-photo-resources`（API Gateway 由 Platform CD 部署）→ git tag（`backend-v<version>`）+ Release；版號已發布時略過並輸出 notice，逐一註明後端程式、photo-resources 模板（`infra/photo-resources.yaml`）與它的正式參數檔有沒有尚未部署的變更 |
| Backend Go CI | `apps/backend-go/**`（含版號檔 `VERSION`）、AI 解析器模板與參數檔（測試與正式）、photo-resources 模板（`infra/photo-resources.yaml`）與平台的 API Gateway 模板（`infra/platform/api-gateway.yaml`）或 `infra/contract/**` 變動 | Go 格式、靜態檢查與測試，以及 AI 解析器模板的一致性測試 |
| Backend Go CD | Backend Go CI 成功（限本 repo 推送到 `main` 的 commit） | 呼叫同一個可重複使用的部署 workflow：建置 Go 映像（無 AWS 權限）→ 以 GitHub OIDC 取得正式部署角色，經 CloudFormation 更新 `prod-ai-parser` → git tag（`backend-go-v<version>`）+ Release；版號已發布時略過並輸出 notice，逐一註明 Go 程式、模板與正式參數檔有沒有尚未部署的變更 |
| Platform CI | `infra/platform/**`、API Gateway 與 photo-storage 的參數檔（測試與正式）、網站主機的正式參數檔、`infra/contract` 的平台一致性檢查（`platform` 子套件與根套件）變動；`push` 與 PR 的觸發路徑相同 | 平台模板的 `cfn-lint` 與一致性測試；只讀取、不部署 |
| Platform CD | Platform CI 成功（限本 repo 推送到 `main` 的 commit） | 呼叫可重複使用的部署 workflow：不建置映像 → 以 GitHub OIDC 取得正式部署角色，確認 stack 都存在之後，經 CloudFormation 依序更新 `prod-photo-storage`、`prod-api-gateway` 與 `prod-web-hosting` → git tag（`platform-v<version>`）+ Release；版號已發布時略過並輸出 notice，逐一註明三份平台模板（`infra/platform/photo-storage.yaml`、`infra/platform/api-gateway.yaml`、`infra/platform/web-hosting.yaml`）與各自的正式參數檔有沒有尚未部署的變更 |
| 可重複使用的部署 workflow（`deploy-component.yml`） | 只能被 Backend CD、Backend Go CD 與 Platform CD 呼叫，不會被事件直接觸發 | `build` 與 `deploy` 兩個 job 的全部步驟，`release` job 再呼叫 `release-component.yml`；元件的設定（版號檔、tag 前綴、Dockerfile、stack 清單等）由呼叫端傳入；映像相關輸入選填（Platform CD 不建置映像） |
| 可重複使用的發版 workflow（`release-component.yml`） | 只能被 `deploy-component.yml` 的 `release` job 與 Web CD 的 `release` job 呼叫 | 先檢查發版輸入的格式（不合格就在動到 tag 之前失敗），再整理 commit、產生 Release Notes、建立 tag 之前比對部署內容與 `main`，最後建立 git tag 與 GitHub Release |
| Infra CI | `infra/**`、`.github/workflows/**` 或 `.github/actions/setup-cfn-lint/**` 變動 | 全部模板的 `cfn-lint`、全部 workflow 的 `actionlint`、`infra/contract` 的 gofmt 格式檢查（不符就失敗；來自本 repo 的 PR 會自動修正並推回，再重新檢查）與 `go vet`、整個 `infra/contract` 模組的測試（只檢查，不部署） |
| Deploy Test | 手動執行（`workflow_dispatch`） | 輸入要部署的分支或 commit，建置 Go 與 Python 映像並更新四個測試 stack（缺任何一個就在更新前失敗）；模板與參數檔一律取自 `main`，合併到 `main` 不會部署測試環境 |
| Web CI | `apps/web/**` 變動 | TypeScript 檢查 + Vitest 測試 + Vite build + Prettier 格式檢查 |
| Web CD | Web CI 成功（限本 repo 推送到 `main` 的 commit） | 版號檢查 → 呼叫 Deploy Web 建置網站並上傳到 S3 → git tag（`web-v<version>`）+ Release；網站部署失敗時不建立 tag；版號已發布時略過、不部署網站，並輸出 notice，註明 `apps/web` 有沒有尚未部署的變更，所以任何 Web 修改都要 bump `apps/web/package.json` 的版號才會上線 |
| Deploy Web | 只由 Web CD 呼叫（版號沒有 tag 時）；push 與手動執行都不會直接部署 | Build web app → 確認 `apps/web/dist/` 不含 API Gateway 的網址 → 以 GitHub OIDC 取得只能上傳網站檔案的角色 → 上傳到 S3（`index.html` 最後才換），由 CloudFront 提供 |

## 開發規範與共用準則

所有跨元件的開發準則（正體中文註解、Conventional Commits、Spectra SDD 流程）集中於 [AGENTS.md](AGENTS.md)。各元件專屬規則在各自 `apps/<name>/CLAUDE.md`。
