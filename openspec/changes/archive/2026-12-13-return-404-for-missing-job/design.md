## Context

- 照片函式與打包服務函式都在 `infra/photo-resources.yaml`。兩個執行角色對照片 bucket 的權限：
  - 照片函式（受管政策 `PythonPolicy`）：`jobs/*` 的 `s3:GetObject`、`s3:PutObject`。
  - 打包服務（角色的內嵌政策）：`jobs/*` 與 `packages/*` 的 `s3:GetObject`、`s3:PutObject`。
  - 只有測試環境另有整個 bucket 的 `s3:ListBucket`（statement `S3BucketObjectCheck`，由條件 `AllowBucketObjectCheck` 控制）。
- Go AI 解析器的角色（`infra/ai-parser.yaml` 的 `CheckJobObjectExistence`）在兩個環境都有整個 bucket 的 `s3:ListBucket`，Go 讀不到任務時能拿到 `NoSuchKey`。
- Python 的一般讀取（`apps/backend/src/storage/s3.py` 的 `read_json`、`read_json_with_etag`）只把 `NoSuchKey` 當成不存在，其他 S3 錯誤往外拋。這是 spec 刻意要求的行為（`backend-photo-extraction` 的「Propagate an S3 error other than a missing job」），測試也這樣斷言（`apps/backend/tests/test_extraction_flow.py` 讀到 `AccessDenied` 要往外拋）。
- 快取索引與 ZIP 存在檢查用的是寬鬆讀取（`read_json_lenient`、`object_exists_lenient`）：任何 S3 錯誤都當成沒有快取。註解寫的理由是「正式角色沒有 `s3:ListBucket`」。
- 過去的 change 都把這個差異留給 #44：`01-cover-python-backend-flows` 與 `02-split-python-backend-by-responsibility` 的 Non-Goals 都寫明「spec 的不存在回 404 是 S3 回 `NoSuchKey` 時的行為；正式角色沒有 `s3:ListBucket` 而回 500，由 #44 處理」。這兩項是各自 change 的範圍限制，不是否決，這個 change 就是 #44。
- 部署：`infra/photo-resources.yaml` 屬於後端發版線，Backend CD 以 CloudFormation 更新正式的 photo-resources stack。正式部署角色已有 `iam:CreatePolicyVersion`、`iam:DeletePolicyVersion`、`iam:PutRolePolicy`（`infra/account-bootstrap.yaml`），能更新兩個角色的政策。
- 測試環境：Deploy Test 一律用 main 的模板與參數檔，分支上的模板改動在合併前不會套用到測試環境；測試環境本來就有 `s3:ListBucket`，所以合併前也看不到差異。

## Goals / Non-Goals

**Goals:**

- 正式環境查詢、要求打包不存在的任務，以及查詢不存在的打包任務時，回 HTTP 404 與既有的訊息，不再回 500。
- 照片函式與打包服務角色的 bucket 權限在兩個環境一致，測試環境的結果能代表正式環境。

**Non-Goals:**

- 不改 Python 程式的判斷邏輯：一般讀取照舊只把 `NoSuchKey` 當成不存在，其他錯誤照常往外拋。
- 不改寬鬆讀取的行為（快取索引、ZIP 存在檢查仍把任何 S3 錯誤當成沒有快取），只更新註解裡「正式角色沒有 `s3:ListBucket`」的說法。
- 不改 Go AI 解析器的角色，它已經有 `s3:ListBucket`。
- 不處理任務服務（#66）之後的權限設計；#66 拆出任務服務時，會重新決定哪些角色能讀 `jobs/`。

## Decisions

### 兩個角色在每個環境都加上整個 bucket 的 s3:ListBucket

移除條件 `AllowBucketObjectCheck`。照片函式受管政策與打包服務內嵌政策的 `S3BucketObjectCheck`（`Action: s3:ListBucket`、`Resource` 是整個 bucket 的 ARN）改成一律加入，位置和寫法照測試環境現在的樣子。正式環境讀取不存在的物件時，S3 就回 `NoSuchKey`，既有程式照 spec 回 404。

考慮過的做法：

- **程式把 `AccessDenied` 也當成不存在**：不採用。這樣真正的權限錯誤（例如日後誤刪了 `jobs/*` 的 `s3:GetObject`）會變成「任務不存在」，問題被藏起來；也違反 spec 的「Propagate an S3 error other than a missing job」與既有測試。
- **`s3:ListBucket` 加上 `s3:prefix` 條件，只限 `jobs/`、`packages/`**：不採用。S3 判斷「回 404 還是 403」時，`GetObject` 的請求裡沒有 `s3:prefix` 這個條件鍵，加了條件的 `s3:ListBucket` 可能不會生效、照樣回 403。這一點沒有實測過（估計），而 Deploy Test 用 main 的模板，合併前沒辦法在測試環境驗證；不加條件的寫法則和 Go 角色、測試環境現況相同，已知可以拿到 `NoSuchKey`。

### 寬鬆讀取的行為不變，只更新註解

`read_json_lenient`、`object_exists_lenient` 與打包服務的快取索引讀取，仍把任何 S3 錯誤當成沒有快取。它們的註解目前寫「正式角色沒有 `s3:ListBucket`，所以讀到 `AccessDenied`」，改成說明「寬鬆處理是為了快取讀取失敗時重新打包，不讓整個請求失敗」，不再以缺少權限當理由。`apps/backend/CLAUDE.md` 的同一段說明也跟著改。

