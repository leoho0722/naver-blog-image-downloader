## Summary

把照片 bucket（正式是 `naver-blog-download-jobs`）從 Python 的 `prod-photo-resources` stack 搬到新的 `prod-photo-storage` stack，由平台發版線部署。搬的是**同一個 bucket**：以 CloudFormation 的匯入接管，不另建 bucket、不停機、資料不變；export 名稱沿用 `<環境>-PhotoBucketName`，Python 與 Go 兩個後端最後都以 `Fn::ImportValue` 從新的 stack 取得 bucket 名稱。測試環境先演練同一套流程（#60）。

## Motivation

照片 bucket 是 Python 與 Go 兩個後端共用的資料層，卻放在 Python 的 `infra/photo-resources.yaml`：

- **改 bucket 設定要 bump Python 的版號**：到期規則、加密、版本控制與 CORS 是兩個後端的資料約定，現在卻只能經 Backend CD 部署。下一個 roadmap 項目 #73（正式 bucket 的 `packages/` 到期規則、舊版本清理、版本控制改為 Suspended）就會碰到這個問題；#60 的「時機」明定要在任何 bucket 設定變更之前完成。
- **每次 Python 發版都會對裝著 bucket 的 stack 跑變更集**：持有正式資料的資源跟著最常改的程式一起更新。
- **Go 的 stack 依賴 Python 的 stack**：`infra/ai-parser.yaml` 匯入 `prod-photo-resources` 匯出的 bucket 名稱，兩個函式線之間有不必要的耦合。

平台發版線（#59）已於 2026-12-08 上線，共用的基礎設施有了獨立的部署線，現在可以把 bucket 交給它；change `04-add-platform-release-line` 的決策「平台發版線的檔案位置與首版版號」也已預定 `photo-storage.yaml` 放在 `infra/platform/`。

## Proposed Solution

依「export 被匯入時不能移除」與「一個資源同時只能屬於一個 stack」的限制，分成三個 PR，每個 PR 合併前先在測試環境以本機部署演練：

1. **PR 1：Go 改用參數取得 bucket 名稱**（Go `1.0.1` → `1.0.2`）：`infra/ai-parser.yaml` 新增必填參數 `PhotoBucketName`，函式環境變數與 IAM 改用它；正式值寫進 `infra/params/prod-ai-parser.json`（值相同），測試值只存在 stack，所以這個參數暫時列入 Deploy Test 的受保護參數。合併後由 Backend Go CD 部署，`prod-PhotoBucketName` 從此沒有匯入方。
2. **PR 2：Python 的 stack 放手 bucket，photo-storage 模板同時進 repo**（Python `2.0.2` → `2.0.3`，平台版號不變）：
   - `infra/photo-resources.yaml` 移除 `PhotoBucket` 資源與它的 export，函式環境變數與 IAM 改用既有參數 `PhotoBucketName`（改為必填）。bucket 的刪除政策是 `RetainExceptOnCreate`，從 stack 移除時 bucket 留在 AWS 上。
   - 同一個 PR 新增 `infra/platform/photo-storage.yaml`（只放 S3 資源，bucket 屬性逐字沿用現有定義）與兩個參數檔，bucket 屬性的一致性檢查從 `infra/contract/shared` 原樣搬到 `infra/contract/platform`。平台版號不變，所以 Platform CI 會檢查新模板，Platform CD 只會略過。
   - 合併後 Backend CD 部署，bucket 暫時不歸任何 stack 管理；Backend CD 完成後立刻以 `main` 上這份審查過的模板，用本機的 `IMPORT` 變更集建立 `prod-photo-storage`（匯入那一次不含 Outputs），漂移偵測沒有差異後再更新一次補上 export，並開啟 termination protection。
3. **PR 3：接上平台線，兩個後端改回匯入**（平台 `1.1.0` → `1.1.1`、Go `1.0.2` → `1.0.3`、Python `2.0.3` → `2.0.4`）：
   - Platform CD 依序更新 `prod-photo-storage` 與 `prod-api-gateway`；Deploy Test 加入 `test-photo-storage`。
   - 兩個後端改回以 `Fn::ImportValue` 取得 bucket 名稱並移除過渡參數；合併時 export 已經存在，三條 CD 先後不定也不會出錯。
   - 跨模板的介面檢查放在兩邊的測試：匯入方（`shared`、`aiparser`）確認匯入的名稱有人 export，提供方（`platform`）確認 export 的名稱就是兩個後端匯入的名稱。Backend CI 與 Backend Go CI 不監聽 photo-storage 模板，三條發版線維持互不觸發。
   - `infra/README.md` 改寫 bucket 的歸屬、stack 之間的介面、建立順序、三條發版線的部署順序與回復程序（PR 1、PR 2 只加「遷移進行中」的說明與回復下限）。

