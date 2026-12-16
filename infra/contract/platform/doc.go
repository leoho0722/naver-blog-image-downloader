// Package platform 檢查「平台發版線」的 CloudFormation 模板：目前是 infra/platform/api-gateway.yaml (API Gateway：HTTP API、路由、整合、呼叫權限與 stage)
// 與 infra/platform/photo-storage.yaml (照片儲存：照片服務與 AI 解析器共用的 S3 儲存桶，photo_storage_test.go)。
//
// 這個套件由 Platform CI 執行，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、匯入名稱、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 照片服務模板 (infra/photo-resources.yaml) 的檢查在 infra/contract/shared，由 Backend CI 執行。
// 有兩個例外，測試會讀這個套件自己的模板以外的檔案。
//
// 第一個例外是 exports_test.go 的對照測試：它讀 photo-resources、photo-storage 與 AI 解析器 (infra/ai-parser.yaml) 三份模板的輸出，
// 確認 API Gateway 匯入的名稱都有人 export、三個提供方 export 的名稱不重複 (photo-storage 也在其中)，
// 以及 photo-storage 匯出的儲存桶名稱，就是 photo-resources 與 AI 解析器匯入的名稱 (兩個後端的 CI 不監聽 photo-storage 模板，由 Platform CI 把關)；
// Infra CI 以 ./... 執行全部測試，所以只改 photo-resources 的 PR 也會跑到它。
//
// 第二個例外是 route_tables_test.go 的對照測試：它讀 Python 後端兩支路由檔 (apps/backend/src/routes/jobs.py 與 packages.py) 原始碼裡的 _ROUTES 區塊，
// 一行一行讀 (不執行 Python，對照表的寫法改了就會失敗，要同步這個測試)，
// 確認 API Gateway 模板裡接到任務服務與打包服務函式的每條路由，路由鍵都在該服務的對照表裡 (對照表多出來的路由鍵不算問題：新增路由要先合併後端、再合併平台)。
// 兩個 CI 的觸發路徑都不改：Platform CI 不監聽 Python 後端，所以只改 Python 的 PR 由 Backend CI 的 apps/backend/tests/test_route_table_template.py 把關；
// Infra CI 以 ./... 執行全部測試，所以改 infra 底下其他檔案 (例如 photo-resources 模板) 的 PR 也會跑到它。
//
// 載入模板與參數檔、化簡屬性、公開入口偵測、刪除政策分類表與帳號 ID 偵測等不依賴 testing 的檢查邏輯，
// 和 infra/contract/shared 共用根套件 infra/contract 的同一份程式 (刪除政策分類表連 infra/contract/aiparser 也共用)，
// 這個套件的 helpers_test.go 只留接 testing.T 的薄包裝。
package platform
