## Why

三條發版線在「版號已發布（tag 已存在）」時的處理不一致：Backend Go CD 略過並列出還沒部署的變更，Backend CD 卻直接失敗。為了避開這個失敗，Backend CI 的 `push` 觸發路徑只能是 `pull_request` 的子集，只改 CI 檔本身也得 bump Python 版號並重新部署正式環境。這是「後端與 CI/CD 對齊計畫」（2026-12-04 定案）CI/CD 第一批的第 2 個 change，第 3 個「平台發版線」會再修改共用部署 workflow，必須排在這個 change 之後。

## What Changes

- Backend CD 呼叫共用部署 workflow 時改傳 `on_tag_exists: skip`，並傳入 `skip_notice_paths`（Backend CD 實際部署的五個路徑：後端程式、兩份共用模板與兩個正式參數檔；`release_notes_paths` 的七個路徑中，兩個測試環境參數檔不列）：版號已發布時不建置、不部署、不發版，只輸出 notice，逐一列出自上一個 `backend-v` tag 以來各路徑有沒有變更，和 Backend Go CD 相同。
- 「要部署（tag 不存在）時，版號必須是 `main` 目前宣告的版號，否則失敗」的關卡不變。
- Backend CI 的 `push` 觸發路徑改成和 `pull_request` 完全相同（補上測試環境參數檔、`infra/contract/shared/**` 與 `infra/contract` 根套件），檔頭說明改寫。只改 CI 檔、一致性檢查或測試環境參數檔的合併，Backend CD 會略過而不是失敗。
- `infra/contract/workflows` 的看守測試同步：Backend CD 必須傳 `skip`，以及恰好五個、每個都在 Release Notes 路徑內的 `skip_notice_paths`；Backend CI 的 `push` 與 `pull_request` 路徑必須相同。
- 新增 capability spec `delivery-pipelines`，負責 CI 檢查、版號關卡、部署與發版流程。`infrastructure-environments` 的兩個發版 requirement 搬過去，搬的同時把「版號沒 bump 時 Backend CD 失敗」改成略過；`infrastructure-environments` 只留環境、stack、角色與資源接管。
- 文件改成略過：根目錄 `CLAUDE.md` 的版號表（backend 列改為 `Skip（notice）`）、根目錄 `README.md`、`infra/README.md` 與 `apps/backend/CLAUDE.md`。

## Capabilities

### New Capabilities

- `delivery-pipelines`: CI 檢查、版號關卡、正式部署與發版流程的規則；這次先收下 `infrastructure-environments` 的兩個發版 requirement，並把 Backend CD 在版號已發布時的行為改成略過。

### Modified Capabilities

- `infrastructure-environments`: 移除「Release workflows run only for commits pushed to main」與「Backend CD deploys production through CloudFormation」兩個 requirement，改由 `delivery-pipelines` 負責。

## Impact

- Affected specs: 新增 `delivery-pipelines`；修改 `infrastructure-environments`（移除兩個 requirement）。
- Affected code:
  - `.github/workflows/backend-cd.yml`（`on_tag_exists`、`skip_notice_paths`）
  - `.github/workflows/backend-ci.yml`（`push` 觸發路徑與檔頭說明）
  - `infra/contract/workflows/backend_cd_test.go`、`infra/contract/workflows/backend_ci_test.go`（看守測試）
  - `CLAUDE.md`、`README.md`、`infra/README.md`、`apps/backend/CLAUDE.md`（版號規則的說明）
- 不需要改 AWS 上的任何資源，也不需要改共用部署 workflow `.github/workflows/deploy-backend-component.yml`：它已經支援 `skip` 與 `skip_notice_paths`。
- 版號：三個元件都不升版（只改 workflow 與文件，見 design）。`apps/backend/CLAUDE.md` 會觸發 Backend CI，合併後由新規則的 Backend CD 略過。
