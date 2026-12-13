## Context

- `infra/platform/photo-storage.yaml` 定義兩個環境共用的照片 bucket，正式由 Platform CD（版號檔 `infra/platform/VERSION`，目前 1.1.1）更新 `prod-photo-storage`，測試由 Deploy Test 以 main 的模板更新 `test-photo-storage`。
- 目前兩個環境的差異：
  - 版本控制：Mappings `EnvironmentSettings.BucketVersioning`，測試 `Suspended`、正式 `Enabled`。
  - `packages/` 到期：條件 `ExpireTemporaryPackages`（只有測試成立）控制規則 `expire-packages`（1 天到期、1 天清除未完成的分段上傳）。
  - `jobs/` 清除未完成的分段上傳：條件 `CleanUpIncompleteUploads`（只有測試成立）。`infra/photo-resources.yaml` 也有同名條件，控制打包服務角色的 `s3:AbortMultipartUpload`。
- 兩個環境都有規則 `expire-jobs`（`jobs/` 1 天到期）。沒有任何規則清理舊版本或刪除標記。
- 程式沒有用到物件版本：Python 與 Go 都只用 ETag 做條件寫入，沒有讀寫 `VersionId`。版本控制改成 `Suspended` 不影響條件寫入。
- 打包服務已處理「ZIP 被生命週期刪除」的情況：快取索引指向的 ZIP 不存在時當成沒有快取、重新打包（`backend-image-packaging` 的「Expired cache (ZIP deleted by lifecycle)」）。
- 相關的既有決策：
  - `move-photo-bucket-to-storage-stack` 的 Non-Goals「不改 bucket 的任何設定：正式 `packages/` 的到期規則、舊版本清理與版本控制改為 Suspended 是 #73」：這是那個 change 的範圍限制，這個 change 就是 #73。
  - `01-manage-all-environments-with-cloudformation` 的 Non-Goals「處理正式 bucket 的儲存累積……另行追蹤」：同樣是範圍限制。
  - `03-remove-whats-new` 的決策「正式資料先備份到 repo 外再刪除」：理由是那次刪除的 `whatsnew/` 是使用者看得到、無法重建的內容。這個 change 刪除的是可以重新產生的暫存檔與它們的舊版本，所以不備份；但沿用「刪除前列出數量、取得同意」的做法（見決策「刪除前量測並由擁有者確認」）。
  - `03-remove-whats-new` 的決策「合併前預覽正式 stack 的變更清單」：沿用。

## Goals / Non-Goals

**Goals:**

- 正式 bucket 不再累積 `packages/` 的 ZIP、物件的舊版本與刪除標記。
- 兩個環境的 bucket 保留規則與版本控制相同，測試環境能代表正式環境。

**Non-Goals:**

- 不改 `jobs/` 的到期規則與 `CleanUpIncompleteUploads` 條件（`jobs/` 的任務文件不用分段上傳）。
- 不改 bucket 名稱、加密、公開存取封鎖、擁有權設定與 export。
- 不動 `infra/photo-resources.yaml` 與兩個函式的權限。
- 不備份要被刪除的舊版本與 ZIP。
- 不改打包 log 的存放位置（#72）。

## Decisions

### packages/ 在兩個環境都 1 天到期

移除條件 `ExpireTemporaryPackages`，規則 `expire-packages` 一律加入，內容照測試環境現況：`Prefix: packages/`、`ExpirationInDays: 1`、`AbortIncompleteMultipartUpload.DaysAfterInitiation: 1`。正式環境因此也會清除 `packages/` 底下未完成的分段上傳（打包服務以 boto3 的 `upload_file` 上傳 ZIP，超過它預設的 8 MB 門檻時會自動改用分段上傳）；生命週期清除不需要函式角色的 `s3:AbortMultipartUpload` 權限，所以 `infra/photo-resources.yaml` 不必改。

