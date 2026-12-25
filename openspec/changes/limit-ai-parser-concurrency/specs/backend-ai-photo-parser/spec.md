## ADDED Requirements

### Requirement: AI 解析函式限制同時執行的數量

測試與正式的 Go AI 解析函式 SHALL 各自最多同時執行 10 個，提交與背景解析合計。這個上限 SHALL 由 AI 解析模板設定，兩個環境的值相同，SHALL NOT 隨帳戶的 Lambda 並行上限改變。

名額用完時，新的提交 SHALL 收到 HTTP 503，SHALL NOT 建立任務或呼叫模型；其他 API 路由 SHALL NOT 受影響。

緊急關閉把正式函式的上限設為 0 之後，恢復 SHALL 把上限設回部署中模板的值，SHALL NOT 移除設定。

#### Scenario: 兩個環境都設定上限

- **WHEN** 以各環境的參數檔展開 AI 解析模板
- **THEN** Go 函式的保留並行數符合下表，而且沒有設定預先佈建並行數

##### Example: 各環境的值

| 參數檔 | 保留並行數 |
| --- | --- |
| `infra/params/test-ai-parser.json` | 10 |
| `infra/params/prod-ai-parser.json` | 10 |

#### Scenario: 部署後函式的上限

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change limit-ai-parser-concurrency 任務 2.1（正式）與 2.2（測試）。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 帳戶的 Lambda 並行上限是 1000
- **WHEN** 維運者在部署後讀取 Go 函式的保留並行數
- **THEN** 得到 10

#### Scenario: 名額用完時提交收到 503

<!-- 沒有自動化測試，名額用完是由 AWS 拒絕呼叫。證據：change 02-launch-ai-parser-in-production 任務 5.4 把上限設為 0 的演練，AI 提交回 503，Python 路由正常。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 正式 Go 函式已經同時執行 10 個
- **WHEN** 使用者再送出一次 AI 解析，另一位使用者送出一般擷取
- **THEN** AI 解析收到 HTTP 503，沒有建立任務；一般擷取正常受理

#### Scenario: 緊急關閉後恢復上限

<!-- 只能在真實環境驗證，沒有自動化測試。步驟見 infra/README.md「AI 費用的緊急關閉」；change limit-ai-parser-concurrency 任務 1.2 只檢查文件的步驟，沒有重新演練。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 維運者已把正式 Go 函式的保留並行數設為 0
- **WHEN** 維運者依文件的恢復步驟操作
- **THEN** 讀到的保留並行數是 10，AI 解析恢復受理
