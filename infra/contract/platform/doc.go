// Package platform 檢查「平台發版線」的 CloudFormation 模板：目前是 infra/platform/api-gateway.yaml (API Gateway：HTTP API、路由、整合、呼叫權限與 stage)。
//
// 這個套件由 Platform CI 執行，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、匯入名稱、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 照片服務模板 (infra/photo-resources.yaml) 的檢查在 infra/contract/shared，由 Backend CI 執行。
// 唯一的例外是 exports_test.go 的對照測試：它只讀 photo-resources 與 AI 解析器 (infra/ai-parser.yaml) 模板的輸出，
// 確認 API Gateway 匯入的名稱都有人 export；Infra CI 以 ./... 執行全部測試，所以只改 photo-resources 的 PR 也會跑到它。
// 這個套件的 helpers_test.go 與 public_entry_test.go 有一段輔助函式 (載入模板與參數檔、化簡屬性、各種 require 檢查、公開入口偵測、刪除政策分類表) 和 infra/contract/shared 的相同，
// 修改其中一份時要一起看另一份；刪除政策分類表 (deletionClassification) 與 infra/contract/shared、infra/contract/aiparser 的三份必須逐字相同。
package platform
