# delivery-pipelines Specification

## Purpose

Delivery pipelines define how CI checks, version gates, production deployments, and releases run for each component. They keep every release line on the same rules so that a merge never deploys, tags, or releases unless the component's own version says it is new.

## Requirements

### Requirement: Release workflows run only for commits pushed to main

Every workflow that deploys to production or creates a release tag, including the Backend CD and Web CD workflows, SHALL run its jobs only when the triggering CI run succeeded for a `push` event on the `main` branch of this repository, and each job that checks out the triggering commit SHALL fail before using it unless that commit is contained in `main`. A CI run for a pull request, including one from a fork whose branch is named `main`, SHALL NOT cause any deployment, tag, or Release.

#### Scenario: Ignore a fork pull request that passes CI

- **GIVEN** a pull request from a fork whose branch is named `main` passes Backend CI and Web CI
- **WHEN** Backend CD and Web CD are triggered by those runs
- **THEN** no job runs, and no image is pushed, no stack is updated, and no tag or Release is created

#### Scenario: Release from a push to main

- **WHEN** a commit pushed to `main` of this repository passes Web CI and the web version has no `web-v` tag
- **THEN** Web CD creates the `web-v<version>` tag and Release on that commit


<!-- @trace
source: 03-unify-version-rule
updated: 2026-12-05
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend/CLAUDE.md
  - infra/README.md
tests:
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
-->

---
### Requirement: Backend CD deploys production through CloudFormation

**部署新版本**：推送到 `main` 的 commit 通過 Backend CI，而且後端版號沒有 release tag 時，Backend CD SHALL 取出 Backend CI 驗證過的那個 commit，建置 Python 映像，以包含版號與 commit 的標籤推送到正式 ECR repository，再以推送後的映像 digest 更新正式的 photo resources stack，並帶入那個 commit 裡這個 stack 的參數檔。Backend CD SHALL NOT 更新正式的 photo storage stack 與正式的 API Gateway stack。既有的映像標籤只有在由同一個 commit 建置時，才 SHALL 被沿用。函式的記憶體、逾時、環境變數，以及執行角色的權限政策 SHALL 來自模板，workflow 的指令 SHALL NOT 改變它們。workflow SHALL 在 stack 更新成功之後，才在部署的 commit 上建立 release tag。Backend CD 的 run SHALL 以整個 run 為單位依序執行。

**版號已經發布過**：後端版號已有 release tag 時，workflow SHALL 成功結束，不建置或推送映像、不更新 stack，也不建立 tag 或 Release；SHALL 以 notice 說明這個版號已經發布過，並對後端程式資料夾、photo resources 模板與它的正式參數檔，各自說明 release tag 之後有沒有變更。release tag 所在的 commit 是這次驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出 warning，判定規則見需求「Release workflows deploy only the latest content of a version」。

**版號或內容不是最新**：驗證的 commit 的後端版號沒有 release tag，而且和最新 `main` 宣告的版號不同時，建置與部署 SHALL 都失敗，不推送映像，也不更新 stack。版號沒有 release tag、和最新 `main` 相同，但部署內容和最新 `main` 不同時，建置或部署 SHALL 依需求「Release workflows deploy only the latest content of a version」失敗。

**Backend CI 的觸發**：推送到 `main` 與 PR SHALL 使用同一組路徑過濾。photo resources 模板或它的參數檔變更時 SHALL 觸發 Backend CI，在部署之前檢查這份模板並執行它的合約檢查。`infra/` 或 `.github/workflows/` 底下的任何變更 SHALL 觸發一個檢查所有模板與 workflow、而且不連到任何部署的 infra 檢查。AI 解析器模板、API Gateway 模板、photo storage 模板，以及 API Gateway 與 photo storage 的參數檔變更時 SHALL NOT 觸發 Backend CI。

#### Scenario: Release a new backend version

- **GIVEN** `apps/backend/pyproject.toml` 的版號沒有 `backend-v` tag
- **WHEN** 通過 Backend CI 的 commit 推送到 `main`
- **THEN** 正式函式執行推送的 digest 所指的映像，並在那個 commit 建立 `backend-v<version>` tag 與 Release

##### Example: Function settings come from the template

- **GIVEN** 模板定義記憶體 2048 MB、逾時 120 秒，`S3_BUCKET_NAME` 是從正式 photo storage stack 匯入的 bucket 名稱
- **WHEN** Backend CD 部署版本 `1.6.1`
- **THEN** 正式函式的記憶體是 2048 MB、逾時是 120 秒，`S3_BUCKET_NAME` 是那個名稱，而且 workflow 沒有執行 `update-function-configuration` 或任何 IAM 政策指令

#### Scenario: Deploy a fix that kept the same version

- **GIVEN** 先前的部署失敗，所以已有一個標著版本 `1.6.1` 與較早 commit 的映像
- **WHEN** 版號相同的較新 commit 在 `main` 上通過 Backend CI
- **THEN** Backend CD 推送標著 `1.6.1` 與較新 commit 的新映像，並部署那個映像

#### Scenario: Do not release after a failed stack update

- **WHEN** 正式 stack 更新失敗，CloudFormation 復原
- **THEN** workflow 失敗，不建立 release tag 或 Release

#### Scenario: Leave the Python production stacks untouched by AI parser template changes

- **WHEN** 只改 AI 解析器模板的 commit 合併到 `main`
- **THEN** Backend CI 不執行，Backend CD 不部署，infra 檢查會檢查這份模板

#### Scenario: Do not deploy an outdated commit

- **GIVEN** 版本 `1.6.2` 的 commit 與之後版本 `1.6.3` 的 commit 依序合併到 `main`，而且沒有 `backend-v1.6.2` tag
- **WHEN** `1.6.2` 那個 commit 的 Backend CI 在 `1.6.3` 的 commit 已經在 `main` 之後才結束
- **THEN** `1.6.2` 那個 commit 的 Backend CD 失敗，不推送映像、不更新 stack，也不建立 tag

#### Scenario: Skip an unchanged backend version

- **GIVEN** 後端版號已有 `backend-v` tag
- **WHEN** 改了 photo resources 模板但沒有 bump 後端版號的 commit 推送到 `main`，並通過 Backend CI
- **THEN** Backend CD 成功結束，不推送映像、不更新 stack、不建立 tag 或 Release；notice 說明三個部署路徑各自在 release tag 之後有沒有變更，並以 warning 說明部署內容在 release tag 之後有變更

##### Example: Template changed after backend-v2.0.2

- **GIVEN** `apps/backend/pyproject.toml` 宣告 `2.0.2`，tag `backend-v2.0.2` 已存在，而且那個 tag 之後有一個 commit 改了 `infra/photo-resources.yaml`
- **WHEN** 那個 commit 在 `main` 上通過 Backend CI
- **THEN** Backend CD 成功結束，不建置映像；一則 notice 說明 `backend-v2.0.2` 已經發布過，逐路徑的 notice 寫 `infra/photo-resources.yaml` 有 1 個 commit 的變更，`apps/backend` 與 `infra/params/prod-photo-resources.json` 沒有變更；warning 指出 `backend-v2.0.2` 並列出 `infra/photo-resources.yaml`

#### Scenario: Merge a contract-only change without a version bump

- **GIVEN** 後端版號已有 `backend-v` tag，而且這次 commit 的上一個 commit 的部署內容和 tag 所在的 commit 相同
- **WHEN** 只改 `infra/contract/shared/` 底下共用模板合約檢查的 commit 推送到 `main`
- **THEN** Backend CI 在這次推送執行；Backend CD 成功結束，不推送映像、不更新 stack、不建立 tag，也不輸出「部署內容有變更」的 warning


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - .github/workflows/release-component.yml
  - CLAUDE.md
  - apps/backend-go/VERSION
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: Platform CD deploys the shared infrastructure through CloudFormation

**檔案位置**：平台發版線的語意化版號 SHALL 寫在 `infra/platform/VERSION`，CloudFormation 模板 SHALL 放在 `infra/platform/` 底下：photo storage 模板是 `infra/platform/photo-storage.yaml`，API Gateway 模板是 `infra/platform/api-gateway.yaml`，網站主機模板是 `infra/platform/web-hosting.yaml`；參數檔 SHALL 留在 `infra/params/`。

**部署新版本**：推送到 `main` 的 commit 通過 Platform CI，而且平台版號沒有 `platform-v<version>` tag 時，Platform CD SHALL 取出 Platform CI 驗證過的那個 commit，以正式部署角色與正式執行角色，先更新正式 photo storage stack，再更新正式 API Gateway stack，最後更新正式網站主機 stack，各自帶入那個 commit 的模板與正式參數檔；SHALL NOT 建置、載入或推送任何映像，也 SHALL NOT 更新正式的 photo resources stack、AI 解析器 stack 或憑證 stack。任何一個 stack 更新失敗時，workflow SHALL NOT 更新排在它後面的 stack。三個 stack 都更新成功之後，workflow 才 SHALL 在部署的 commit 上建立 `platform-v<version>` tag 與 Release。Platform CD 的 run SHALL 以整個 run 為單位依序執行，並使用自己的排隊群組，不等待也不取代 Backend CD 或 Backend Go CD 的 run。