考慮過的做法：正式環境只加到期、不清除未完成的分段上傳。不採用：同一條規則在兩個環境寫法不同，還要再加一個條件；未完成的分段上傳也是一樣的暫存資料。

### 新增一條規則清理舊版本與刪除標記

新增規則 `clean-up-old-versions`，涵蓋整個 bucket（不設 `Prefix`），兩個環境都加入：

- `NoncurrentVersionExpiration.NoncurrentDays: 1`：物件變成舊版本 1 天後永久刪除。
- `ExpiredObjectDeleteMarker: true`：物件只剩刪除標記（沒有任何版本）時，把刪除標記也清掉。

規則放在 `expire-jobs`、`expire-packages` 之後。改成 `Suspended` 之後，新的寫入都使用 `null` 版本 ID，但 `Enabled` 期間寫入、目前仍是目前版本的物件會保留原本的非 `null` 版本 ID：之後覆寫或刪除這些 key 時，原本的版本才會變成舊版本，從那時起 1 天後刪除。所以這條規則清理的範圍是：切換前已經是舊版本的資料、切換後才變成舊版本的這類資料，以及刪除標記；保留它也讓日後若誤開版本控制時仍會清理。（依 PR #126 的 LKAIKit 審查更正）

考慮過的做法：舊版本保留 7 或 30 天當作誤刪的復原窗口。不採用：bucket 裡只有 1 天就到期的暫存資料，目前的舊版本都是覆寫或到期留下的暫存資料（3.1 的盤點：`jobs/` 的任務文件 1492 個，`packages/` 的 ZIP、打包結果與快取索引共 277 個，沒有其他前綴），都可以重新產生，沒有需要復原的內容。

### 版本控制在兩個環境都改為 Suspended

`VersioningConfiguration.Status` 在兩個環境都是 `Suspended`。兩個環境不再有差異，所以移除 Mappings `EnvironmentSettings`（模板開頭說明環境差異來源的註解跟著改成兩處：參數檔與 Conditions）。S3 不能從「已開啟過版本控制」回到「從未開啟」，`Suspended` 是唯一能停止保留舊版本的狀態。

### 刪除前量測並由擁有者確認

生命週期刪除舊版本無法復原。合併前：

1. 以 `naver-prod-deployer`（平時停用，使用者同意後暫時啟用、用完停用）唯讀量測正式 bucket：目前版本數、舊版本數、刪除標記數、各自的總大小，依前綴（`jobs/`、`packages/`、其他）分開列出，並列出 `packages/` 裡超過 1 天的 ZIP 數量與大小。`jobs/`、`packages/` 以外若有物件，逐一列出名稱。
2. 以同一個身分建立 `prod-photo-storage` 的變更集（不執行），確認只有 `PhotoBucket` 一個資源是 `Modify`、`Replacement` 是 `False`，然後刪除變更集。
3. 把量測結果與變更清單交給擁有者，取得同意後才合併。

量測需要的權限（`s3:ListBucketVersions`、`cloudformation:CreateChangeSet` 等）如果 `naver-prod-deployer` 沒有，記下「未量測」與缺少的權限，由擁有者決定是否繼續。

### 平台版號 bump minor

保留規則改變了正式 bucket 的行為（ZIP 1 天後消失、舊版本被刪除），屬於行為變更：`infra/platform/VERSION` 從 1.1.1 改成 1.2.0。沒有 bump 時 Platform CD 會略過部署。

## Implementation Contract

**Behavior**（Platform CD 部署 1.2.0 後的正式 bucket）：

- `aws s3api get-bucket-versioning` 回 `Status: Suspended`。
- `aws s3api get-bucket-lifecycle-configuration` 有三條規則，依序是：
  - `expire-jobs`：`jobs/`、1 天到期（正式環境沒有清除未完成的分段上傳）。
  - `expire-packages`：`packages/`、1 天到期、1 天清除未完成的分段上傳。
  - `clean-up-old-versions`：整個 bucket、舊版本 1 天後刪除、清除只剩刪除標記的物件。
