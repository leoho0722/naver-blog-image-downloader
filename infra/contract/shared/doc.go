// Package shared 檢查「各環境共用」的 CloudFormation 模板 infra/photo-resources.yaml (照片服務的資源)。
//
// 這個套件由 Backend CI 的「模板檢查」job 執行 (在 cfn-lint 之後接著跑)，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、export 名稱、權限邊界、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// API Gateway 模板 (infra/platform/api-gateway.yaml) 的檢查在 infra/contract/platform，由 Platform CI 執行。
// 這個套件的 helpers_test.go 與 public_entry_test.go 有一段輔助函式 (載入模板與參數檔、化簡屬性、各種 require 檢查、公開入口偵測、刪除政策分類表) 和 infra/contract/platform 的相同，
// 修改其中一份時要一起看另一份；刪除政策分類表 (deletionClassification) 與 infra/contract/platform、infra/contract/aiparser 的三份必須逐字相同。
package shared