### 合併前以合約測試驗收，合併後才在正式環境實測

合併前能驗證的只有模板本身：`infra/contract` 的 Go 合約測試與 cfn-lint。正式 API 的 404 要等 Backend CD 部署 2.1.7 後，以 `curl` 確認；測試環境本來就有 `s3:ListBucket`，Deploy Test 看不到差異，所以這個 change 不安排 Deploy Test。

### 後端版號 bump patch

模板屬於後端發版線，沒有 bump 版號時 Backend CD 會略過部署。這是 bug 修正、外部介面不變，所以 patch：2.1.6 → 2.1.7（在 `apps/backend` 執行 `uv version --bump patch`，`uv.lock` 一起更新）。

## Implementation Contract

**Behavior**（Backend CD 部署 2.1.7 後的正式 API）：

| 請求 | 回應 |
| --- | --- |
| `{"action": "status", "job_id": <不存在的 ID>}` | HTTP 404 `{"error": "任務不存在"}` |
| `{"action": "package", "job_id": <不存在的 ID>, "indices": [0]}` | HTTP 404 `{"error": "任務不存在"}` |
| `{"action": "package_status", "package_id": <不存在的 ID>}` | HTTP 404 `{"error": "打包任務不存在"}` |
| 送出一篇正常文章並輪詢 | 任務照常變成 `completed` |

**Interface / data shape**（`infra/photo-resources.yaml`）：

- `Conditions` 不再有 `AllowBucketObjectCheck`。
- 照片函式受管政策 `PythonPolicy` 的 statement 順序：`S3JobStorage`、`S3BucketObjectCheck`、`LambdaSelfInvoke`、`LambdaPackagerInvoke`，兩個環境相同。
- 打包服務內嵌政策的 statement：`WriteOwnLogs`、`S3JobStorage`、`S3PackageStorage`、（只有測試環境）`S3PackageUploadAbort`、`S3BucketObjectCheck`、`LambdaSelfInvoke`。
- `S3BucketObjectCheck` 的寫法照測試環境現況：`Effect: Allow`、`Action: s3:ListBucket`（字串，不包成清單）、`Resource` 是 `arn:${AWS::Partition}:s3:::${BucketName}`，`BucketName` 來自 `${Environment}-PhotoBucketName` 的 export。
- 模板的註解與 `infra/README.md` 的「測試專用的 S3 權限」不再把 `s3:ListBucket` 列為測試專用。

**Failure modes**：

- S3 回 `NoSuchKey` 以外的錯誤（包括其他原因的 `AccessDenied`）照常往外拋，Lambda 以錯誤結束、API 回 500，和現在相同。
- Backend CD 更新 stack 失敗時，CloudFormation 回滾，不建立 `backend-v2.1.7` 的 tag 與 Release；正式環境維持 2.1.6。

**Acceptance criteria**：

- 在 `infra/contract` 執行 `go test -race -count=1 . ./shared` 通過，其中：
  - `TestPhotoResourcesConditionsFollowEnvironment` 的條件表沒有 `AllowBucketObjectCheck`。
  - `TestPhotoResourcesProductionPolicies` 的正式存取政策 statement 含 `S3BucketObjectCheck`。
  - `TestPackagerRoleInlinePolicy` 的兩個環境都有 `S3BucketObjectCheck`。
  - `TestPackagerRoleS3Access` 的正式兩列，整個儲存桶那一組是 `s3:ListBucket`。
- `cfn-lint infra/photo-resources.yaml` 沒有錯誤。
- 後端 `unittest` 全部通過，`ruff check`、`ruff format --check` 通過。
- 部署後的 `curl` 結果符合上面的 Behavior 表。

**Scope**：

- 範圍內：`infra/photo-resources.yaml` 的兩個角色與條件、`infra/contract/shared/photo_resources_test.go`、`infra/README.md`、寬鬆讀取的註解（`apps/backend/src/storage/s3.py`、`apps/backend/src/packager/repository.py`）、`apps/backend/CLAUDE.md`、後端版號。
- 範圍外：Python 程式的判斷邏輯、Go 的角色與程式、API Gateway、Web、任務服務（#66）。

## Risks / Trade-offs

- [兩個角色能列出整個 bucket 的物件名稱，包括其他任務與打包的 ID] → 權限只在 Lambda 執行角色內，不會出現在 API 回應裡；Go 角色與測試環境已經是這樣。#66 拆出任務服務時會重新收窄。
- [正式的受管政策會多一個版本] → CloudFormation 更新受管政策時新增版本、保留上一個，版本數維持 2 個，和之前的模板更新相同。
- [合併前無法在測試環境看到差異] → 以合約測試確保模板內容正確，部署後立即以 `curl` 驗收；結果不符時以新的 patch 版本回復（還原模板並再 bump 一次版號）。

## Migration Plan

1. 合併後 Backend CD 以 CloudFormation 更新正式的 photo-resources stack，兩個角色的政策各自更新，不需要停機。
2. 部署完成後依 Implementation Contract 的 Behavior 表驗收。
3. 回復：還原 `infra/photo-resources.yaml` 的改動並再 bump 一次後端 patch 版號，由 Backend CD 部署；正式環境回到查詢不存在的任務回 500 的現況。
