## Summary

四支會收到非同步事件的 Lambda 函式，改成在模板以 `AWS::Lambda::EventInvokeConfig` 明確寫出非同步呼叫的設定：函式出錯時的重試次數維持 2 次，事件在佇列裡最多保留的時間，從 Lambda 預設的 6 小時改成各自處理對象的期限（任務 480 秒、打包 180 秒）。帳戶基礎模板先替兩個 CloudFormation 執行角色補上管理這項設定的權限。對應 issue #203。

## Motivation

- **看不見的預設一再造成維運成本**：目前所有模板都沒有設定 `EventInvokeConfig`，非同步事件一律沿用 Lambda 的預設：函式出錯（包括逾時）時再重試 2 次，事件在佇列裡最多保留 6 小時。這個預設已經在多個 change 被列為「不在這次的範圍」或需要另外處理：
  - `split-packaging-service`：第三個 PR 原計畫要距第二個 PR 的部署至少 6 小時才合併，讓排隊中的舊事件處理完。
  - `validate-extraction-blog-url`：要考慮部署前就已經排進佇列的舊事件。
  - `log-ignored-worker-events`、`expire-and-clean-regular-extraction`、`expire-and-claim-packages`：都把它列為不做的範圍，後者明確交給 #203。
  - `01-add-job-service-write-operations`：決定「先以紀錄與指標觀察，訊號出現時再評估」；#195（打包被停掉時停在 `processing`）就是那個訊號。
- **6 小時遠比事件還有用的時間長**：任務從建立起算 480 秒（`apps/backend/src/jobs/service.py` 的 `SUBMISSION_LIFETIME_SECONDS`）、打包 180 秒（`apps/backend/src/packager/service.py` 的 `PACKAGE_LIFETIME_SECONDS`）之後，送到的事件只會被判定逾期：擷取 worker 與 AI 解析認領時得到 `expired`，打包 worker 得到 `deadline_passed`，任務服務的 `complete`／`fail` 被改成逾時失敗。這些事件留在佇列裡沒有用處，部署時卻仍要把 6 小時內的舊事件納入考量。
- **設定應該寫在模板裡**：`infra/README.md` 的「驗證與漂移偵測」要求模板寫出所有屬性，漂移偵測只比對模板有寫出的屬性；目前非同步呼叫的設定只存在於 Lambda 的預設值裡，讀模板的人看不到，也不受版控。
- **為什麼是現在**：#195 的期限、逾期收斂與認領（change `expire-and-claim-packages`，`backend-v3.1.0`）已經上線，重試與重複送達的事件都會在認領時結束，現在可以安全地明確寫出重試次數；#208 第 2 項也在等這裡決定打包服務的重試次數。

## Proposed Solution

1. **四支函式各加一個 `AWS::Lambda::EventInvokeConfig`**（`Qualifier: $LATEST`），使用者 2026-12-20 確認的值如下：

   | 函式 | 模板 | 誰以非同步方式呼叫它 | 處理對象的期限 | 重試次數 | 事件最長保留 |
   | --- | --- | --- | --- | --- | --- |
   | `PythonFunction`（擷取 worker） | `infra/photo-resources.yaml` | 任務服務派送擷取工作 | 任務 480 秒 | 2 | 480 秒 |
   | `PackagerFunction`（打包服務） | `infra/photo-resources.yaml` | 打包服務派送給自己 | 打包 180 秒 | 2 | 180 秒 |
   | `JobServiceFunction`（任務服務） | `infra/photo-resources.yaml` | 兩個 worker 寫回 `complete`／`fail` | 任務 480 秒 | 2 | 480 秒 |
   | `GoFunction`（AI 解析） | `infra/ai-parser.yaml` | AI 解析派送給自己 | 任務 480 秒 | 2 | 480 秒 |

   - 重試次數維持 2：重試與重複送達的事件都在認領時結束，代價小；認領被節流、讀 secret 暫時失敗、打包認領時 S3 出錯、任務服務寫回失敗這幾種情況，本來就靠 Lambda 重試補做。
   - 事件最長保留時間等於期限：事件排進佇列的時間不早於任務或打包的建立時間，所以事件在佇列裡待滿期限時，它處理的任務或打包一定已經逾期，提早丟掉不改變任何結果。
2. **不設定失敗時的轉送目的地**：被丟掉的事件對應的任務或打包都會在期限到時收斂成失敗，丟掉的數量看 Lambda 指標 `AsyncEventsDropped`。
3. **帳戶基礎模板**：`infra/account-bootstrap.yaml` 的正式與測試執行角色（`naver-cfn-exec-prod`、`naver-cfn-exec-test`），在管理函式的三個 statement 加上管理非同步呼叫設定的權限。這個 stack 不在 CD 裡，由帳戶擁有者以暫時啟用的 `naver-prod-deployer` 在本機部署，而且要先於模板的改動部署。
4. **合約測試**：固定四個設定的值，並讀 Python 原始碼裡的兩個期限常數，要求事件最長保留時間等於對應的期限；改了期限卻沒改模板時測試失敗。
5. **文件**：`PackagerFunction` 上「為什麼不設定 `EventInvokeConfig`」的註解，以及各文件裡「沒有設定、沿用預設 6 小時」的現況說明，改成實際的設定。
6. **分兩個 PR 上線**：第一個 PR 只改帳戶基礎模板與它的合約測試，合併後在本機部署；第二個 PR 改兩個模板、合約測試與文件，由 Backend CD 與 Backend Go CD 部署。

## Impact

- Affected specs: `infrastructure-environments`
- Affected code:
  - Modified:
    - infra/account-bootstrap.yaml
    - infra/photo-resources.yaml
    - infra/ai-parser.yaml
    - infra/contract/deletion.go
    - infra/contract/deletion_test.go
    - infra/contract/doc.go
    - infra/contract/shared/doc.go
    - infra/contract/aiparser/doc.go
    - infra/contract/account/account_bootstrap_test.go
    - infra/contract/shared/package_lifetime_test.go
    - infra/contract/shared/photo_resources_test.go
    - infra/contract/aiparser/ai_parser_test.go
    - infra/README.md
    - apps/backend/CLAUDE.md
    - apps/backend/src/jobs/api.py
    - apps/backend/src/jobs/service.py
    - apps/backend/src/packager/service.py
    - apps/backend/pyproject.toml
    - apps/backend/uv.lock
    - apps/backend-go/CLAUDE.md
    - apps/backend-go/VERSION
  - New:
    - infra/contract/python_constant.go
    - infra/contract/python_constant_test.go
    - infra/contract/event_age.go
    - infra/contract/event_age_test.go
    - infra/contract/shared/event_invoke_config_test.go
    - infra/contract/aiparser/event_invoke_config_test.go
  - Removed: none