**版號已經發布過**：平台版號已有 tag 時，workflow SHALL 成功結束，不更新 stack，也不建立 tag 或 Release；SHALL 以 notice 說明這個版號已經發布過，並對 photo storage 模板、photo storage 的正式參數檔、API Gateway 模板、API Gateway 的正式參數檔、網站主機模板與網站主機的正式參數檔這六個檔案，各自說明 release tag 之後有沒有變更。release tag 所在的 commit 是這次驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出 warning，判定規則見需求「Release workflows deploy only the latest content of a version」。

**版號或內容不是最新**：驗證的 commit 的平台版號沒有 tag，而且和最新 `main` 宣告的版號不同時，workflow SHALL 失敗，不更新 stack。版號沒有 tag、和最新 `main` 相同，但部署內容和最新 `main` 不同時，workflow SHALL 依需求「Release workflows deploy only the latest content of a version」失敗，不更新 stack。

**Platform CI**：推送到 `main` 與 PR SHALL 使用同一組路徑過濾，涵蓋平台模板與版號檔、兩個環境的 photo storage 與 API Gateway 參數檔、網站主機的正式參數檔、平台合約檢查，以及合約檢查的根套件；SHALL 在部署之前檢查平台模板並執行它們的合約檢查。這些檢查 SHALL 確認 photo storage 模板匯出的 bucket 名稱就是 photo resources 模板匯入的名稱，而且 AI 解析器模板沒有從 photo storage 模板匯入任何東西。photo storage 模板或它的參數檔變更時 SHALL NOT 觸發 Backend CI 或 Backend Go CI。Platform CI SHALL 只讀取 repository，SHALL NOT 部署任何東西。

#### Scenario: Release a platform version

- **GIVEN** `infra/platform/VERSION` 宣告的版號沒有 `platform-v` tag
- **WHEN** 通過 Platform CI 的 commit 推送到 `main`
- **THEN** Platform CD 先以 `infra/platform/photo-storage.yaml` 與 `infra/params/prod-photo-storage.json` 更新 `prod-photo-storage` stack，再以 `infra/platform/api-gateway.yaml` 與 `infra/params/prod-api-gateway.json` 更新 `prod-api-gateway` stack，最後以 `infra/platform/web-hosting.yaml` 與 `infra/params/prod-web-hosting.json` 更新 `prod-web-hosting` stack，不推送映像，並在那個 commit 建立 `platform-v<version>` tag 與 Release

##### Example: Take over the imported photo storage stack without changes

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change move-photo-bucket-to-storage-stack 任務 4.6。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `prod-photo-storage` 已經匯入，之後在本機以和宣告平台版號 `1.1.1` 的 commit 相同的 `infra/platform/photo-storage.yaml` 與 `infra/params/prod-photo-storage.json` 更新過
- **WHEN** Platform CD 部署版本 `1.1.1`
- **THEN** CloudFormation 對 `prod-photo-storage` 回報沒有變更，run 成功，`platform-v1.1.1` tag 與 Release 都存在

#### Scenario: Skip an unchanged platform version

- **GIVEN** 平台版號已有 `platform-v` tag，而且 tag 之後、這次 commit 之前，沒有 commit 改過 `infra/platform/` 與三個正式參數檔
- **WHEN** 只改 `infra/params/prod-api-gateway.json` 的 commit 推送到 `main`，並通過 Platform CI
- **THEN** Platform CD 成功結束，不更新 stack，也不建立 tag 或 Release；notice 寫 `infra/params/prod-api-gateway.json` 有變更，`infra/platform/photo-storage.yaml`、`infra/params/prod-photo-storage.json`、`infra/platform/api-gateway.yaml`、`infra/platform/web-hosting.yaml` 與 `infra/params/prod-web-hosting.json` 在 release tag 之後沒有變更；warning 指出 release tag 並列出 `infra/params/prod-api-gateway.json`

##### Example: 逐份說明 platform-v1.0.0 之後哪個檔案有變更

- **GIVEN** tag `platform-v1.0.0` 已存在，之後只有一個 commit，改了表格第一欄的檔案，沒有 bump 平台版號
- **WHEN** Platform CD 對那個 commit 執行
- **THEN** 只有第二欄的那個路徑寫「有 1 個 commit 的變更」，其他五個路徑寫沒有變更

| 改了哪個檔案 | 寫有變更的路徑 |
| --- | --- |
| `infra/platform/photo-storage.yaml` | `infra/platform/photo-storage.yaml` |
| `infra/params/prod-photo-storage.json` | `infra/params/prod-photo-storage.json` |
| `infra/platform/api-gateway.yaml` | `infra/platform/api-gateway.yaml` |
| `infra/params/prod-api-gateway.json` | `infra/params/prod-api-gateway.json` |
| `infra/platform/web-hosting.yaml` | `infra/platform/web-hosting.yaml` |
| `infra/params/prod-web-hosting.json` | `infra/params/prod-web-hosting.json` |

#### Scenario: Leave the Python release line untouched by API Gateway changes

- **WHEN** 只改 `infra/platform/api-gateway.yaml` 的 commit 合併到 `main`
- **THEN** Backend CI 與 Backend CD 都不執行，Platform CI 檢查這份模板並執行平台合約檢查

#### Scenario: Leave both function release lines untouched by photo storage changes

- **WHEN** 只改 `infra/platform/photo-storage.yaml` 的 commit 合併到 `main`
- **THEN** Backend CI 與 Backend Go CI 都不執行；Platform CI 檢查這份模板，並確認它匯出的 bucket 名稱就是 `infra/photo-resources.yaml` 匯入的名稱，而且 `infra/ai-parser.yaml` 沒有從它匯入任何東西

#### Scenario: Do not release the platform after a failed stack update

- **WHEN** 三個正式 stack 的其中一個更新失敗，CloudFormation 復原
- **THEN** Platform CD 失敗，不建立 `platform-v` tag 或 Release；排在失敗的 stack 後面的 stack 不會更新

#### Scenario: Do not deploy an outdated platform commit

- **GIVEN** 平台版號 `1.0.1` 的 commit 與之後平台版號 `1.0.2` 的 commit 依序合併到 `main`，而且沒有 `platform-v1.0.1` tag
- **WHEN** `1.0.1` 那個 commit 的 Platform CI 在 `1.0.2` 的 commit 已經在 `main` 之後才結束
- **THEN** `1.0.1` 那個 commit 的 Platform CD 失敗，不更新 stack


<!-- @trace
source: 01-add-web-hosting-on-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - AGENTS.md
  - README.md
  - infra/README.md
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/params/naver-web-account-bootstrap.json
  - infra/params/prod-web-certificate.json
  - infra/params/prod-web-hosting.json
  - infra/platform/VERSION
  - infra/platform/web-hosting.yaml
  - infra/web-account-bootstrap.yaml
  - infra/web-certificate.yaml
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/release-component.yml
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/photo-storage.yaml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/account/policy_test.go
  - infra/contract/account/web_account_bootstrap_test.go
  - infra/contract/account/web_certificate_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/web_hosting_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: Skipped releases warn when the version declared on main has no tag

When Backend CD, Backend Go CD, Platform CD, or Web CD skips a run because the version of the verified commit already has a release tag, the run SHALL read the version declared in the same version file on the latest `main`. When that version has no tag with the same release-line prefix, the run SHALL report a warning that names that version and its missing tag, tells the operator to wait first for any CI run of the latest `main` commit and any CD run that is still in progress or waiting, and otherwise to re-run the cancelled or failed CD run for that version. When the version file on the latest `main` cannot be read as a three-part version, the run SHALL instead report a warning that names the version file and states that whether the version declared on `main` is released cannot be confirmed. The skipped run SHALL still succeed without building an image or a production website artifact, updating a stack, deploying the production website, or creating a tag or Release, whether or not the warning is reported. When the version declared on `main` already has a tag, the skipped run SHALL NOT report that warning.

#### Scenario: Warn after a skipped run replaces a waiting deployment

- **GIVEN** a Backend CD run for a newly bumped version was waiting and was replaced by a later-queued run for an older commit whose version is already released
- **WHEN** the replacing run skips
- **THEN** it succeeds and reports a warning that the version declared on `main` has no tag

##### Example: Main declares 2.0.3 after backend-v2.0.2

- **GIVEN** the tag `backend-v2.0.2` exists, `apps/backend/pyproject.toml` on the latest `main` declares `2.0.3`, and no `backend-v2.0.3` tag exists
- **WHEN** a Backend CD run for a commit that declares `2.0.2` skips
- **THEN** the run succeeds, builds no image, and reports a warning that names `2.0.3` and `backend-v2.0.3`

