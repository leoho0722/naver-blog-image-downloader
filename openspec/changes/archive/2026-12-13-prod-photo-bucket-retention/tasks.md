這個 change 平常放在 worktree `.spectra/worktrees/prod-photo-bucket-retention`（分支 `feat/prod-photo-bucket-retention`）。執行 `spectra` 指令時，才把 `openspec/changes/prod-photo-bucket-retention` 暫時移到主目錄，跑完立刻移回 worktree 再 commit。

## 1. 先改合約測試

- [x] 1.1 先改 `infra/contract/platform/photo_storage_test.go`，讓它描述需求「Photo bucket keeps only temporary data」，再改模板：
  - **`TestPhotoStorageProductionBucket`**：版本控制是 `Suspended`；生命週期剛好三條規則：
    - `expire-jobs`（`jobs/`、1 天到期，沒有清除未完成的分段上傳）。
    - `expire-packages`（`packages/`、1 天到期、`DaysAfterInitiation` 1）。
    - `clean-up-old-versions`。
  - **`TestPhotoStorageTestEnvironmentBucket`**：生命週期剛好三條規則，`expire-jobs` 與 `expire-packages` 都有 `DaysAfterInitiation` 1，第三條是 `clean-up-old-versions`；版本控制與 CORS 的檢查不變。
  - **新的輔助函式**：檢查 `clean-up-old-versions`，欄位剛好是 `Id`、`Status`（`Enabled`）、`NoncurrentVersionExpiration`（`NoncurrentDays` 為 1）、`ExpiredObjectDeleteMarker`（`true`），沒有 `Prefix` 與 `ExpirationInDays`。既有的 `requireLifecycleRule` 照舊用在前兩條。
  - **`TestPhotoStorageConditionsFollowEnvironment`**：`testTrue` 拿掉 `ExpireTemporaryPackages`，並確認模板不再宣告它（比照同一個測試裡已移除條件的檢查方式）。
  - **新增一項檢查**：模板沒有 `Mappings`。
  - **情境註記**：在兩個儲存桶測試上方各加兩行：
    - `// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments`
    - `// spectra-scenario: infrastructure-environments / Compare the bucket retention of the two environments / Bucket retention per environment`
  - **驗證**：在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 . ./platform`。改模板之前，任務底下要記錄上面的測試失敗、失敗原因符合預期（正式環境版本控制是 `Enabled`、規則數量不對、模板仍有 `ExpireTemporaryPackages` 或 `Mappings`），其他測試通過。

  - 執行紀錄（2026-12-13，模板修改前，devcontainer 的 `infra/contract`）：`go test -race -count=1 . ./platform` 中根套件通過；`platform` 套件只有下列 4 個測試失敗，原因符合預期：
    - `TestPhotoStorageProductionBucket`：版本控制是 `Enabled`、生命週期只有 1 條規則。
    - `TestPhotoStorageTestEnvironmentBucket`：生命週期只有 2 條規則。
    - `TestPhotoStorageConditionsFollowEnvironment`：模板仍宣告 `ExpireTemporaryPackages`。
    - `TestPhotoStorageHasNoMappings`（新增）：模板仍有 `Mappings`。

## 2. 實作

- [x] 2.1 [after: 1.1] 在 `infra/platform/photo-storage.yaml` 實作 design 的三個決策：「packages/ 在兩個環境都 1 天到期」「新增一條規則清理舊版本與刪除標記」「版本控制在兩個環境都改為 Suspended」：
  - 移除條件 `ExpireTemporaryPackages`，`expire-packages` 一律加入。
  - 在 `expire-packages` 之後新增 `clean-up-old-versions`（不設 `Prefix`，`NoncurrentVersionExpiration.NoncurrentDays: 1`、`ExpiredObjectDeleteMarker: true`）。
  - 移除 Mappings `EnvironmentSettings`，`VersioningConfiguration.Status` 直接寫 `Suspended`。
  - 模板開頭「兩個環境的差異來源」與各段註解跟著更新。
  - **驗證**：1.1 的測試通過，`go test -race -count=1 . ./platform` 全部通過；在 devcontainer 執行 `cfn-lint infra/platform/*.yaml` 沒有錯誤。
  - 執行紀錄（2026-12-13）：devcontainer 的 `infra/contract` 執行 `go vet ./...` 與 `go test -race -count=1 ./...`，6 個套件全部 ok；`gofmt -l .` 沒有輸出；`cfn-lint infra/platform/*.yaml` 沒有錯誤。
- [x] 2.2 [after: 2.1] 照 design「平台版號 bump minor」把 `infra/platform/VERSION` 從 1.1.1 改成 1.2.0；`infra/README.md` 對照片 bucket 的說明改成兩個環境的 `packages/` 都 1 天到期、舊版本與刪除標記會被清理、版本控制都是 `Suspended`，不再寫正式環境沒有 `packages/` 的到期規則。
  - **驗證**：`infra/platform/VERSION` 的內容是 `1.2.0`；內容檢查：`grep -n "packages/\|版本控制\|Suspended" infra/README.md` 列出的說明都和新的規則一致。
  - 執行紀錄（2026-12-13）：`infra/platform/VERSION` 是 `1.2.0`。README 的環境差異表移除「bucket 生命週期」「bucket 版本控制」兩列，改列唯一仍不同的 `jobs/` 清除中斷分段上傳；「已經收斂的項目」新增 bucket 保留規則；`infra/contract/platform` 的測試說明更新。README 的「已知限制」仍寫 #81「預定在 #73 之前處理」（來自 `move-photo-bucket-to-storage-stack` 的 Risks），未改，交給 3.3 由擁有者決定順序。
- [x] 2.3 [after: 2.2] 完整檢查：在 devcontainer 的 `infra/contract` 執行 `go test -race -count=1 ./...`，執行 `cfn-lint infra/platform/*.yaml` 與 `spectra coverage prod-photo-bucket-retention`。
  - **驗證**：每個指令結束碼都是 0，`spectra coverage` 沒有缺漏；結果記在這個任務底下。
  - 執行紀錄（2026-12-13）：`go test -race -count=1 ./...`（6 個套件）與 `cfn-lint infra/platform/*.yaml` 結束碼都是 0。在主目錄執行 `spectra coverage` 時看不到 worktree 的測試，回報 2 筆 missing；改在 worktree 根目錄執行 `spectra coverage prod-photo-bucket-retention --json`，結果 `annotated: 2, missing: 0`：情境與範例都對應到 `photo_storage_test.go` 的 `TestPhotoStorageProductionBucket` 與 `TestPhotoStorageTestEnvironmentBucket`。

## 3. 合併前的正式環境確認

- [x] 3.1 [after: 2.3] 照 design「刪除前量測並由擁有者確認」量測正式 bucket。使用者同意後，以 `naver-root` 暫時啟用 `naver-prod-deployer`，量完立即停用：
  - **量測**：以 `aws s3api list-object-versions` 量正式 bucket。依 `jobs/`、`packages/`、其他前綴分開，記錄目前版本、舊版本、刪除標記的數量與總大小。另外記錄 `packages/` 裡超過 1 天的目前版本數量與大小。`jobs/`、`packages/` 以外有物件時，逐一列出 key。
  - **輸出**：只記數量與大小，不貼出任務或打包的 ID。
  - **權限不足時**：記下「未量測」與缺少的權限，交給 3.3 由擁有者決定。
  - **驗證**：量測結果記在這個任務底下，並確認金鑰已回到 `Inactive`。
  - 執行紀錄（2026-12-13）：未量測。以 `naver-root` 暫時啟用 `naver-prod-deployer` 後，`aws s3api list-object-versions --bucket naver-blog-download-jobs` 回 `AccessDenied`：缺少對 bucket 的 `s3:ListBucketVersions`。結束時金鑰已停用，讀回狀態是 `Inactive`。交給 3.3 由擁有者決定（例如改用 `naver-root` 唯讀量測，或不量測直接決定）。
  - 補量紀錄（2026-12-13 11:38 UTC，擁有者指示後以 `naver-root` 唯讀執行 `aws s3api list-object-versions`，沒有啟用任何金鑰、沒有修改 bucket；回應沒有被截斷）：

    | 前綴 | 目前版本 | 舊版本 | 刪除標記（目前） | 刪除標記（舊） |
    | --- | --- | --- | --- | --- |
    | `jobs/` | 7 個，0.2 MB | 1492 個，9.4 MB | 1061 個 | 2 個 |
    | `packages/` | 737 個，11465.8 MB | 277 個，157.3 MB | 4 個 | 2 個 |
    | 其他 | 0 | 0 | 0 | 0 |

    - `jobs/`、`packages/` 以外沒有任何 key。
    - 已當舊版本超過 1 天、部署後第一批會被 `NoncurrentVersionExpiration` 清掉的：`jobs/` 1454 個（9.3 MB）、`packages/` 263 個（157.3 MB）。
    - `packages/` 超過 1 天的目前版本：737 個（全部，約 11.2 GB）。依 `apps/backend/src/storage/keys.py` 的三種 key 分類（同一份清單在本機分類，沒有再呼叫 AWS）：打包 ZIP `packages/*/images.zip` 229 個（11465.4 MB，舊版本 2 個）、打包結果 `packages/*/*_results.json` 259 個（0.4 MB，舊版本 263 個）、快取索引 `packages/cache/*.json` 249 個（不到 0.1 MB，舊版本 12 個）；沒有其他種類。
    - 部署後 `expire-packages` 讓這三種物件全部到期，變成舊版本後再過 1 天被永久刪除。之後查這些舊的打包任務會回 404「打包任務不存在」，使用者要重新送出打包；快取索引不在時，打包服務會重新打包。
    - 完整的版本清單存在 scratchpad 的 `versions-73.json`，作為 4.2 比對同一批版本的基準（scratchpad 可能被清掉，4.2 以上表的數字為準）。
- [x] 3.2 [after: 2.3] 以 `naver-prod-deployer` 建立 `prod-photo-storage` 的變更集，不執行。模板用這個分支的 `infra/platform/photo-storage.yaml`，參數用 `infra/params/prod-photo-storage.json`。
  - **驗證**：變更清單只有 `PhotoBucket` 一個資源，動作是 `Modify`、`Replacement` 是 `False`；結果記在這個任務底下，之後刪除變更集。
  - **結果不符時**：清單出現其他資源，或需要取代 bucket，就不合併，並回報給擁有者。
  - 執行紀錄（2026-12-13，與 3.1 同一次啟用）：以這個分支的模板與 `infra/params/prod-photo-storage.json` 建立變更集 `preview-prod-photo-bucket-retention`（`--change-set-type UPDATE`，未執行），狀態 `CREATE_COMPLETE`。變更清單只有一項：`PhotoBucket`（`AWS::S3::Bucket`）`Modify`、`Replacement` 為 `False`、範圍 `Properties`；細項是 `VersioningConfiguration` 與 `LifecycleConfiguration`，兩者 `RequiresRecreation` 都是 `Never`。之後已刪除變更集，金鑰讀回 `Inactive`。
- [x] 3.3 [after: 3.1, 3.2] 擁有者看過 3.1 的量測與 3.2 的變更清單後，決定是否合併。
  - **合併前提**：`return-404-for-missing-job`（#44）已由 Backend CD 部署到正式環境，`backend-v2.1.7` release 存在（見 design Risks「正式角色沒有 `s3:ListBucket` 時，刪除會讓查詢從 404 變成 500」）。
  - **驗證**：擁有者的決定與日期記在這個任務底下；擁有者同意之前不合併 PR。
  - 合併前提的確認紀錄（2026-12-13，UTC）：#44 的 PR #127 於 09:54:37 合併成 `da2b4d3`；Backend CD（run 49095342207）結論 `success`，`Deploy to production` 於 10:01:16 完成；`backend-v2.1.7` release 於 10:03:13 發布，tag 指向 `da2b4d3`。10:03:41 對正式 API 實測：不存在的任務查 `status` 與送出 `package` 都回 404「任務不存在」，不存在的打包任務查 `package_status` 回 404「打包任務不存在」。這個前提已滿足；擁有者的決定仍待記錄。
  - 擁有者的決定（2026-12-13）：看過 3.1 的補量結果（合併後會永久刪除 `packages/` 全部 737 個物件，約 11.2 GB：其中 229 個打包 ZIP，其餘是打包結果與快取索引的 JSON。3.3 決定時的說法是「約 11.2 GB 的 ZIP」，之後才依 key 分類；非 ZIP 的 508 個物件只有約 0.4 MB，同樣是設計中 1 天到期的打包暫存資料。以及 `jobs/` 1454 個、`packages/` 263 個已超過 1 天的舊版本；其他前綴沒有物件）與 3.2 的變更清單後，同意合併。

## 4. 部署後驗收

- [x] 4.1 [after: 3.3] 合併後確認 Platform CD 的這次 run 是 `success`，`platform-v1.2.0` release 存在，tag 指向合併 commit。
  - **讀回設定**：以 `naver-prod-deployer` 執行 `aws s3api get-bucket-versioning` 與 `aws s3api get-bucket-lifecycle-configuration`。
  - **驗證**：版本控制是 `Suspended`；生命週期三條規則的內容與順序符合 design 的 Implementation Contract；結果記在這個任務底下。
  - 執行紀錄（2026-12-13，UTC）：PR #126 於 12:06:31 以 squash 合併成 `e22f717`。Platform CD run 49107522282 結論 `success`（Build 12:07:12、Deploy 12:08:13、Release 12:09:50），`platform-v1.2.0` 於 12:09:45 發布，tag 指向 `e22f717`；`prod-photo-storage` 為 `UPDATE_COMPLETE`（12:07:38）。以 `naver-root` 暫時啟用 `naver-prod-deployer` 讀回：`get-bucket-versioning` 回 `Status: Suspended`；`get-bucket-lifecycle-configuration` 依序是 `expire-jobs`（`jobs/`、`Expiration.Days: 1`，沒有清除分段上傳）、`expire-packages`（`packages/`、`Expiration.Days: 1`、`AbortIncompleteMultipartUpload.DaysAfterInitiation: 1`）、`clean-up-old-versions`（`Prefix` 空字串、`NoncurrentVersionExpiration.NoncurrentDays: 1`、`Expiration.ExpiredObjectDeleteMarker: true`），三條都是 `Enabled`，`TransitionDefaultMinimumObjectSize` 仍是 `all_storage_classes_128K`。符合 design 的 Implementation Contract。結束後金鑰讀回 `Inactive`。4.2 的第一次觀測在部署滿 2 天後（2026-12-15 12:08 UTC 之後）。
- 4.2（2026-12-13 擁有者決定取消，沒有執行）[after: 4.1] 部署至少 2 天後，以 3.1 的同一組指令再量一次。
  - **驗證**：以下面「比對方式」的同一批版本為準：同一批版本依序從目前版本變成舊版本、最後被清除；三類數量記在這個任務底下。全桶的舊版本、刪除標記與 `packages/` 總數只作為趨勢參考，不作為成敗的判準（持續寫入與取整到 UTC 午夜會讓總數不會降到 0）。同一批版本連續兩次觀測都沒有進展時，查 `get-bucket-lifecycle-configuration` 與規則的狀態並回報。
  - 比對方式（2026-12-13 補充）：S3 以天數計算的到期會向上取整到 UTC 午夜，並在到期後非同步清理，部署後持續產生的 ZIP 也會讓總數看起來沒有下降。所以除了總數，再以 3.1 補量時存下的版本清單（scratchpad 的 `versions-73.json`）比對同一批版本：以 3.1 列為「已當舊版本超過 1 天」的 1717 個版本與 `packages/` 的 737 個目前版本為同一批，分三類記錄數量：仍是目前版本、已變成舊版本、已清除；在那之後才建立的版本不列入判斷。部署滿 2 天只是第一次觀測：737 個目前版本要先由 `expire-packages` 建立刪除標記，原版本才開始計算 `NoncurrentDays: 1`，加上取整到 UTC 午夜與非同步清理，第一次觀測時仍有部分沒清除是正常的，不以單次殘留判定失敗；之後每天再量一次，直到同一批都已清除，或連續兩次觀測的數量都沒有變化時才查規則並回報。清單已被清掉時，記為「無法逐筆驗證」，總數只記錄趨勢，不用來判定成敗。
  - 基準與量測身分（2026-12-13，合併前補充，依 PR #126 的 LKAIKit 審查）：同一批版本另存為 `.spectra/measurements/prod-photo-bucket-73-baseline.json`（repo 根目錄底下、git 不追蹤，權限 600），只存 `sha256(Key + Tab + VersionId)` 與種類，不含任何 key 或版本 ID：舊版本 1717 筆（`jobs/` 1454、打包結果 249、快取索引 12、ZIP 2）、`packages/` 目前版本 737 筆（打包結果 259、快取索引 249、ZIP 229）。4.2 以同樣方式計算新盤點的雜湊逐筆比對，保留到 4.2 完成。量測身分依 3.1，經擁有者同意後以 `naver-root` 唯讀執行；最小權限的唯讀身分追蹤在 #137，建好後改用它。
  - 取消的理由（2026-12-13，擁有者決定）：4.1 已讀回確認版本控制是 `Suspended`、三條生命週期規則的內容與順序都符合設計，之後的刪除由 S3 依規則自動執行；4.2 只是事後觀察清理進度，要等 S3 非同步執行（到期時間取整到 UTC 午夜）至少 1～2 天，沒有必要。這個任務不算完成；`.spectra/measurements/` 的基準檔與 #137 的唯讀身分都不再是必要條件。