## Non-Goals (optional)

（寫在 design.md 的 Goals / Non-Goals。）

## Alternatives Considered (optional)

- **照 #60 原本的四步，把「兩個後端改回 `Fn::ImportValue`」另開第四個 PR**：多一輪合併與 CD，但每個 PR 更小。使用者選擇三個 PR：本機匯入並補上 export 之後才合併 PR 3，export 已經存在，合併在同一個 PR 不會因順序出錯。
- **全部在本機依序完成、最後一次合併**（change `01-manage-all-environments-with-cloudformation` 與 `02-launch-ai-parser-in-production` 的做法）：要凍結三條發版線的合併一整段時間，正式 stack 也會長時間領先 `main`。#60 已定案由 Backend Go CD、Backend CD 部署前兩步，不採用。
- **photo-storage 用新的 export 名稱，讓 Go 不必先改用參數**：舊名稱仍要等兩個後端都改用新名稱後才能移除，步驟反而更多，名稱也和 #60 定案的 `${Environment}-PhotoBucketName` 不同，不採用。
- **到最後一個 PR 才加入 photo-storage 模板與 bucket 屬性檢查，正式匯入等它審查結束才進行**（本 change 的第一版）：2026-12-09 的架構審查指出，這會讓 bucket 不歸任何 stack 管理的期間綁在 PR 3 的審查輪數上，屬性檢查也要在 PR 2 刪除、PR 3 重寫，漏寫的屬性漂移偵測看不出來。使用者改採把模板與屬性檢查提前到 PR 2。
- **Backend CI 與 Backend Go CI 也監聽 photo-storage 模板**（本 change 的第一版）：只改 photo-storage 時，Platform CI、Infra CI 與 CloudFormation「不能修改使用中的 export」已經會擋下錯誤，多監聽對部署把關沒有幫助，還會打破「平台檔案不觸發 Python 發版線」的既有看守。使用者決定兩個後端的 CI 都不監聽。
- **拆成三個編號的 Spectra change**：spec 要先寫成過渡狀態再改回來。使用者選擇一個 change 跨三個 PR，spec 只描述搬移完成後的狀態。

## Impact

- Affected specs: `infrastructure-environments`、`delivery-pipelines`、`backend-ai-photo-parser`
- Affected code:
  - Modified:
    - infra/ai-parser.yaml
    - infra/photo-resources.yaml
    - infra/params/prod-ai-parser.json（PR 1 加入、PR 3 移除 `PhotoBucketName`）
    - infra/params/prod-photo-resources.json（PR 3 移除 `PhotoBucketName`）
    - .github/workflows/platform-ci.yml（PR 2 加入兩個 photo-storage 參數檔的觸發路徑）
    - .github/workflows/platform-cd.yml（PR 3）
    - .github/workflows/deploy-test.yml（PR 3）
    - infra/contract/aiparser/ai_parser_test.go
    - infra/contract/shared/photo_resources_test.go
    - infra/contract/platform/exports_test.go、infra/contract/platform/paths.go
    - infra/contract/workflows/（Deploy Test 的受保護參數、Platform CI、Platform CD、Deploy Test、Infra CI 的已知模板、平台檔案與 Backend Go CI 的排除路徑，以及引用 `Release the first platform version` 的情境註解）
    - infra/contract/account/account_bootstrap_test.go（部署角色與禁止刪除 stack 的測試加上 photo-storage 的 stack 名稱）
    - infra/contract/deletion.go、infra/contract/doc.go、infra/contract/platform/doc.go（只改說明文字中列出的模板）
    - infra/README.md
    - apps/backend-go/VERSION、apps/backend/pyproject.toml、apps/backend/uv.lock、infra/platform/VERSION
  - New:
    - infra/platform/photo-storage.yaml
    - infra/params/prod-photo-storage.json
    - infra/params/test-photo-storage.json
    - infra/contract/platform/photo_storage_test.go
  - Removed: (none)
- AWS 資源：新增 stack `prod-photo-storage` 與 `test-photo-storage`（以匯入接管既有的 bucket）；`prod-photo-resources` 與 `test-photo-resources` 不再管理 bucket。bucket 名稱、物件、設定與 IAM 權限都不變。
- 本機身分：測試演練需要帳戶擁有者以 root 擴充 `NaverTestDeployerPolicy`（政策不在 repo），讓 `naver-test-deployer` 能操作 `test-photo-storage` 並執行演練要用的讀取檢查；正式的檢查與匯入需要暫時啟用 `naver-prod-deployer` 兩次（PR 2 合併前後與匯入、PR 3 部署後），每次都先取得使用者同意。帳戶基礎 stack 不必修改：部署角色以 `prod-*`／`test-*` 限定 stack，執行角色以 bucket 名稱限定 S3 權限。