##### Example: Main declares 1.8.3 after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` exists, `apps/web/package.json` on the latest `main` declares `1.8.3`, and no `web-v1.8.3` tag exists
- **WHEN** a Web CD run for a commit that declares `1.8.2` skips
- **THEN** the run succeeds, deploys nothing to the production website, and reports a warning that names `1.8.3` and `web-v1.8.3`

#### Scenario: Stay quiet when the version on main is released

- **GIVEN** the version declared on the latest `main` already has its release tag, and the deployed content of the skipped commit equals that of the commit its own release tag points to
- **WHEN** a run skips because its own version is already released
- **THEN** the run reports the skip notices and no warning about an undeployed version

#### Scenario: Warn when the version on main cannot be read

- **GIVEN** the version file on the latest `main` is missing or does not declare a three-part version
- **WHEN** a run skips because its own version is already released
- **THEN** the run succeeds and reports a warning that names the version file and states that the release state of the version on `main` cannot be confirmed


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/account_ids.go
  - infra/contract/aiparser/doc.go
  - infra/contract/collect.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/environment_view.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/public_entry.go
  - infra/contract/retired_whats_new.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/values.go
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
  - .github/workflows/deploy-web.yml
  - AGENTS.md
  - apps/web/.env.example
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/routes.tsx
tests:
  - apps/backend-go/infra_contract_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_build_rules_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/output_limit_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/process_group_other_test.go
  - infra/contract/workflows/process_group_unix_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
-->

---
### Requirement: Release workflows deploy only the latest content of a version

**比對的對象**：Backend CD、Backend Go CD 與 Platform CD（透過共用的部署 workflow）以及 Web CD，SHALL 比對驗證的 commit 的部署內容，不是只比對版號。各發版線的部署內容如下：

- 會更新 stack 的發版線，SHALL 包含它更新的每個 stack 的模板與正式參數檔；會建置映像的發版線，另外 SHALL 包含它宣告的映像原始碼。
  - Backend CD：`apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/Dockerfile.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock` 與 `apps/backend/src`。
  - Backend Go CD：`apps/backend-go` 底下的所有檔案，但不含結尾是 `_test.go` 的檔案、`testdata` 資料夾與結尾是 `.md` 的檔案。
- 兩個 commit 都沒有的映像原始碼 SHALL 算沒有變更；新增它 SHALL 算部署內容有變更。
- Web CD 不更新 stack，部署內容 SHALL 是 `apps/web` 底下的所有檔案，但不含 `apps/web/src/__tests__` 資料夾、`apps/web/CLAUDE.md` 與 `apps/web/.env.example`。

**部署之前**：驗證的 commit 的版號沒有 release tag，而且和最新 `main` 宣告的版號相同時：

- 部署內容和最新 `main` 不同時，建置 SHALL 在建置或推送映像之前，或在建置正式網站的檔案之前失敗。
- 會更新 stack 的發版線，部署 SHALL 在取得 AWS 憑證之前重新取得 `main` 再檢查一次，內容不同時失敗，不推送映像，也不更新 stack。
- Web CD 在部署正式網站之前 SHALL NOT 再檢查一次，因為它的部署 job 沒有取出 repository 的內容。
- 失敗的 run SHALL NOT 建立 tag 或 Release；錯誤訊息 SHALL 列出不同的檔案，並告訴操作者這個版號會由最新 `main` commit 的 CD run 部署。

**建立 release tag 之前**：stack 更新完成或正式網站部署完成之後，release SHALL 再取得一次最新的 `main`：

- `main` 宣告的版號不同，而且 release 和部署在同一次嘗試執行時，SHALL 建立這次部署的版號的 release tag 與 Release。
- `main` 宣告的版號相同時，SHALL 比對部署內容；不同時 SHALL 失敗，不建立 release tag 或 Release。錯誤訊息 SHALL 說明正式環境已經在執行驗證的 commit 的內容、這個版號會由 `main` 上較新 commit 的 CD run 部署並建立 release tag，並列出不同的檔案。
- 取不到 `main`、讀不到它的版號，或無法比對內容時，SHALL 失敗，不建立 release tag 或 Release；錯誤訊息 SHALL 告訴操作者排除原因之後重跑整個 run 的所有 job。
- release 開始時 release tag 已經存在，SHALL 改依需求「Releases complete an existing release tag without moving it」處理，這個判斷在拒絕只重跑 release 之前，也取代上面的比對。
- release tag 不存在而且只重跑 release 時，SHALL 改依需求「Releases refuse a re-run of only the release」處理，取代上面的比對。

最後這次取得 `main` 之後才合併、版號相同而部署內容不同的 commit 不在比對範圍內；它的 CD run 會略過，並輸出下面的 warning。

**版號已有 release tag**：驗證的 commit 的版號已有 release tag 時，run SHALL 照舊略過並成功結束。

- release tag 所在的 commit 是驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出一則 warning，指出 release tag、說明列出的檔案和已發布的內容不同而且要再 bump 版號才會部署，並列出那些檔案。
- 部署內容相同時 SHALL NOT 輸出這則 warning。
- 驗證的 commit 是 release tag 所在 commit 的祖先時 SHALL NOT 輸出這則 warning，並 SHALL 說明 release tag 已經包含驗證的 commit 的內容。

**輸入錯誤**：發版線宣告的映像原始碼在建置資料夾以外、沒有建置映像卻宣告映像原始碼，或建置映像卻沒有宣告映像原始碼時，SHALL 在建置之前失敗。

#### Scenario: Do not deploy content that main has replaced under the same version

- **GIVEN** commit A 宣告沒有 release tag 的版號，A 之後合併到 `main` 的 commit B 宣告相同的版號並改了部署內容
- **WHEN** commit A 的 CD run 在 commit B 已經在 `main` 之後才開始
- **THEN** A 的 run 失敗，不建置或推送映像、不更新 stack、不建置或部署正式網站，也不建立 tag；錯誤訊息列出 B 改的檔案，由 B 的 run 部署並在 B 建立 release tag

##### Example: A parameter fix merged before the platform release

- **GIVEN** commit A 把 `infra/platform/VERSION` 改成 `1.0.1`，commit B 維持 `1.0.1` 並改了 `infra/params/prod-api-gateway.json`，兩者都在 `main`，而且沒有 `platform-v1.0.1` tag
- **WHEN** Platform CD 對 commit A 執行
- **THEN** 它失敗，不更新 stack，不建立 `platform-v1.0.1` tag，錯誤訊息列出 `infra/params/prod-api-gateway.json`

##### Example: A .dockerignore fix merged before the backend release

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 而且只改 `apps/backend/.dockerignore`，兩者都在 `main`，而且沒有 `backend-v2.1.8` tag
- **WHEN** Backend CD 對 commit A 執行
- **THEN** 它在建置映像之前失敗，不建立 `backend-v2.1.8` tag，錯誤訊息列出 `apps/backend/.dockerignore`

##### Example: A Dockerfile.dockerignore added before the backend release

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 而且只新增 `apps/backend/Dockerfile.dockerignore`，兩者都在 `main`，而且沒有 `backend-v2.1.8` tag
- **WHEN** Backend CD 對 commit A 執行
- **THEN** 它在建置映像之前失敗，不建立 `backend-v2.1.8` tag，錯誤訊息列出 `apps/backend/Dockerfile.dockerignore`

##### Example: A page fix merged before the web release

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`，兩者都在 `main`，而且沒有 `web-v1.8.2` tag
- **WHEN** Web CD 對 commit A 執行
- **THEN** 它在建置正式網站的檔案之前失敗，不部署任何東西，不建立 `web-v1.8.2` tag，錯誤訊息列出 `apps/web/src/App.tsx`

#### Scenario: Check the content again before deploying

- **GIVEN** commit A 的建置檢查時，部署內容和當時最新的 `main` 相同，而且 A 屬於會更新 stack 的發版線
- **WHEN** A 的部署在取得 AWS 憑證之前重新取得 `main`，而這個 `main` 已包含 commit B，B 的版號相同、部署內容不同
- **THEN** A 的部署失敗，不推送映像、不更新 stack，也不建立 tag

#### Scenario: Do not create the release when main changed during the deployment

- **GIVEN** commit A 的部署通過內容檢查，也已經更新 stack 或部署正式網站，而且它的版號沒有 release tag
- **WHEN** A 的 release 在建立 release tag 之前取得的 `main` 包含版號相同、部署內容不同的 commit B
- **THEN** A 的 release 失敗，不建立 release tag 或 Release，錯誤訊息列出 B 改的檔案；由 B 的 run 部署並在 B 建立 release tag

##### Example: A Go fix merged during the stack update

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.7`，A 的部署已經更新 `prod-ai-parser`，commit B 維持 `1.0.7` 並改了 `apps/backend-go/article.go`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它失敗，不建立 `backend-go-v1.0.7` tag 或 Release，錯誤訊息列出 `apps/backend-go/article.go`