- 生命週期由 S3 非同步執行，通常在 1 到 2 天內清完；之後再量一次，舊版本與刪除標記的數量應該明顯下降（估計，以部署後的量測確認）。

**Interface / data shape**（`infra/platform/photo-storage.yaml`）：

- `Conditions` 只剩 `CleanUpIncompleteUploads` 與 `HasWebOrigin`、`HasPhotoBucketName`；沒有 `ExpireTemporaryPackages`。
- 沒有 `Mappings`。
- `LifecycleConfiguration.Rules` 在兩個環境都是三條，順序與內容如上；`TransitionDefaultMinimumObjectSize` 不變。
- `VersioningConfiguration.Status: Suspended`。
- export `<環境>-PhotoBucketName` 不變。

**Failure modes**：

- Platform CD 更新 `prod-photo-storage` 失敗時，CloudFormation 回滾，不更新 `prod-api-gateway`，也不建立 `platform-v1.2.0` 的 tag 與 Release。
- 變更集若顯示 `PhotoBucket` 需要取代（`Replacement: True`）或有其他資源變動，停止合併並回報。

**Acceptance criteria**：

- `infra/contract` 的 `go test -race -count=1 ./platform` 通過，其中正式與測試儲存桶的測試都要求：版本控制 `Suspended`、三條生命週期規則、沒有 `ExpireTemporaryPackages` 與 Mappings。
- `cfn-lint infra/platform/photo-storage.yaml` 沒有錯誤。
- 合併前的量測與變更集預覽記在 tasks，擁有者同意後才合併。
- 部署後以 `naver-prod-deployer` 讀取正式 bucket 的版本控制與生命週期設定，符合上面的 Behavior。

**Scope**：

- 範圍內：`infra/platform/photo-storage.yaml`、`infra/contract/platform/photo_storage_test.go`、`infra/platform/VERSION`、`infra/README.md` 對 bucket 保留規則的說明。
- 範圍外：`infra/photo-resources.yaml`、`infra/ai-parser.yaml`、API Gateway、程式碼、`jobs/` 的規則。

## Risks / Trade-offs

- [舊版本永久刪除，無法復原] → bucket 只有暫存資料；合併前量測並由擁有者確認，`jobs/`、`packages/` 以外若有物件會逐一列出。
- [使用者手上超過 1 天的打包下載連結會失效] → 下載連結本來就是限時的預先簽章網址；再次要求打包時，打包服務會發現 ZIP 不存在而重新打包。
- [Platform CD 也會更新 `prod-api-gateway`] → API Gateway 模板沒有改動，CloudFormation 不會有變更。
- [量測指令需要的權限不足] → 記下「未量測」與缺少的權限，由擁有者決定是否繼續。
- [正式角色沒有 `s3:ListBucket` 時，刪除會讓查詢從 404 變成 500]（PR #126 的 `/code-review high` 指出）→ 正式的照片函式與打包服務角色目前沒有 `s3:ListBucket`，讀不存在的物件時 S3 回 `AccessDenied`。`packages/` 開始到期後，查詢已到期的打包任務會回 500；打包結果檔與快取索引被刪除的先後沒有保證，重新下載也可能回 500。刪除標記被清掉後，過期任務的 key 不再有任何版本，查詢也可能從 404 變成 500。處理方式：`return-404-for-missing-job`（#44）讓兩個角色在每個環境都有 `s3:ListBucket`，這個 change 必須在 #44 部署到正式環境（`backend-v2.1.7`）之後才合併；3.3 的合併條件包含這一項。

## Migration Plan

1. 合併前完成量測、變更集預覽與擁有者確認。
2. 合併後 Platform CD 更新 `prod-photo-storage`，bucket 不需要停用。
3. 部署後確認設定；1 到 2 天後再量一次舊版本與刪除標記。
4. 回復：還原模板並再 bump 一次平台版號。已被刪除的舊版本與 ZIP 無法還原；版本控制可以改回 `Enabled`。
