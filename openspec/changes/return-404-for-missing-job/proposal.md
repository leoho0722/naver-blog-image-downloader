## Problem

正式環境查詢不存在的任務時，API 回 HTTP 500 `{"message":"Internal Server Error"}`，不是程式設計的 HTTP 404「任務不存在」（#44）。

- 重現方式：對正式 API 的 `POST /api/photos` 送出 `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000000"}`。2026-12-13 實測回 HTTP 500。
- 正式 bucket 的 `jobs/` 有 1 天到期的生命週期規則（`infra/platform/photo-storage.yaml` 的 `expire-jobs`），所以查詢一天前的任務、網址裡的任務編號打錯，都會看到「伺服器錯誤」。
- 打包也一樣：對不存在的任務要求打包、查詢不存在的打包任務，打包服務讀到的也是同一種錯誤，以函式錯誤結束。
- 測試環境不會發生：測試角色有 `s3:ListBucket`，同樣的請求回 HTTP 404。

## Root Cause

正式環境的照片函式角色與打包服務角色，都沒有對照片 bucket 的 `s3:ListBucket` 權限（`infra/photo-resources.yaml` 的 `S3BucketObjectCheck` 只在條件 `AllowBucketObjectCheck`，也就是測試環境成立時加入）。

S3 的規則是：讀取不存在的物件時，呼叫者有 `s3:ListBucket` 才回 `NoSuchKey`（404），沒有就回 `AccessDenied`（403），避免沒有列舉權限的人藉此探知物件是否存在。程式（`apps/backend/src/storage/s3.py` 的 `read_json_with_etag`）只把 `NoSuchKey` 當成「不存在」，其他錯誤照常往外拋；這是 spec 刻意要求的行為（`backend-photo-extraction` 的情境「Propagate an S3 error other than a missing job」）。所以正式環境的 `AccessDenied` 被當成真正的權限錯誤往外拋，Lambda 以錯誤結束，API Gateway 回 500。

## Proposed Solution

讓照片函式角色與打包服務角色在**每個環境**都有對照片 bucket 的 `s3:ListBucket`：移除條件 `AllowBucketObjectCheck`，兩個角色的 `S3BucketObjectCheck` 改成一律加入。正式環境讀取不存在的物件時，S3 就會回 `NoSuchKey`，既有程式照 spec 回 404，不必改判斷邏輯。

這是從根本原因修正：讓正式環境的 S3 回應和程式預期一致，而不是在程式裡把 `AccessDenied` 也當成不存在（那樣會把真正的權限錯誤藏起來）。

模板屬於後端的發版線，所以後端版號 bump patch（2.1.6 → 2.1.7），由 Backend CD 更新正式的 photo-resources stack。

## Success Criteria

- `infra/contract` 的 Go 合約測試：
  - `TestPackagerRoleS3Access`：正式環境兩個角色的「整個儲存桶」那一組都是 `s3:ListBucket`。
  - `TestPhotoResourcesProductionPolicies`：正式照片函式的受管政策含 `S3BucketObjectCheck`。
  - `TestPhotoResourcesConditionsFollowEnvironment`：模板不再有 `AllowBucketObjectCheck` 條件。
- CI 的 CloudFormation Template Checks（cfn-lint 與合約測試）通過。
- 後端 Python 的 `unittest` 與 `ruff` 照常通過（程式行為不變）。
- 合併並由 Backend CD 部署正式環境後，以 `curl` 對正式 API 確認：
  - `{"action": "status", "job_id": <不存在的 ID>}` 回 HTTP 404 `{"error": "任務不存在"}`。
  - `{"action": "package", "job_id": <不存在的 ID>, "indices": [0]}` 回 HTTP 404 `{"error": "任務不存在"}`。
  - `{"action": "package_status", "package_id": <不存在的 ID>}` 回 HTTP 404 `{"error": "打包任務不存在"}`。
  - 送出一篇正常文章，任務照常變成 `completed`。

## Impact

- Affected specs: infrastructure-environments
- Affected code:
  - Modified:
    - infra/photo-resources.yaml
    - infra/contract/shared/photo_resources_test.go
    - infra/README.md
    - apps/backend/src/storage/s3.py
    - apps/backend/src/packager/repository.py
    - apps/backend/CLAUDE.md
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
  - New: none
  - Removed: none