##### Example: A page fix merged during the website deployment

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，Web CD 已把 A 部署到正式網站，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它失敗，不建立 `web-v1.8.2` tag 或 Release，錯誤訊息列出 `apps/web/src/App.tsx`；B 的 Web CD run 部署 B，並在 B 建立 `web-v1.8.2`

#### Scenario: Release the deployed version when main moved to a newer version

- **GIVEN** commit A 的部署已經更新一個沒有 release tag 的版號的 stack
- **WHEN** 和部署在同一次嘗試執行的 A 的 release，取得的 `main` 包含宣告不同版號的 commit B
- **THEN** A 的 release 在 A 建立它的版號的 release tag 與 Release

##### Example: A Go version bump merged during the stack update

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.7`，A 的部署已經更新 `prod-ai-parser`，commit B 把 `apps/backend-go/VERSION` 改成 `1.0.8` 並改了 `apps/backend-go/article.go`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它在 commit A 建立 `backend-go-v1.0.7`，由 B 的 run 部署 `1.0.8`

#### Scenario: Deploy when only content outside the deployed content changed

- **GIVEN** commit A 宣告沒有 release tag 的版號，A 之後合併、版號相同的 commit B 只改部署內容以外的檔案
- **WHEN** commit A 的 CD run 在 commit B 已經在 `main` 之後才開始
- **THEN** A 的 run 照常部署，並在 A 建立 release tag

##### Example: A Go test change after the Go version bump

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.6`，commit B 維持 `1.0.6` 而且只改 `apps/backend-go/parser_test.go` 與 `apps/backend-go/README.md`
- **WHEN** Backend Go CD 在 commit B 已經在 `main` 之後對 commit A 執行
- **THEN** 它部署 commit A，並在 commit A 建立 `backend-go-v1.0.6`

##### Example: A web test change after the web version bump

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，commit B 維持 `1.8.2` 而且只改 `apps/web/src/__tests__/routes.test.tsx` 與 `apps/web/CLAUDE.md`
- **WHEN** Web CD 在 commit B 已經在 `main` 之後對 commit A 執行
- **THEN** 它把 commit A 部署到正式網站，並在 commit A 建立 `web-v1.8.2`

#### Scenario: Warn when a released version's deployed content changed

- **GIVEN** 這個版號的 release tag 指到 commit A，A 之後合併的 commit B 維持那個版號並改了部署內容
- **WHEN** commit B 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不建置映像或正式網站的檔案、不更新 stack、不部署正式網站，也不建立 tag；輸出一則 warning，指出 release tag 並列出 B 改的檔案

##### Example: A template fix after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，commit B 維持 `2.1.7` 並改了 `infra/photo-resources.yaml` 與 `apps/backend/src/app.py`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-v2.1.7` 並列出 `infra/photo-resources.yaml` 與 `apps/backend/src/app.py`

##### Example: A Dockerfile.dockerignore added after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，commit B 維持 `2.1.7` 而且只新增 `apps/backend/Dockerfile.dockerignore`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-v2.1.7` 並列出 `apps/backend/Dockerfile.dockerignore`

##### Example: A fix merged after the last check before the release tag

