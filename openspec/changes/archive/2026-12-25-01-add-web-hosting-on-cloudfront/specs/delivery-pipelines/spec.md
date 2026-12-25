## MODIFIED Requirements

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
