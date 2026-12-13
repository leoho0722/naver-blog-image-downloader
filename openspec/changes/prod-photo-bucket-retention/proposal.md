## Why

正式照片 bucket（`naver-blog-download-jobs`，由 `prod-photo-storage` 管理）只有 `jobs/` 的 1 天到期規則，存的資料卻只是暫存檔，越積越多（#73）：

- `packages/` 的打包 ZIP 沒有到期規則，一直累積。測試環境已經有 1 天到期，打包服務也已經處理「ZIP 被生命週期刪除」的情況（重新打包），只差正式環境沒有規則。
- 版本控制是 `Enabled`。任務文件在處理過程中會被覆寫多次（建立、確認派送、寫回結果、逾期收斂），每次覆寫都留下一個舊版本；`jobs/` 到期時也只是加上刪除標記，舊版本仍留在 bucket 裡。沒有任何規則清理舊版本與刪除標記。
- 這些都是可以重新產生的暫存資料，保留舊版本沒有用途。

前一個 change `move-photo-bucket-to-storage-stack` 把 bucket 搬進平台發版線時刻意不改設定，把這三件事留給 #73。

## What Changes

- **`packages/` 在兩個環境都 1 天到期**：生命週期規則 `expire-packages` 不再只限測試環境；正式環境也一併清除 `packages/` 底下 1 天未完成的分段上傳。
- **清理舊版本與刪除標記**：新增一條涵蓋整個 bucket 的規則，舊版本在變成舊版本 1 天後永久刪除，只剩刪除標記的物件把刪除標記一併清掉。兩個環境相同。
- **版本控制改為 `Suspended`**：正式環境之後覆寫物件不再留下舊版本，和測試環境相同。
- **由平台發版線部署**：`infra/platform/VERSION` bump minor（1.1.1 → 1.2.0），Platform CD 更新 `prod-photo-storage`。
- **刪除前先量測並請擁有者確認**：生命週期刪除的舊版本無法復原。合併前以唯讀指令量測正式 bucket 的舊版本、刪除標記與 `packages/` 的數量和大小，預覽正式 stack 的變更清單，由擁有者確認後才合併。

## Non-Goals

- 不改 `jobs/` 的到期規則，也不改 `jobs/` 只在測試環境清除未完成分段上傳的設定（任務文件不用分段上傳）。
- 不改 bucket 的名稱、加密、公開存取封鎖、擁有權設定，也不動兩個函式的角色權限（`s3:ListBucket` 是 #44 的 change `return-404-for-missing-job`）。
- 不備份要被生命週期刪除的舊版本與 `packages/` ZIP：它們都是暫存資料，可以重新產生。
- 不改打包 log 的存放位置（#72）。

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `infrastructure-environments`: 新增「照片 bucket 只保留暫存資料」的需求：兩個環境的 `jobs/`、`packages/` 1 天到期，舊版本與刪除標記會被清理，版本控制為 `Suspended`。

## Impact

- Affected specs: infrastructure-environments
- Affected code:
  - Modified:
    - infra/platform/photo-storage.yaml
    - infra/contract/platform/photo_storage_test.go
    - infra/platform/VERSION
    - infra/README.md
  - New: none
  - Removed: none
- 部署：合併後 Platform CD 依序更新 `prod-photo-storage` 與 `prod-api-gateway`（API Gateway 模板沒有改動）。測試環境的 `test-photo-storage` 由之後的 Deploy Test 以 main 的模板更新。
