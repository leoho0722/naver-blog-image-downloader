## 1. 前置確認與開分支

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的 repo 相對路徑；共同參考為根目錄 `CLAUDE.md`、本變更的設計與規格。實作者依清單修改原始碼、模板、測試或文件，並回報修改摘要、實際自檢與阻礙；各任務中的「Luna」指當次交辦的實作者：2026-12-02 起改由 Claude 實作 subagent 擔任，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`。主對話執行測試、`cfn-lint`、AWS 與 GitHub 操作、部署及 Spectra 狀態更新；凡會修改 AWS 資源、GitHub 設定或刪除資料的步驟，執行前先向使用者說明並取得同意。repo 為公開，任何紀錄（含本檔的驗收紀錄）都不得寫入帳號 ID、含帳號 ID 的 ARN、bucket 名稱或 API 網址。

依 design「與 01、02 並行開發」分兩階段：第一階段（1.1、2.1、2.3）與 01、02 並行，只改 01、02 不改的檔案；第二階段從 1.2 開始，要等 02 合併並封存。所有工作都在 worktree `.spectra/worktrees/03-remove-whats-new` 進行。`spectra` 以主工作目錄為專案根目錄（在 worktree 中執行也一樣，2026-12-02 實測）：本變更的目錄平常放在 worktree 並 commit 在本變更的分支；需要 Spectra 指令（`task start`、`task done`、`analyze`、`validate`、`/spectra-ingest`）時，才把 `openspec/changes/03-remove-whats-new` 暫時移到主工作目錄，執行完立刻移回 worktree 再 commit；主工作目錄的 commit 不得包含它。2026-12-04 使用者決定：01、02 都已合併，不再需要並行，1.2 的 rebase 完成後移除 worktree，主工作目錄切到本變更的分支，之後的工作與 Spectra 指令都在主工作目錄進行。

- [x] 1.1 主對話依「與 01、02 並行開發」開分支與 worktree。先 `git fetch origin main`，以 `git worktree add -b features/remove-whats-new .spectra/worktrees/03-remove-whats-new origin/main` 從最新的 `main` 建立 worktree；在主工作目錄以 `spectra unpark 03-remove-whats-new` 解除暫存，再把 `openspec/changes/03-remove-whats-new` 移進 worktree，commit 為該分支的第一個 commit。完成後：`git worktree list` 列出該 worktree 與分支；分支的第一個 commit 只含本變更的文件；主工作目錄沒有本變更的檔案。
- [x] 1.2 [after: 1.1] 主對話在 02 合併並封存後，依「與 01、02 並行開發」開始第二階段。`git fetch --tags origin`，確認：01 與 02 都已在 `openspec/changes/archive/` 下；`backend-v1.7.0` tag 存在，且 `main` 的 `apps/backend/pyproject.toml` 為 `1.7.0`（不是時依「後端版號升為 2.0.0」重新計算）；`openspec/specs/infrastructure-environments/spec.md` 不含 `/api/whatsNew`；`infra/api-gateway.yaml` 有 What's New 路由、其專屬整合與呼叫權限，以及 `HasWhatsNewRoute` 條件；`infra/photo-resources.yaml` 的 Python 受管政策有 `whatsnew/` 的兩段權限。在 worktree 中 `git rebase origin/main`，`apps/backend/pyproject.toml` 的版號衝突取 `2.0.0`，其他衝突時停下回報。任何一項檢查不符就停下，以 `/spectra-ingest` 更新本變更後再繼續。完成後：分支位於最新的 `main` 之上；2.1 的單元測試在 worktree 中仍通過；上述檢查結果（不含識別值）寫進本檔的驗收紀錄。

## 2. 移除程式、模板與工具

- [x] 2.1 [after: 1.1] 落實「已安裝的行動版 App 改用內建內容」與「後端版號升為 2.0.0」的程式部分，涵蓋 The What's New endpoint is retired 的後端部分。第一階段任務；版號直接改為 `2.0.0`（`main` 當時為 `1.6.0`，1.2 rebase 時版號衝突取 `2.0.0`）。Luna 可新增 `apps/backend/tests/test_routes.py`，可刪除 `apps/backend/src/routes/whats_new.py` 與 `apps/backend/src/job_store/whats_new.py`，可修改 `apps/backend/src/routes/__init__.py`、`apps/backend/src/job_store/__init__.py` 與 `apps/backend/pyproject.toml`。先寫會失敗的測試：比照現有測試在 `boto3.client` 被替換的情況下匯入，送入 `POST /api/whatsNew` 的 HTTP API v2 event（body `{"version": "1.6.1", "locale": "zh-TW"}`），斷言 `lambda_handler` 回傳 404、`error` 為 `未知的路徑: /api/whatsNew`，且替換後的 S3 client 沒有被呼叫；另斷言路由表有 `("/api/photos", "POST")`，沒有任何路徑含 `whatsNew`。完成後：`routes` 只匯入 `photos`，`job_store` 只匯出 `JobStore`、`LogStore`、`PackageStore`；後端版號為 `2.0.0`。測試涵蓋規格情境「Reject a What's New request at the backend」。主對話在 `apps/backend` 執行 `PYTHONPATH=src python -m unittest discover -s tests`、`ruff check .` 與 `ruff format --check .`，全部通過。
- [x] 2.2 [after: 1.2] 落實「一致性檢查改為確認 What's New 不存在」，涵蓋 The What's New endpoint is retired 與 Project identities cannot access retired What's New data 的模板部分。Luna 可修改 `infra/api-gateway.yaml`、`infra/photo-resources.yaml` 與 `infra/contract/shared` 的測試。完成後：API 模板沒有 What's New 路由與 `HasWhatsNewRoute` 條件；只服務該路由的整合與呼叫權限也一併刪除（01 的盤點：三條路由各有獨立整合，What's New 的呼叫權限 `SourceArn` 為 `/*/*/api/whatsNew`），`/api/photos` 的路由、整合與權限不變；Python 受管政策刪除 `whatsnew/*` 的讀寫與限定 `whatsnew/*` 前綴的 `ListBucket`，`jobs/`、`packages/` 與自呼叫權限不變。`infra/contract/shared` 原本斷言 What's New 路由與權限存在的檢查改為斷言不存在：以測試與正式參數檔求值後沒有 route key 含 `/api/whatsNew`、沒有 `HasWhatsNewRoute` 條件、Python 執行角色的政策沒有指向 `whatsnew/` 的資源或 `s3:prefix` 條件。測試涵蓋規格情境「Define no What's New route in the templates」與「Grant no What's New access in the templates」。主對話執行全部模板的 `cfn-lint`、`infra/contract` 的 `go test -race ./...`，以及 `apps/backend-go` 的 `go test -race ./...`（它讀取 API 模板的 AI 路由），全部通過。
- [x] 2.3 [after: 2.1] 刪除 What's New 的管理工具與範例資料。第一階段任務。Luna 可刪除 `apps/backend/scripts/manage_whats_new.py` 與 `apps/backend/mock/` 下的四份 What's New JSON，可修改 `apps/backend/tests/api.http`。完成後：上述腳本與四份 JSON 不存在；`apps/backend/tests/api.http` 沒有 What's New 段落，`/api/photos` 的段落不變；`git grep -n -i -E 'whats_?new' -- apps/backend/src apps/backend/scripts apps/backend/mock apps/backend/tests/api.http ':!apps/backend/scripts/setup-aws-resources.sh'` 沒有輸出（2.1 的回歸測試 `apps/backend/tests/test_routes.py` 刻意送出 `/api/whatsNew`，不在搜尋範圍內；`setup-aws-resources.sh` 的 What's New IAM 段落隨 01 的 5.5 刪除整支腳本而消失，由 2.4 在 rebase 後的整個 repo 搜尋涵蓋）。主對話重跑 2.1 的單元測試確認刪除檔案後仍通過。
- [x] 2.4 [after: 1.2, 2.1, 2.2, 2.3] 把 What's New 的操作說明從文件移除，寫成「部署、刪除資料、收回權限的順序」完成後的最終狀態。Luna 可修改 `apps/backend/README.md`、`apps/backend/docs/README_zh-TW.md`、`apps/backend/docs/README_en-US.md`、`apps/backend/CLAUDE.md` 與 `infra/README.md`，`apps/backend/.env.example` 中提到管理腳本與 `whatsnew/` 的註解，以及 `infra/contract/account/account_bootstrap_test.go` 中以 `whatsnew/a.json` 當作範例的物件名稱（改為 `jobs/a.json`，測試意義不變；2026-12-04 實作 2.2 時補列）。完成後：後端文件的 API 列表、目錄結構、S3 key 格式與 IAM 權限說明只剩 `/api/photos` 相關內容；`infra/README.md` 的正式與測試差異清單不再有 What's New 路由，`naver-prod-deployer` 的用途只剩匯入、部署帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血與其他緊急修復，並提醒沒有任何腳本再從本機 `.env` 載入 AWS 金鑰、舊金鑰應刪除。主對話執行 `git grep -n -i -E 'whats_?new' -- . ':!openspec' ':!.archify' ':!apps/backend/tests/test_routes.py' ':!infra/contract/shared'`，沒有輸出（2.2 在 `infra/contract/shared` 新增的回歸測試刻意斷言 What's New 不存在，2026-12-04 補上排除）。

## 3. 合併與部署驗收

- [x] 3.1 [after: 2.4] 主對話依「合併前預覽正式 stack 的變更清單」預覽變更後開 PR。向使用者說明後暫時啟用 `naver-prod-deployer`，以分支上的模板、正式參數檔、`--role-arn` 指定的正式執行角色與正式函式目前的映像 digest，對 `prod-photo-resources` 與 `prod-api-gateway` 各建立一份不執行的 change set，向使用者逐項說明：預期只刪除 What's New 路由與其專屬整合、呼叫權限，並更新 Python 受管政策，沒有任何 `Replacement`；結果不符就停下並修正。說明完畢後刪除兩份 change set，取得使用者同意後 push 分支並開 PR。完成後：Backend CI（含模板檢查）、`infra-ci.yml` 與 Backend Go CI 通過；change set 的摘要（不含識別值）寫進驗收紀錄；PR 由使用者合併，或在使用者同意後合併。
- [x] 3.2 [after: 3.1] 主對話驗收正式部署。確認 Backend CD 以 `2.0.0` 映像更新兩個正式 stack，並在合併 commit 建立 `backend-v2.0.0` tag 與 Release；正式 API 的路由列表不含 `/api/whatsNew`；對正式 API 送 `POST /api/whatsNew` 得到 404；經同一網址提交文章、查詢狀態、打包照片與查詢打包狀態都成功；兩個正式 stack 的漂移偵測為 `IN_SYNC`。完成後：上述結果（不含識別值）寫進驗收紀錄。若 `/api/photos` 驗收失敗，依 design 的 Migration Plan 回滾，並回報原因。 補充（2026-12-04）：Backend CD 由共用的 `deploy-backend-component.yml` 部署；模板的變更也會觸發 Backend Go CI，Go 的 `1.0.1` 已發布，所以 Backend Go CD 應略過並輸出 notice，確認它沒有失敗。
  - spectra-exclude: backend-api-routes / Reject a What's New request at the production API | 需要實際部署到正式環境才能觀察；以 3.2 的驗收紀錄為證據

## 4. 清除正式資料並收回權限

- [x] 4.1 [after: 3.2] 主對話依「正式資料先備份到 repo 外再刪除」清除 `whatsnew/` 物件。以 `naver-prod-deployer` 用 `aws s3 sync` 把正式 bucket 的 `whatsnew/` 下載到 repo 外的目錄，向使用者列出物件數量與備份位置；取得同意後以 `aws s3 rm --recursive` 刪除。正式 bucket 開啟版本控制（01 的盤點），所以另外以 `list-object-versions --prefix whatsnew/` 列出舊版本與刪除標記的數量，取得同意後一併刪除（需要 01 的 5.1 加入的 `s3:ListBucketVersions` 與 `s3:DeleteObjectVersion`）。權限不足時停下並向使用者說明，不改用其他身分自行執行。再以 `naver-test-deployer` 檢查測試 bucket 的 `whatsnew/`，有物件時走同一流程。完成後：兩個 bucket 以 `aws s3api list-objects-v2 --prefix whatsnew/` 列出的 `KeyCount` 為 0，正式 bucket 的 `list-object-versions --prefix whatsnew/` 沒有任何版本或刪除標記；物件數量與備份位置的說明（不含識別值）寫進驗收紀錄。
  - spectra-exclude: backend-api-routes / Remove the retired data | 刪除正式資料是一次性的營運操作；以 4.1 的驗收紀錄為證據
- [x] 4.2 [after: 4.1] 主對話依「部署、刪除資料、收回權限的順序」收回 `whatsnew/` 權限。向使用者說明將以 root 為 `NaverProdDeployerPolicy` 以 02 的 v3 為基礎、只移除 `whatsnew/` 相關 statement（02 加入的正式 Go repository、正式 secret 與緊急止血權限保留），建立不含任何 `whatsnew/` 權限（含 `s3:ListBucketVersions` 與 `s3:DeleteObjectVersion`）的新預設版本（已有 5 個版本時先刪除最舊的非預設版本），取得同意後執行；若 `NaverTestDeployerPolicy` 也含 `whatsnew/` 權限，一併說明並移除。最後停用 `naver-prod-deployer` 的 access key。完成後：以 `aws iam simulate-principal-policy` 對 `naver-prod-deployer` 評估 `whatsnew/` 底下物件的 `s3:GetObject` 與 `s3:PutObject`，兩者都是 `implicitDeny`；`aws iam list-access-keys --user-name naver-prod-deployer` 顯示金鑰為 `Inactive`；結果寫進驗收紀錄。
  - spectra-exclude: backend-api-routes / Revoke operator access to the retired prefix | 權限政策由 root 在 AWS 上修改、不在 repo 內；以 4.2 的政策模擬紀錄為證據

### 依 01、02 的最終狀態更新（2026-12-04，第二階段開始時）

- 02 合併後修正 CD 時 patch bump，`main` 的後端版號為 `1.7.1`、tag 為 `backend-v1.7.1`（`1.7.0` 沒有發布）。依 design「後端版號升為 2.0.0」重新計算仍是 `2.0.0`，2.1 的版號不變；proposal 與 design 的基準改為 `1.7.1`。
- 02 把 `NaverProdDeployerPolicy` 更新為 v3，`naver-prod-deployer` 多了首次建立或重建 `prod-ai-parser` 與 AI 緊急止血的用途：2.4 的文件用途清單與 4.2 的新政策版本依此改寫（只移除 `whatsnew/` 相關 statement，保留 02 加入的權限）。
- 後端 CD 改由共用的部署 workflow 執行；3.2 補上確認 Backend Go CD 略過而沒有失敗。
- 使用者決定第二階段移回主工作目錄，不再搬移本變更的目錄（見開頭說明）。
- 沒有取消任何任務，已完成的任務不變。

## 驗收紀錄

### 改為與 01、02 並行開發（2026-12-02）

- 依 design「與 01、02 並行開發」的決定：1.1 改為立即從 `main` 開 worktree；新增 1.2（02 合併後 rebase 並確認前置，原 1.1 的檢查移到這裡）；原 2.3 拆成第一階段的 2.3（刪除管理工具與範例資料）與第二階段的 2.4（文件），3.1 改接在 2.4 之後。沒有取消任何任務。
- 原 1.1 要從 01 的 `prod-inventory.md` 讀出的兩件事已由 01 的盤點回答：What's New 路由有專屬的整合與呼叫權限（2.2 一併刪除）；正式 bucket 開啟版本控制（4.1 一併刪除舊版本與刪除標記，所需權限由 01 的 5.1 加入）。
- 1.1 與開頭說明依使用者 2026-12-02 的指示改寫：`spectra` 只認主工作目錄，本變更平常放在 worktree，只在需要 Spectra 指令時暫時移到主工作目錄；原本「在 worktree 中 `spectra list` 列出本變更」的完成條件做不到，改為檢查分支的第一個 commit 與主工作目錄沒有本變更的檔案。

### 1.1 開分支與 worktree（2026-12-02）

- 以 `git worktree add` 從 `origin/main`（`cccf85a`）建立 `.spectra/worktrees/03-remove-whats-new` 與分支；`git worktree list` 列出該 worktree。
- 在主工作目錄解除暫存後把本變更的目錄移進 worktree，分支的第一個 commit（建立時為 `ce1cf59`，勾選 1.1 後以 amend 併入本紀錄）只含本變更的 5 個文件檔；commit 前確認不含帳號 ID、ARN 或 API 網址。主工作目錄沒有本變更的檔案。

### 2.1 移除 Python 端的 What's New（2026-12-02）

- 由 `sonnet-xhigh-implementer` 分兩階段實作。第一階段只新增 `apps/backend/tests/test_routes.py`：在 worktree 的 `apps/backend` 以 `PYTHONPATH=src python -m unittest discover -s tests`（Python 3.12，依 `requirements.txt`）執行 40 個測試，只有新增的兩個失敗，失敗方式如預期：`error` 為「版本 1.6.1（zh-TW）的新功能介紹不存在」而非 `未知的路徑: /api/whatsNew`；路由表仍有 `/api/whatsNew`。
- 第二階段刪除 `routes/whats_new.py` 與 `job_store/whats_new.py`，`routes` 只匯入 `photos`，`job_store` 只匯出 `JobStore`、`LogStore`、`PackageStore`，版號 `2.0.0`。之後 40 個測試全部通過，`ruff check .` 與 `ruff format --check .` 通過；`git grep` 在 `apps/backend/src` 與 `apps/backend/tests`（`api.http` 與 `test_routes.py` 除外）找不到 What's New 的引用。
- 測試以替換所有 `BaseStore` 實例的 `_s3` 與處理期間的 `boto3.client` 確認沒有 S3 呼叫，並要求至少接上 3 個 store，避免「沒有 S3 呼叫」成為空洞斷言。

### 2.3 刪除管理工具與範例資料（2026-12-02）

- 由 `haiku-max-implementer` 刪除 `apps/backend/scripts/manage_whats_new.py` 與 `apps/backend/mock/` 的四份 What's New JSON（`mock/` 原本只有這四份，刪除後整個資料夾不再存在；`Dockerfile`、`Makefile` 與 workflow 都沒有引用它），並從 `apps/backend/tests/api.http` 刪除四個 What's New 請求區塊與分隔標題；前 52 行（變數與五個 `/api/photos` 區塊）的 sha256 與修改前相同。
- 原驗收搜尋範圍含 `apps/backend/scripts`，但 `setup-aws-resources.sh` 仍有 What's New 的 IAM 段落；這支腳本屬於 01 的 5.5 刪除範圍，第一階段不能動。驗收條件改為排除它（與使用者回報的修正），排除後 `git grep` 沒有輸出；`PYTHONPATH=src python -m unittest discover -s tests` 的 40 個測試仍全部通過。

### 1.2 開始第二階段（2026-12-04）

- `git fetch --tags origin` 後確認：01（`2026-12-03-01-manage-all-environments-with-cloudformation`）與 02（`2026-12-04-02-launch-ai-parser-in-production`）都在 `openspec/changes/archive/`；`main` 的 `apps/backend/pyproject.toml` 為 `1.7.1`、tag 為 `backend-v1.7.1`，與任務預期的 `1.7.0` 不同，依 design 重新計算仍是 `2.0.0`（見變更紀錄）；`openspec/specs/infrastructure-environments/spec.md` 不含 `/api/whatsNew`；`infra/api-gateway.yaml` 有 What's New 路由、專屬整合、呼叫權限（`SourceArn` 為 `/*/*/api/whatsNew`）與 `HasWhatsNewRoute` 條件；`infra/photo-resources.yaml` 的 Python 受管政策有 `whatsnew/*` 的讀寫與限定 `whatsnew/` 前綴的 `ListBucket`（正式 Python 的 `ListBucket` 只開放給這個前綴，這也是 issue #44 的成因；移除後 issue #44 的行為不變）。
- 在 worktree 中 `git rebase origin/main`：唯一的衝突是 `apps/backend/pyproject.toml` 的版號，取 `2.0.0`；分支的 3 個 commit 接在 `ed849c2` 之後。
- worktree 中後端的 `PYTHONPATH=src python -m unittest discover -s tests` 43 個測試通過，`ruff check` 與 `ruff format --check` 通過。
- 之後移除 worktree，主工作目錄切到 `features/remove-whats-new`。

### 2.2 從模板移除 What's New（2026-12-04）

- 由 `sonnet-xhigh-implementer` 實作：`infra/api-gateway.yaml` 刪除 `HasWhatsNewRoute` 條件、`WhatsNewIntegration`、`WhatsNewInvokePermission` 與 `WhatsNewRoute`，stage 的 `DependsOn` 註解改為通則；`infra/photo-resources.yaml` 刪除 `HasWhatsNewRoute` 條件與 Python 受管政策的 `S3WhatsNewReadWrite`、`S3WhatsNewList`，改寫 bucket 與 `AllowBucketObjectCheck` 的說明（正式 Python 沒有任何 `s3:ListBucket`）。`/api/photos`、AI 路由、`jobs/`、`packages/` 與自我呼叫的權限不變。主對話另把受管政策「已有 5 個版本」的過時註解改為接管後的實況（版本數維持在 2 個）。
- 測試：新增 `requireNoWhatsNewInTemplate`、`TestAPIGatewayHasNoWhatsNewRoute`（spectra-scenario「Define no What's New route in the templates」）與 `TestPhotoResourcesGrantNoWhatsNewAccess`（「Grant no What's New access in the templates」），以測試與正式參數檔求值後斷言沒有含 `/api/whatsNew` 的路由、沒有 `HasWhatsNewRoute` 條件、Python 政策的資源與條件值不含 `whatsnew`；原本斷言 What's New 存在的檢查改寫或移除，01、02 的其他斷言保留。
- 驗證：四份模板的 `cfn-lint`、`infra/contract` 的 `go test -race ./...`（5 個套件）、`apps/backend-go` 的 `go test -race ./...` 通過，`gofmt` 與 `go vet` 乾淨。以 `naver-test-deployer` 對 `test-photo-resources` 與 `test-api-gateway` 建立預覽用 change set（受保護參數沿用前值），兩者都回應「沒有變更」，已刪除。
- 2.4 的可修改清單補上 `infra/contract/account/account_bootstrap_test.go` 的範例物件名稱：它以 `whatsnew/a.json` 當作「部署角色不能讀寫正式 bucket 物件」的範例，會被 2.4 的 `git grep` 抓到。

### 2.4 從文件移除 What's New（2026-12-04）

- 由 `sonnet-xhigh-implementer` 實作：`apps/backend/README.md` 與兩份 `apps/backend/docs/README_*.md` 刪除 What's New 的 API 說明、目錄結構、管理腳本用法與 `naver-prod-deployer` 的指令；`apps/backend/CLAUDE.md` 的概述、目錄、S3 key 格式與 API 表只剩 `/api/photos`；`infra/README.md` 刪除差異清單中的 What's New 路由與條件範例，`naver-prod-deployer` 的用途改為匯入、部署帳戶基礎 stack、首次建立或重建 `prod-ai-parser`、AI 費用的緊急止血與其他緊急修復，`NaverProdDeployerPolicy` 的說明拿掉 `whatsnew/` 權限，並提醒沒有任何腳本再從本機 `.env` 載入 AWS 金鑰、舊金鑰應刪除；`infra/contract/account/account_bootstrap_test.go` 的範例物件名稱改為 `jobs/a.json`。主對話另改寫 `apps/backend/.env.example` 中提到管理腳本與 `whatsnew/` 的註解。
- 完成條件的 `git grep` 補上排除 `infra/contract/shared`：2.2 新增的回歸測試刻意斷言 What's New 不存在，一定含有這個字（design 的驗收方式同步更新）。
- 驗證：`git grep -n -i -E 'whats_?new' -- . ':!openspec' ':!.archify' ':!apps/backend/tests/test_routes.py' ':!infra/contract/shared'` 沒有輸出；`infra/contract` 的 `go test -race ./...` 通過；文件沒有帳號 ID、bucket 名稱或 API 網址。

### 3.1 合併前預覽正式 stack 的變更（2026-12-04）

- 使用者同意後以 `--profile naver-root` 啟用 `naver-prod-deployer` 的金鑰（`NaverProdDeployerPolicy` 預設版本為 v3），並決定一直用到 4.2 結束再停用。
- 以 `naver-prod-deployer`、分支上的模板、正式參數檔與 `--role-arn` 指定的正式執行角色（`aws cloudformation deploy --no-execute-changeset`，`PythonImageUri` 與 `WebOrigin` 沿用現值）建立兩份不執行的 change set：`prod-photo-resources` 只修改 `PythonPolicy` 的 `PolicyDocument`（`Replacement: False`；目前 5 段 statement 中移除 `S3WhatsNewReadWrite` 與 `S3WhatsNewList`，保留 `S3JobStorage`、`S3PackageStorage`、`LambdaSelfInvoke`；受管政策目前 2 個版本）；`prod-api-gateway` 只刪除 `WhatsNewRoute`、`WhatsNewIntegration`、`WhatsNewInvokePermission`。沒有任何 `Replacement`，與預期相符；說明後刪除兩份 change set。
- `prod-api-gateway` 另有一份 2026-12-03 Backend CD 留下、狀態為 `FAILED`（沒有變更）的 change set，不會被執行，保留不動。

### 開 PR 前的 verify 與 review（2026-12-04）

- `/spectra-verify`（比對起點 `ed849c2`）：程式、模板、測試與文件都符合規格與設計；3.1～4.2 尚未完成屬預期。建議採納：需求「Project identities cannot access retired What's New data」原本寫「不得授予該前綴的存取」，但測試環境的 Python 有整個測試 bucket 的 `s3:ListBucket`（01 的設計），字面上也涵蓋 `whatsnew/`；改為「不得授予該前綴下物件的讀寫，或限定於該前綴的列舉權限」，與情境實際檢查的範圍一致，審查譯本同步更新。
- `/spectra-review`（`--base ed849c2`，Spectra 記錄的 13 個檔案）：沒有發現問題。第一階段兩個 commit 的 Python 變更不在 Spectra 的記錄範圍內，由主對話另外檢視 diff：只移除兩個套件對 What's New 模組的匯入、`api.http` 的 What's New 請求範例，以及刪除 What's New 專用的檔案，沒有問題。
- PR #48：CI 全部通過，LKAIKit 審查為 🟢、沒有留言；使用者授權「CI 與 LKAIKit 都通過就代為合併」，squash 合併為 `76e4272`。

### 3.2 正式部署驗收（2026-12-04）

- 合併後 Backend CI、Backend Go CI、Infra CI 成功。Backend CD 推送 `2.0.0-76e42725da64`，`prod-photo-resources` 與 `prod-api-gateway` 都更新成功，建立 `backend-v2.0.0` 與 Release；正式 Python 函式的映像 digest 與推送的 digest 相同，`LastUpdateStatus` 為 `Successful`。Backend Go CD 的 build 成功、deploy 與 release 略過，notice 逐一列出 `apps/backend-go`、`infra/ai-parser.yaml`、`infra/params/prod-ai-parser.json` 自 `backend-go-v1.0.1` 以來都沒有變更。
- 正式 API 的路由只剩 `POST /api/photos` 與 `POST /api/photos/agent`；`POST /api/whatsNew` 回 404。
- 以桌面版測試文章對正式 API 跑 Python 模式：提交 202、狀態 completed、23 張照片，打包並下載的 ZIP 為 23 個檔案。
- 漂移偵測：`prod-photo-resources` 與 `prod-api-gateway` 都是 `IN_SYNC`。

### 4.1 備份並清除 whatsnew/ 物件（2026-12-04）

- 以 `naver-prod-deployer` 唯讀列出正式 bucket 的 `whatsnew/`：14 個現行物件（12 個 JSON：1.4.0、1.4.2、1.5.0 各四個語系；另 2 個資料夾標記），共 459,668 位元組；版本控制另有 13 個舊版本與 5 個刪除標記。
- 使用者同意後以 `aws s3 sync` 把現行物件備份到 repo 外的使用者家目錄（`~/naver-blog-whatsnew-backup-2026-12-04/whatsnew/`；舊版本不備份），核對備份為 12 個檔案、459,668 位元組，與 S3 相符後，以 `delete-objects` 逐一指定 `VersionId` 永久刪除 27 個版本與 5 個刪除標記（共 32 個），沒有錯誤。
- 結果：正式 bucket `list-objects-v2 --prefix whatsnew/ --no-paginate` 的 `KeyCount` 為 0，`list-object-versions --prefix whatsnew/` 沒有任何版本或刪除標記。以 `naver-test-deployer` 檢查測試 bucket 的 `whatsnew/`：`KeyCount` 為 0，沒有版本或刪除標記。

### 4.2 收回 whatsnew/ 權限並停用金鑰（2026-12-04）

- 確認 AWS 上 `NaverProdDeployerPolicy` 的預設版本為 v3（版本數 3），內容與 02 記錄的 v3 相同；含 `whatsnew` 的只有 `WhatsNewObjects`（`s3:GetObject`、`PutObject`、`DeleteObject`、`DeleteObjectVersion`）與 `WhatsNewList`（`s3:ListBucket`、`ListBucketVersions`，限定 `whatsnew/*` 前綴）。`NaverTestDeployerPolicy`（v3）沒有任何 `whatsnew` 權限，不需要修改。
- 使用者同意後以 `--profile naver-root` 建立 v4 並設為預設：v3 移除上述兩段 statement（15 段變 13 段），02 加入的權限都保留；版本數為 4。
- 政策模擬 9 項全部符合：`whatsnew/` 物件的 `s3:GetObject`、`s3:PutObject`、`s3:DeleteObjectVersion` 與 `s3:prefix` 為 `whatsnew/` 的 `s3:ListBucket` 都是 `implicitDeny`；正式 stack 的 `CreateChangeSet`、推送正式 Go 映像、正式 secret 的 `DescribeSecret`、`prod-ai-parser-*` 的保留並行數與正式 stage 的 `apigateway:PATCH` 仍是 `allowed`。
- 停用 `naver-prod-deployer` 的金鑰，`list-access-keys` 顯示 `Inactive`。
