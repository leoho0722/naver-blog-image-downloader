// Package shared 檢查「各環境共用」的兩份 CloudFormation 模板：
// infra/photo-resources.yaml (照片服務的資源) 與 infra/api-gateway.yaml (API Gateway)。
//
// 這個套件由 Backend CI 的「模板檢查」job 執行 (在 cfn-lint 之後接著跑)，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、export 名稱、權限邊界、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
package shared
