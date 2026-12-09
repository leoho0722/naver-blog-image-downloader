// Package platform 檢查「平台發版線」的 CloudFormation 模板：目前是 infra/platform/api-gateway.yaml (API Gateway：HTTP API、路由、整合、呼叫權限與 stage)
// 與 infra/platform/photo-storage.yaml (照片儲存：照片服務與 AI 解析器共用的 S3 儲存桶，photo_storage_test.go)。
//
// 這個套件由 Platform CI 執行，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、匯入名稱、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 照片服務模板 (infra/photo-resources.yaml) 的檢查在 infra/contract/shared，由 Backend CI 執行。
// 唯一的例外是 exports_test.go 的對照測試：它讀 photo-resources、photo-storage 與 AI 解析器 (infra/ai-parser.yaml) 三份模板的輸出，
// 確認 API Gateway 匯入的名稱都有人 export、三個提供方 export 的名稱不重複 (photo-storage 也在其中)，
// 以及 photo-storage 匯出的儲存桶名稱，就是 photo-resources 與 AI 解析器匯入的名稱 (兩個後端的 CI 不監聽 photo-storage 模板，由 Platform CI 把關)；
// Infra CI 以 ./... 執行全部測試，所以只改 photo-resources 的 PR 也會跑到它。
// 載入模板與參數檔、化簡屬性、公開入口偵測、刪除政策分類表與帳號 ID 偵測等不依賴 testing 的檢查邏輯，
// 和 infra/contract/shared 共用根套件 infra/contract 的同一份程式 (刪除政策分類表連 infra/contract/aiparser 也共用)，
// 這個套件的 helpers_test.go 只留接 testing.T 的薄包裝。
package platform