- **GIVEN** commit A 的 `1.0.7` 的 release 在 commit B 合併之前取得 `main`，commit B 維持 `1.0.7` 並改了 `apps/backend-go/article.go`，`backend-go-v1.0.7` 建立在 A
- **WHEN** Backend Go CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-go-v1.0.7` 並列出 `apps/backend-go/article.go`

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** tag `web-v1.8.2` 指到 commit A，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** Web CD 對 commit B 執行
- **THEN** run 成功結束，不部署任何東西到正式網站，輸出的 warning 指出 `web-v1.8.2` 並列出 `apps/web/src/App.tsx`

#### Scenario: Stay quiet when only content outside the deployed content changed after a release

- **GIVEN** 這個版號的 release tag 指到 commit A，commit B 的上一個 commit 的部署內容和 A 相同，commit B 維持那個版號而且只改部署內容以外的檔案
- **WHEN** commit B 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不輸出「部署內容有變更」的 warning

##### Example: A Python test change after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，A 的下一個 commit B 維持 `2.1.7` 而且只改 `apps/backend/tests/test_workers.py`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，也不輸出「部署內容有變更」的 warning

#### Scenario: Stay quiet when the release tag is on a newer commit

- **GIVEN** commit A 與 A 之後合併的 commit B 宣告相同的版號，B 改了部署內容，那個版號的 release tag 指到 B
- **WHEN** commit A 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不建置映像、不更新 stack、不建立 tag，不輸出「部署內容有變更」的 warning，並說明 release tag 已經包含 A 的內容

##### Example: An older commit skipped after backend-v2.1.8 was created on a newer commit

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 並改了 `apps/backend/src/app.py`，tag `backend-v2.1.8` 指到 commit B
- **WHEN** Backend CD 對 commit A 執行
- **THEN** run 成功結束，不建置映像，也不輸出「部署內容有變更」的 warning

#### Scenario: Reject image sources outside the build context

- **WHEN** 從 `apps/backend` 建置映像的發版線把 `apps/web/src` 宣告成映像原始碼
- **THEN** 建置在建置映像之前失敗


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - .github/workflows/deploy-web.yml
  - AGENTS.md
  - apps/web/.env.example
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/routes.tsx
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
-->

---
### Requirement: Web CD deploys the website only for a new web version

正式網站 SHALL 只由 Web CD 部署，而且和每個 release workflow 一樣，只在 Web CI 對推送到 `main` 的 `push` 成功之後才部署。推送到 `main` 本身 SHALL NOT 部署正式網站，手動啟動的 workflow 也 SHALL NOT 部署正式網站。

Web CD SHALL 讀取驗證的 commit 裡 `apps/web/package.json` 頂層的 `version`。這個版號沒有 `web-v<version>` tag 時，才 SHALL 從驗證的 commit 建置並發布正式網站；部署成功之後，才 SHALL 在驗證的 commit 建立 `web-v<version>` tag 與標題是 `Web v<version>` 的 Release。版號已有 tag 時，Web CD SHALL 成功結束，不建置或部署網站，也不建立 tag 或 Release，網站 SHALL 繼續提供上次部署的內容。部署失敗時，Web CD SHALL NOT 建立 tag 或 Release。

下列任一情況，Web CD SHALL 在建置網站之前失敗：

- `apps/web/package.json` 頂層的 `version` 讀不出單一一個三段版號。
- 檔案不是合法的 JSON，或頂層的 `version` 不是剛好一個；鍵名以 JSON 的跳脫寫法表示時也 SHALL 算同一個鍵。
- 以 Node.js 再讀一次同一個檔案，得到的值不同；比對時 SHALL 保留值結尾的換行。

每次會建置或部署正式網站的嘗試，SHALL 使用同一次嘗試裡做的版號檢查：重跑時沿用較早嘗試的版號檢查，Web CD SHALL 在建置或部署網站之前失敗，網站與 `web-v` tag SHALL 維持不變。

每次部署 SHALL 先上傳 `index.html` 以外的檔案，全部成功之後才上傳 `index.html`；SHALL NOT 刪除網站 bucket 裡既有的檔案，讓已經開啟舊版網頁的分頁仍能載入它的檔案。`index.html` SHALL 帶 `Cache-Control: no-cache`，`/assets/` 底下檔名含雜湊的檔案 SHALL 帶一年期的 `immutable` 快取，其他檔案的快取時間 SHALL 不超過 5 分鐘。

取得 AWS 憑證的 job SHALL 只使用發布角色 `naver-publish-prod-web`，SHALL NOT 取出 repository 的內容、安裝套件或執行 repository 的程式，只能上傳同一次執行建置好的檔案。

#### Scenario: Release a new web version

- **GIVEN** 驗證的 commit 宣告的 web 版號沒有 `web-v` tag
- **WHEN** Web CI 對那個 commit 推送到 `main` 的檢查成功之後，Web CD 執行
- **THEN** Web CD 從那個 commit 建置並部署正式網站，接著在那個 commit 建立 release tag 與 Release

##### Example: Web 1.8.2 after web-v1.8.1

- **GIVEN** tag `web-v1.8.1` 已存在，驗證的 commit 在 `apps/web/package.json` 宣告 `"version": "1.8.2"`
- **WHEN** Web CD 對那個 commit 執行
- **THEN** 正式網站提供從那個 commit 建置的網站，tag `web-v1.8.2` 與 Release `Web v1.8.2` 指到那個 commit

#### Scenario: Keep the released site when the web version is unchanged

- **GIVEN** 驗證的 commit 改了網站，但維持已有 `web-v` tag 的 web 版號
- **WHEN** Web CD 對那個 commit 執行
- **THEN** run 成功結束，不建置也不部署任何東西，不建立 tag 或 Release，正式網站繼續提供上次部署的內容

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** tag `web-v1.8.2` 已存在，驗證的 commit 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** Web CD 對那個 commit 執行
- **THEN** run 成功結束，正式網站仍提供 `web-v1.8.2` 的內容，不建立 `web-v` tag

#### Scenario: Do not deploy the website directly from a push

- **WHEN** 改了 `apps/web` 的 commit 推送到 `main`
- **THEN** 在 Web CI 對那個 commit 成功，而且 Web CD 確認它的 web 版號沒有 tag 之前，沒有任何 workflow run 部署正式網站

#### Scenario: Do not release after a failed website deployment

- **GIVEN** 驗證的 commit 的 web 版號沒有 tag
- **WHEN** Web CD 的正式網站部署失敗
- **THEN** Web CD 不建立 `web-v` tag 或 Release

#### Scenario: Refuse a web version that cannot be read consistently

- **WHEN** 驗證的 commit 裡 `apps/web/package.json` 頂層的 `version` 讀不出單一一個三段版號、頂層有兩個以上的 `version`，或 Node.js 從同一個檔案讀到不同的值
- **THEN** Web CD 在建置網站之前失敗，不建立 tag 或 Release

##### Example: Reading the web version

| `apps/web/package.json` | 結果 | 說明 |
| --- | --- | --- |
| 頂層有 `"version": "1.8.2",` | 讀到 `1.8.2` | 正常情況 |
| 頂層有 `"version": "1.8",` | 建置前失敗 | 不是三段版號 |
| 只有巢狀物件裡有 `version` | 建置前失敗 | 沒有頂層的版號 |
| 沒有 `version` 鍵 | 建置前失敗 | 缺少版號 |
| 頂層先有 `"version":"9.9.9"`，再有 `"version": "1.8.2"` | 建置前失敗 | 頂層有兩個 `version` |
| 頂層先有 `"\u0076ersion": "9.9.9"`，再有 `"version": "1.8.2"` | 建置前失敗 | 跳脫寫法是同一個鍵，頂層有兩個 `version` |
| 頂層的 `version` 是 `1.8.2` 加結尾的換行，另一行的文字讀到 `1.8.2` | 建置前失敗 | 兩次讀到的值不同 |

#### Scenario: Refuse to deploy the website with a version check from an earlier attempt

- **GIVEN** 一個 Web CD run 的版號檢查成功，但正式網站部署失敗
- **WHEN** 只重跑那個 run 失敗的 job，沿用較早嘗試的版號檢查
- **THEN** Web CD 在建置或部署網站之前失敗，並要求重跑所有 job，網站與 `web-v` tag 維持不變

##### Example: Re-running only the failed publish job after web-v1.8.3 was released

- **GIVEN** web `1.8.2` 的 run A 在正式網站部署失敗，之後 run B 部署了 web `1.8.3` 並建立 `web-v1.8.3`
- **WHEN** 有人只重跑 run A 失敗的 job
- **THEN** run A 在建置網站之前失敗，正式網站仍提供 `1.8.3`，不建立 `web-v1.8.2` tag

#### Scenario: 檔案上傳到一半失敗時保留原本的網站

- **GIVEN** 正式網站提供 `web-v1.13.0` 的內容
- **WHEN** Web CD 部署 `1.13.1`，上傳 `/assets/` 底下的檔案時失敗
- **THEN** `index.html` 沒有被更換，正式網站仍提供 `1.13.0` 的內容，不建立 `web-v1.13.1` tag

#### Scenario: 上傳檔案的快取設定

- **WHEN** 檢查 Web CD 上傳檔案的步驟
- **THEN** 上傳順序與每類檔案的 `Cache-Control` 如表列，而且沒有刪除檔案的動作

##### Example: 檔案類別

| 順序 | 檔案 | `Cache-Control` |
| --- | --- | --- |
| 1 | `assets/` 底下的檔案 | `public, max-age=31536000, immutable` |
| 2 | `index.html` 以外的其他檔案 | `public, max-age=300` |
| 3 | `index.html` | `no-cache` |


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/deploy-component.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - .github/workflows/deploy-web.yml
  - AGENTS.md
  - apps/web/.env.example
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/routes.tsx
tests:
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
-->


---
### Requirement: Release lines run the cross-line contract checks before deployment

Each CI workflow that a release workflow waits for SHALL run, before it succeeds, the contract checks of every other release line that read the templates or the source it releases. The `infra/contract/platform` checks SHALL take the path of the AI route from the constant `agentPhotoPath` in `apps/backend-go/http.go`, read with a Go source parser, and SHALL compare it with the route key and the invoke permission path of the AI route in the API Gateway template; they SHALL fail, naming the file and the constant, when the constant cannot be found or its value is not a single string literal, and SHALL NOT be skipped in that case. Platform CI, Backend CI, and Backend Go CI SHALL each run the whole `infra/contract/platform` package, which also compares the exports of the photo resources template and the AI parser template with the imports of the API Gateway template and reports export names that collide. Adding these checks SHALL NOT change the path filters of any CI workflow, and SHALL NOT change the `go test` command of Platform CI. When one of these checks fails, the CI run SHALL fail, so the release workflow that waits for it SHALL NOT deploy.

#### Scenario: Run the cross-line checks in each CI

- **WHEN** the listed CI workflow runs for a push to `main` or a pull request
- **THEN** it runs the listed packages in a step without `if` and without `continue-on-error`, and fails when any check in them fails

##### Example: cross-line checks by CI

| CI workflow | Release workflow that waits for it | `infra/contract` packages it runs |
| --- | --- | --- |
| Platform CI | Platform CD | the root package and `infra/contract/platform`, unchanged |
| Backend CI | Backend CD | the root package, `infra/contract/shared`, and `infra/contract/platform` |
| Backend Go CI | Backend Go CD | the root package, `infra/contract/aiparser`, and `infra/contract/platform` |

#### Scenario: Stop a platform release whose AI route no longer matches the Go handler

- **GIVEN** a commit that changes the path of the AI route in `infra/platform/api-gateway.yaml`, but not `agentPhotoPath` in `apps/backend-go/http.go`
- **WHEN** the commit is pushed to `main`
- **THEN** Platform CI fails, and Platform CD does not update any stack or create a `platform-v` tag

#### Scenario: Stop a Go release whose handler path no longer matches the AI route

- **GIVEN** a commit that changes `agentPhotoPath` in `apps/backend-go/http.go`, but not the AI route in `infra/platform/api-gateway.yaml`
- **WHEN** the commit is pushed to `main`
- **THEN** Backend Go CI fails, and Backend Go CD does not build an image, update a stack, or create a `backend-go-v` tag

#### Scenario: Refuse a Go handler path that cannot be read

- **GIVEN** `apps/backend-go/http.go` as listed
- **WHEN** the `infra/contract/platform` checks read the path of the AI route from it
- **THEN** the reading has the listed outcome

##### Example: Go handler sources

| `apps/backend-go/http.go` | Outcome |
| --- | --- |
| declares `agentPhotoPath = "/api/photos/agent"` in a `const` block | reads `/api/photos/agent` |
| has no constant named `agentPhotoPath` | fails, naming `apps/backend-go/http.go` and `agentPhotoPath` |
| declares `agentPhotoPath = apiPrefix + "/agent"` | fails, naming `apps/backend-go/http.go` and `agentPhotoPath` |

#### Scenario: Stop a backend release whose new export collides with another release line

- **GIVEN** a commit that adds to `infra/photo-resources.yaml` an export whose name equals an export of `infra/ai-parser.yaml`
- **WHEN** the commit is pushed to `main`
- **THEN** Backend CI fails, and Backend CD does not build an image, update a stack, or create a `backend-v` tag


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Backend CD reads the backend version consistently

版號檔使用 `pyproject` 格式時，共用部署 workflow 的 build job SHALL 以 TOML 解析器再讀一次後端版號，並和共用的 `read_version` 函式讀到的版號比對。

- 這個步驟 SHALL 緊接在版號步驟之後、部署內容檢查之前，SHALL NOT 設定 `if` 與 `continue-on-error`，所以不論這次是略過還是部署都會執行。
- 步驟 SHALL 以 `python3 -I -c` 使用 Python 標準函式庫的 `tomllib` 讀取版號檔的 `project.version`，讓 Python 不會從工作目錄匯入模組；SHALL NOT 安裝任何套件，也 SHALL NOT 執行 repository 裡的任何檔案。
- 比對時 SHALL 保留 `project.version` 結尾的換行，不因為 shell 取值去掉換行而當成相同。
- 版號檔無法解析、沒有 `project.version`，或 `project.version` 和 `read_version` 讀到的版號不同時，步驟 SHALL 失敗，錯誤訊息指出檔案與兩個值；build job SHALL NOT 建置或上傳映像，release workflow 因此 SHALL NOT 更新 stack，也 SHALL NOT 建立 tag 或 Release。
- 版號檔使用其他格式時，步驟 SHALL 成功結束，不做比對。

#### Scenario: Refuse a backend version that cannot be read consistently

- **GIVEN** 驗證的 commit 裡的 `apps/backend/pyproject.toml` 如表列
- **WHEN** Backend CD 對那個 commit 執行
- **THEN** 交叉比對步驟的結果如表列

##### Example: pyproject versions

| `apps/backend/pyproject.toml` 的 `[project]` 表 | `read_version` 讀到的版號 | `tomllib` 讀到的版號 | 結果 |
| --- | --- | --- | --- |
| `version = "3.0.6"` | `3.0.6` | `3.0.6` | 通過 |
| `description` 是含有 `version = "9.9.9"` 這一行的多行字串，後面是 `version<TAB>= "3.0.6"` | `9.9.9` | `3.0.6` | 失敗，指出 `apps/backend/pyproject.toml`、`9.9.9` 與 `3.0.6` |
| `description` 是含有 `version = "3.0.6"` 這一行的多行字串，後面是 `version<TAB>= "3.0.6\n"` | `3.0.6` | `3.0.6` 加一個換行 | 失敗，指出 `apps/backend/pyproject.toml` |

#### Scenario: Ignore a tomllib module in the working directory

- **GIVEN** 步驟的工作目錄有一個 `tomllib.py`，被匯入時會寫入一個標記檔，而且 `apps/backend/pyproject.toml` 有 `version = "3.0.6"`
- **WHEN** 執行交叉比對步驟
- **THEN** 步驟通過，標記檔不存在

#### Scenario: Skip the cross-check for plain-text version files

- **GIVEN** 發版線從純文字版號檔讀取版號，例如 `infra/platform/VERSION`
- **WHEN** 它的 CD 執行 build job
- **THEN** 交叉比對步驟成功結束，沒有執行 `python3`


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/platform-cd.yml
  - README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: Deployment gates decide on one snapshot of main

The build and the deployment of the shared deployment workflow used by Backend CD, Backend Go CD, and Platform CD, and the version job of Web CD, are deployment gates. In each deployment gate, the version check SHALL perform the single fetch of `main` shared by the version check and the content check, record the commit that `main` pointed to, and check the version of the verified commit against that recorded commit, while the content check SHALL compare the deployed content against the same recorded commit (`Verify commit is on main` fetches `main` separately solely to verify that the commit is contained in `main`). The content check of a gate SHALL NOT fetch `main` again. When the content check receives no recorded commit, or a value that is not a full commit SHA, it SHALL fail without building or pushing an image, updating a stack, or building or deploying the production website, and its error SHALL state that the content could not be compared. A commit that reaches `main` after a gate fetched it SHALL be checked by the next gate or by the release before the release tag is created, as defined by the requirement "Release workflows deploy only the latest content of a version". The release of `release-component.yml` already reads the version and the deployed content from one fetch of `main` and SHALL keep doing so.

#### Scenario: Keep the gate on its snapshot when main bumps only the version file

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that changes only the version file reaches `main` before the content check of that build runs
- **THEN** the content check compares A with the recorded commit, passes, and the deployment of A, which fetches `main` again before obtaining AWS credentials, fails with the error that the version of A is not the version declared on `main`

##### Example: A platform bump during the build of platform 1.0.1

- **GIVEN** commit A declares `infra/platform/VERSION` `1.0.1`, no `platform-v1.0.1` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C changes only `infra/platform/VERSION` to `1.0.2` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `1.0.1` is not the version declared on `main`

#### Scenario: Report the newer version instead of replaced content

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that build runs
- **THEN** the content check does not fail with the error that a newer commit of the same version replaced the deployed content, and the deployment of A fails before obtaining AWS credentials with the error that the version of A is not the version declared on `main`

##### Example: A backend bump to 2.1.9 during the build of 2.1.8

- **GIVEN** commit A declares `apps/backend/pyproject.toml` version `2.1.8`, no `backend-v2.1.8` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C bumps the version to `2.1.9` and changes `apps/backend/src/app.py` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `2.1.8` is not the version declared on `main`

#### Scenario: Keep the Web version job on its snapshot when main moves to a newer version

- **GIVEN** the version job of Web CD for commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that version job runs
- **THEN** the content check compares A with the recorded commit and passes, Web CD deploys A to the production website, and the release of A, running in the same attempt, creates the release tag and Release of the version of A on A

##### Example: A web bump to 1.8.3 during the version job of 1.8.2

- **GIVEN** commit A declares `apps/web/package.json` version `1.8.2`, no `web-v1.8.2` tag exists, and the version job of A recorded `main` at A
- **WHEN** commit C bumps the version to `1.8.3` and changes `apps/web/src/App.tsx` after the version check and before the content check of that version job
- **THEN** the content check passes against A, Web CD deploys A, the release of A creates `web-v1.8.2` on A, and the Web CD run for C deploys `1.8.3`

#### Scenario: Fail the content check without a recorded commit

- **WHEN** the content check of a deployment gate runs without a recorded commit of `main`, or with a value that is not a full commit SHA
- **THEN** it fails without building or pushing an image, updating a stack, or building or deploying the production website, and its error states that the deployed content could not be compared


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/deploy-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
  - .github/workflows/deploy-web.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-ci.yml
  - AGENTS.md
  - README.md
  - apps/web/.env.example
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/routes.tsx
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Release lines take stack files and the Dockerfile from fixed names

The shared deployment workflow SHALL accept, for each stack, only the production parameter file `infra/params/<stack name>.json` and only the template whose file name is the stack name without its `prod-` prefix followed by `.yaml`, located in `infra/` or `infra/platform/`. It SHALL fail before building an image or obtaining AWS credentials when a stack names any other parameter file or template, or when a template with that file name exists in both `infra/` and `infra/platform/`. For a release line that builds an image, it SHALL accept only the file named `Dockerfile` directly in the build context as the Dockerfile and SHALL fail before building otherwise. Each of these failures SHALL name the stack or input, the path the caller passed, and the path the rule requires. The contract checks SHALL reject a caller whose stacks break these rules, and the current stacks and Dockerfiles of Backend CD, Backend Go CD, and Platform CD SHALL pass them.

#### Scenario: Reject a stack that switches to another existing parameter file

- **GIVEN** `infra/params/prod-photo-resources.json` and `infra/params/prod-ai-parser.json` both exist
- **WHEN** a deployment passes the stack line `prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-ai-parser.json|PythonImageUri`
- **THEN** the build fails before building an image, and its error names `prod-photo-resources`, `infra/params/prod-ai-parser.json`, and `infra/params/prod-photo-resources.json`

#### Scenario: Reject a template that does not match the stack name

- **GIVEN** `infra/platform/photo-storage.yaml` and `infra/platform/api-gateway.yaml` both exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names `infra/platform/api-gateway.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject a template name found in both template directories

