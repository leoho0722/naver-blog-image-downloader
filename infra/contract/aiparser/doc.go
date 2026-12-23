// Package aiparser 檢查 AI 解析器的 CloudFormation 模板 infra/ai-parser.yaml
// (Go 版 Lambda 函式、角色、日誌群組與呼叫任務服務的權限)。
//
// 這個套件由 Backend Go CI 執行，和 apps/backend-go 的 Go 常數檢查一起把關。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件、export 名稱、權限邊界、IAM 範圍等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 模板完全不碰照片儲存桶：沒有儲存桶資源、沒有儲存桶名稱的參數或匯入，角色也沒有任何 S3 權限，兩個參數檔也沒有儲存桶名稱。
// 這些由 TestAIParserTemplateHasNoBucket 斷言。
//
// 任務服務函式的 ARN 也不是參數：Go 只經任務服務存取任務，模板匯入照片服務資源模板 (infra/photo-resources.yaml) 匯出的 <環境>-JobServiceFunctionArn，
// 放進函式的環境變數 JOB_SERVICE_FUNCTION_NAME 與角色的呼叫權限 (Sid InvokeJobService)。
// 這個套件確認這個匯入有提供方 (為此只讀照片服務資源模板的輸出，不檢查它的其他內容)，並確認呼叫權限只涵蓋這一個函式。
//
// Go 函式的非同步呼叫設定 (GoEventInvokeConfig) 的事件最長保留時間要等於任務期限：event_invoke_config_test.go 以根套件的
// contract.ReadRepoPythonIntegerConstant 用文字讀 apps/backend/src/jobs/service.py 的 SUBMISSION_LIFETIME_SECONDS (不執行 Python)，
// 再以 contract.CheckEventAgeMatchesLifetime 比較；這是這個套件唯一讀 Python 原始碼的檢查。
//
// 刪除政策分類表與檢查在根套件 infra/contract，和 infra/contract/shared、infra/contract/platform 共用同一份；
// 這個套件的 helpers_test.go 其餘的輔助函式 (含多處理 Fn::ImportValue 的 Fn::Sub 化簡) 仍是自己的一份。
package aiparser