- **GIVEN** both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml` exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/photo-storage.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject another Dockerfile in the build context

- **GIVEN** `apps/backend/Dockerfile` and `apps/backend/Dockerfile.alt` both exist
- **WHEN** a deployment that builds an image from `apps/backend` passes `apps/backend/Dockerfile.alt` as its Dockerfile
- **THEN** the build fails before building an image, and its error names `apps/backend/Dockerfile.alt` and `apps/backend/Dockerfile`

#### Scenario: Accept the current release lines

- **WHEN** Backend CD, Backend Go CD, and Platform CD pass their current stacks and image inputs
- **THEN** the input validation passes, and the deployed content of Backend CD lists `apps/backend/Dockerfile.dockerignore` right after `apps/backend/.dockerignore`

<!-- @trace
source: 02-cover-missed-deploy-inputs
updated: 2026-12-20
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - infra/README.md
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
-->

---
### Requirement: Releases refuse a re-run of only the release

When the release tag does not exist when the release starts and the release does not run in the same attempt as the deployment, as when only the release is re-run, the release SHALL fail before it writes the release notes, without creating the release tag or Release, whether or not the latest `main` declares a different version. The release SHALL tell the two cases apart only by comparing its own attempt with the attempt of the deployment that it receives, and SHALL NOT infer from the commits on `main` which commit deployed the version last. Its error SHALL name the deployed commit, the run that deployed it, and the attempt of that deployment, and SHALL tell the operator to choose Re-run all jobs for that run, so that the version and deployed content checks run again and the attempt that passes them deploys the same content again and creates the release tag. The error SHALL also state that when `main` no longer declares the deployed version, the version check fails and that version gets no release tag, which is the expected result. When the release tag already exists, the release SHALL follow the requirement "Releases complete an existing release tag without moving it" before this check, so that a re-run of only the release can still create a missing Release for a tag on the deployed commit.

#### Scenario: Refuse a re-run of only the release

- **GIVEN** the deployment of commit A for a version without a release tag succeeded and the release of that run failed
- **WHEN** only the release of that run is re-run
- **THEN** the release fails before writing the release notes, creates no release tag or Release, and its error names commit A, the run, and the attempt of the deployment and tells the operator to choose Re-run all jobs

##### Example: A backend release that failed while writing the release notes

- **GIVEN** Backend CD deployed commit A for `apps/backend/pyproject.toml` version `2.1.8` in attempt 1 of its run, the release of attempt 1 failed while writing the release notes, and no `backend-v2.1.8` tag exists
- **WHEN** only the release is re-run as attempt 2
- **THEN** it fails before writing the release notes again, creates no `backend-v2.1.8` tag, and its error names commit A, the run, and attempt 1 and tells the operator to choose Re-run all jobs

##### Example: Re-run only the web release

- **GIVEN** Web CD deployed commit A for `apps/web/package.json` version `1.8.2` in attempt 1, its release failed, and no `web-v1.8.2` tag exists
- **WHEN** only the release is re-run as attempt 2 and receives attempt 1 of the website deployment
- **THEN** it fails and creates no `web-v1.8.2` tag

#### Scenario: Refuse a re-run of only the release after main moved to a newer version

- **GIVEN** the deployments of commit A and of the later commit B both updated the stacks for the same version, neither release created the release tag, and commit C then declared a different version on `main`
- **WHEN** only the release of A or of B is re-run
- **THEN** it fails without creating the release tag or Release, and its error states that a version that `main` no longer declares gets no release tag as expected

##### Example: Re-run only an older Go release after the version moved on

- **GIVEN** commits A and B declare `apps/backend-go/VERSION` `1.0.7`, B changes `apps/backend-go/article.go`, the deployments of A and B both updated `prod-ai-parser`, no `backend-go-v1.0.7` tag exists, and commit C bumps `apps/backend-go/VERSION` to `1.0.8`
- **WHEN** only the release of A is re-run
- **THEN** it fails and creates no `backend-go-v1.0.7` tag

#### Scenario: Release normally in the same attempt as the deployment

- **GIVEN** the deployment and the release of a run run in the same attempt, as after Re-run all jobs
- **WHEN** the release runs
- **THEN** it is not refused and follows the requirement "Release workflows deploy only the latest content of a version"

##### Example: A platform release after re-running all jobs

- **GIVEN** the release of the Platform CD run that deployed commit A for `infra/platform/VERSION` `1.0.2` failed in attempt 1, and `main` still declares `1.0.2` with the deployed content of A
- **WHEN** all jobs of that run are re-run and the deployment and the release both run as attempt 2
- **THEN** the release creates `platform-v1.0.2` on commit A


<!-- @trace
source: 02-serve-web-and-api-from-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
  - .github/workflows/deploy-web.yml
  - .github/workflows/web-ci.yml
  - AGENTS.md
  - README.md
  - apps/web/.env.example
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/config/privacy-policy.ts
  - apps/web/src/lib/i18n/messages/en.json
  - apps/web/src/lib/i18n/messages/ja.json
  - apps/web/src/lib/i18n/messages/ko.json
  - apps/web/src/lib/i18n/messages/zh-TW.json
  - apps/web/src/routes.tsx
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_existing_tag_behavior_test.go
  - infra/contract/workflows/release_rerun_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - apps/web/src/__tests__/lib/api/client.test.ts
  - apps/web/src/__tests__/lib/config/api.test.ts
  - apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts
  - apps/web/src/__tests__/routes.test.tsx
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/deploy_web_test.go
  - infra/contract/workflows/deploy_web_upload_behavior_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Releases complete an existing release tag without moving it

Before it refuses a re-run of only the release, writes the release notes, or compares the deployed content, the release SHALL check the release tag on the remote, and for an annotated tag SHALL use the commit the tag points to. When the tag points to the deployed commit and its Release does not exist, the release SHALL create only the Release for that tag from the release notes, without moving or recreating the tag, refusing a re-run of only the release, or comparing the deployed content. When the tag points to the deployed commit and its Release exists, the release SHALL succeed without changing anything. When the tag points to a different commit, the release SHALL fail without changing the tag or creating a Release, and its error SHALL name that commit. Only a response that the Release was not found SHALL count as a missing Release. When reading the remote release tag fails, the release SHALL fail without creating a tag or Release, and its error SHALL tell the operator to check whether the tag exists after fixing the cause, re-run the failed jobs if the tag exists, or re-run all jobs if it does not. When the tag points to the deployed commit and checking its Release fails for any reason other than the Release not being found, the release SHALL fail without creating a tag or Release, and its error SHALL tell the operator to re-run the failed jobs after fixing the cause.

#### Scenario: Create the missing Release for a tag on the deployed commit

- **GIVEN** the tag `backend-v2.1.8` points to commit A, no Release exists for it, and commit B keeps `2.1.8` and changes `apps/backend/src/app.py`
- **WHEN** only the release of A is re-run
- **THEN** it creates the Release `Backend v2.1.8` for the existing tag without refusing the re-run, and the tag still points to commit A

##### Example: A Release that failed after its tag was pushed

- **GIVEN** the release of the Backend CD run that deployed commit A for `2.1.8` pushed the tag `backend-v2.1.8` to commit A in attempt 1 and then failed to create the Release
- **WHEN** only the release is re-run as attempt 2
- **THEN** it creates the Release `Backend v2.1.8` for the existing tag instead of refusing the re-run

##### Example: An annotated release tag created by hand

- **GIVEN** an annotated tag `backend-go-v1.0.7` whose commit is commit A, and no Release exists for it
- **WHEN** only the release of A is re-run
- **THEN** it creates the Release `Backend Go v1.0.7` for that tag without recreating it

#### Scenario: Succeed without changes when the Release already exists

- **GIVEN** the tag `backend-v2.1.8` points to commit A and its Release exists
- **WHEN** only the release of A is re-run
- **THEN** it succeeds without creating, moving, or deleting a tag or Release

#### Scenario: Refuse a release tag that points to another commit

- **GIVEN** the tag `backend-v2.1.8` points to commit B
- **WHEN** the release of commit A for `2.1.8` runs
- **THEN** it fails without changing the tag or creating a Release, and its error names commit B

#### Scenario: Stop when the release tag or the Release cannot be checked

- **WHEN** reading the remote release tag fails, or the tag points to the deployed commit and checking its Release fails for a reason other than the Release not being found
- **THEN** the release fails without creating a tag or Release; when reading the remote tag fails, its error tells the operator to check whether the tag exists after fixing the cause and choose re-run failed jobs if it exists or re-run all jobs if it does not, and when checking the Release fails, its error tells the operator to re-run the failed jobs after fixing the cause

##### Example: A Release lookup that GitHub rejects

- **GIVEN** the tag `web-v1.8.2` points to commit A
- **WHEN** only the release of A is re-run and checking the Release of `web-v1.8.2` returns a server error
- **THEN** it fails, creates no Release, and its error tells the operator to re-run the failed jobs after fixing the cause

<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_existing_tag_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Release notes start from a release tag the deployed commit contains

The release notes SHALL cover the commits after the newest release tag of the same release line that the deployed commit contains, excluding the release tag being created, up to the deployed commit. Release tags of the same line on commits that the deployed commit does not contain SHALL NOT be used as the starting point.

#### Scenario: Start the release notes from an older tag when a newer version is already released

- **GIVEN** `backend-go-v1.0.6` points to an ancestor of commit A, commit A declares `1.0.7`, and `backend-go-v1.0.8` points to a later commit that A does not contain
- **WHEN** the release of A runs
- **THEN** its release notes list the commits after `backend-go-v1.0.6` up to A that touch the release notes paths

<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/release-component.yml
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_notes_start_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: CI 的檢查結果反映觸發的 commit 與格式問題

適用的 CI 是 Backend CI、Backend Go CI、Infra CI、Platform CI 與 Web CI。

- **檢查哪個 commit**：判斷這次改動能不能合併的檢查 job SHALL 只檢查觸發這次 CI 的 commit；PR 觸發時，這個 commit 是 PR 和目標分支合併後的結果。只檢查格式或 Ruff 規則、由修正 job 接手的檢查 job（Backend CI 的 `lint`、Backend Go CI 與 Infra CI 的 `format`）是例外，PR 觸發時 SHALL 檢查 PR 分支最新的 commit，讓修正 job 修的和它檢查的是同一份內容。Web CI 的格式檢查和測試、建置在同一個 job，所以 SHALL 檢查觸發這次 CI 的 commit。
- **格式問題**：格式檢查（Backend CI 包括 Ruff 規則）發現問題時，檢查 job SHALL 失敗，不分觸發方式，也不因為之後會自動修正而維持通過。來自本 repo 的 PR 因為格式問題讓檢查 job 失敗時，自動修正 job SHALL 仍會執行；檢查 job 因為其他原因失敗，或整個 run 被取消時，SHALL NOT 執行。
- **取消舊的 run**：同一個 PR 有新的推送時，SHALL 取消同一份 CI 還在執行的舊 run。推送到 `main` 與手動執行的 run SHALL NOT 被取消。

#### Scenario: 本 repo 的 PR 格式不符時檢查失敗，修正推回後通過

- **GIVEN** 來自本 repo 分支的 PR 有一個格式不符的檔案
- **WHEN** 對應的 CI 執行
- **THEN** 檢查 job 失敗，修正 job 把修正推回 PR 的分支，推回的 commit 觸發新的 run，新 run 的檢查 job 通過

##### Example: 四個有自動修正的 CI

- **GIVEN** 觸發方式與格式結果如表列
- **WHEN** 檢查 job 結束
- **THEN** 檢查 job 的結果與修正 job 是否執行如表列；Backend CI、Backend Go CI、Infra CI 與 Web CI 都相同

| 觸發方式 | 格式 | 檢查 job | 修正 job |
| --- | --- | --- | --- |
| 本 repo 分支的 PR | 不符 | 失敗 | 執行 |
| 本 repo 分支的 PR | 符合 | 通過 | 略過 |
| fork 的 PR | 不符 | 失敗 | 略過 |
| 推送到 `main` | 不符 | 失敗 | 略過 |
| 手動執行 | 不符 | 失敗 | 略過 |

#### Scenario: 修正 job 被取消時仍看得到格式問題

<!-- GitHub 不會再改已結束的 job 的結果，這一段沒有自動化測試；檢查 job 會失敗由情境「本 repo 的 PR 格式不符時檢查失敗，修正推回後通過」的測試看守。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 本 repo 分支的 PR 格式不符，檢查 job 已經失敗
- **WHEN** 修正 job 在推回之前被取消
- **THEN** PR 上的檢查 job 仍是失敗，不會顯示成通過

#### Scenario: PR 有新的推送時取消舊的 run

- **GIVEN** 一個 PR 的 Web CI 或 Infra CI 還在執行
- **WHEN** 同一個 PR 又推送新的 commit
- **THEN** 舊的 run 被取消，新的 commit 有自己的 run

#### Scenario: 推送到 main 的 run 不會被取消

- **GIVEN** 一個推送到 `main` 的 Web CI 還在執行
- **WHEN** 另一個 commit 推送到 `main`
- **THEN** 兩個 run 都執行到結束，不會因為 Web CI 被取消而讓某個 commit 沒有觸發 Web CD


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - README.md
  - infra/README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: 自動修正只推回預期範圍的格式修正

修正 job SHALL 只把已在版控裡、屬於它範圍的檔案加入修正 commit。推回之前 SHALL 確認整個 repo 的工作樹沒有其他變更，包括範圍以外的檔案（不論在不在 job 的工作目錄裡）、新增的檔案與刪除的檔案；有任何一個時 SHALL 失敗並列出那些檔案，SHALL NOT 推回任何 commit。

#### Scenario: 改到預期以外的檔案時不推回

- **GIVEN** 修正 job 的格式化工具執行完畢
- **WHEN** repo 的工作樹裡有範圍以外、新增或刪除的檔案
- **THEN** 修正 job 失敗並列出那些檔案，不推回任何 commit

##### Example: 各修正 job 的範圍

| 修正 job | 工作目錄 | 會推回的檔案 | 不推回並失敗的例子 |
| --- | --- | --- | --- |
| Backend CI | `apps/backend` | 已在版控裡的 `*.py` | `apps/backend/uv.lock` 被改到 |
| Backend Go CI | `apps/backend-go` | 已在版控裡的 `*.go` | `apps/backend-go/go.sum` 被改到 |
| Infra CI | `infra/contract` | 已在版控裡的 `*.go` | `infra/contract/go.sum` 被改到 |
| Web CI | `apps/web` | `src` 底下已在版控裡的檔案 | `apps/web/pnpm-lock.yaml` 被改到 |
| Web CI | `apps/web` | `src` 底下已在版控裡的檔案 | 工作目錄以外的 `README.md` 被改到 |


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - README.md
  - infra/README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: 部署前確認正式 stack 已經存在

Backend CD、Backend Go CD 與 Platform CD 取得 AWS 憑證之後，SHALL 在登入 ECR、推送映像與更新任何 stack 之前，逐一確認這次要更新的每個正式 stack 都已經存在。任何一個 stack 不存在、只有還沒執行的變更集（狀態是 `REVIEW_IN_PROGRESS`），或讀不到狀態時，部署 SHALL 失敗，錯誤訊息 SHALL 指出是哪個 stack；SHALL NOT 推送映像、更新任何 stack，也 SHALL NOT 建立 tag 或 Release。首次建立或匯入正式 stack SHALL 在本機進行，不由 CD 進行。

#### Scenario: 正式 stack 不存在時不部署

- **GIVEN** 平台版號沒有 `platform-v` tag，`prod-api-gateway` 與 `prod-web-hosting` 存在，`prod-photo-storage` 的狀態如表列
- **WHEN** Platform CD 執行部署
- **THEN** 結果如表列；失敗時錯誤訊息指出 `prod-photo-storage`，三個 stack 都沒有更新，也沒有建立 tag 或 Release

##### Example: photo storage stack 的狀態

| `prod-photo-storage` | 結果 |
| --- | --- |
| `UPDATE_COMPLETE` | 照常部署 |
| 不存在 | 失敗 |
| `REVIEW_IN_PROGRESS` | 失敗 |

<!-- @trace
source: 01-add-web-hosting-on-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - AGENTS.md
  - README.md
  - infra/README.md
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/params/naver-web-account-bootstrap.json
  - infra/params/prod-web-certificate.json
  - infra/params/prod-web-hosting.json
  - infra/platform/VERSION
  - infra/platform/web-hosting.yaml
  - infra/web-account-bootstrap.yaml
  - infra/web-certificate.yaml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/account/policy_test.go
  - infra/contract/account/web_account_bootstrap_test.go
  - infra/contract/account/web_certificate_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/web_hosting_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: Release Notes 直接列出 commit 記錄

四條發版線（backend、backend-go、platform 與 web）的 Release Notes SHALL 以「## 變更記錄」為標題，接著逐行列出這次發版範圍內的 commit，每行是 commit 標題與短 SHA。內容 SHALL 只由 git 的 commit 記錄產生，SHALL NOT 呼叫 AI 服務。發版流程 SHALL NOT 接收任何自訂的 secret。發版完成後另外改寫 Release 的內容不屬於發版流程，SHALL NOT 是建立 tag 與 Release 的條件。

產生 Release Notes 的步驟 SHALL 使用 `main` 上的發版 workflow 所寫的版本，SHALL NOT 從被部署的 commit 載入。產生失敗時，發版 SHALL 失敗，且 SHALL NOT 建立 tag 與 Release。

#### Scenario: 以 commit 記錄產生 Release Notes

- **GIVEN** 這次發版的範圍內有動到 Release Notes 路徑的 commit
- **WHEN** 發版流程產生 Release Notes
- **THEN** 內容依序是「## 變更記錄」、空行與 commit 清單，清單的文字和 commit 標題完全相同

##### Example: 兩個 commit

- **GIVEN** commit 清單是 `- fix(web): 修正下載按鈕 (abc1234)` 與 `- feat(web): 新增預覽 (def5678)`
- **WHEN** 發版流程產生 Release Notes
- **THEN** 內容是「## 變更記錄」、一個空行，以及依原順序排列的這兩行

#### Scenario: 無法取得 commit 清單時不發版

- **GIVEN** commit 清單的檔案不存在
- **WHEN** 發版流程產生 Release Notes
- **THEN** 這個步驟失敗，不建立 tag 與 Release

#### Scenario: 發版流程不接收 secret

- **GIVEN** 四條發版線的 CD 與它們共用的發版 workflow
- **WHEN** 檢查發版 workflow 宣告與引用的 secret，以及呼叫端傳給它的 secret
- **THEN** 三者都是零個

<!-- @trace
source: remove-lkaikit
updated: 2027-01-02
code:
  - .claude/skills/release-notes/SKILL.md
  - docs/SECURITY.md
  - .github/workflows/backend-cd.yml
  - AGENTS.md
  - .gitattributes
  - .github/workflows/web-cd.yml
  - apps/backend/README.md
  - infra/README.md
  - apps/backend/docs/README_en-US.md
  - .github/workflows/platform-cd.yml
  - .github/workflows/backend-go-cd.yml
  - README.md
  - .github/workflows/deploy-component.yml
  - .archify/workflow-naver-github-workflows-20270102-194216/naver-github-workflows.html
  - .github/workflows/release-component.yml
tests:
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/cfn_lint_rules_test.go
  - infra/contract/workflows/release_notes_content_behavior_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/action_pinning_rules_test.go
  - infra/contract/workflows/release_existing_tag_behavior_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/release_rerun_behavior_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/platform_cd_test.go
-->
