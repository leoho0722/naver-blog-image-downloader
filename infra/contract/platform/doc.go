// Package platform 檢查「平台發版線」的 CloudFormation 模板：目前是 infra/platform/api-gateway.yaml (API Gateway：HTTP API、路由、整合、呼叫權限與 stage)、
// infra/platform/photo-storage.yaml (照片儲存：照片服務使用的 S3 儲存桶，photo_storage_test.go)
// 與 infra/platform/web-hosting.yaml (網站主機：放網站檔案的 S3 儲存桶與 CloudFront distribution，web_hosting_test.go)。
//
// 這個套件由 Platform CI、Backend CI 與 Backend Go CI 各自完整執行，作為各發版線部署前的關卡
// (跨發版線的檢查放在對應的 CI：只改 photo-resources 的 export 時 Backend CD 部署前就會跑到，只改 ai-parser 的 export 或 Go 的路徑時 Backend Go CD 部署前就會被擋下)。
//
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、匯入名稱、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 照片服務模板 (infra/photo-resources.yaml) 的檢查在 infra/contract/shared，由 Backend CI 執行。
// 有三個例外，測試會讀這個套件自己的模板以外的檔案。
//
// 第一個例外是 exports_test.go 的對照測試：它讀 photo-resources、photo-storage 與 AI 解析器 (infra/ai-parser.yaml) 三份模板的輸出，
// 確認 API Gateway 匯入的名稱都有人 export、三個提供方 export 的名稱不重複 (photo-storage 也在其中)，
// 以及 photo-storage 匯出的儲存桶名稱，就是 photo-resources 匯入的名稱，而 AI 解析器不匯入 photo-storage 的任何名稱 (兩個後端的 CI 不監聽 photo-storage 模板，由 Platform CI 把關)；
// Infra CI 以 ./... 執行全部測試，所以只改 photo-resources 的 PR 也會跑到它。
//
// 第二個例外是 route_tables_test.go 的對照測試：它讀 Python 後端兩支路由檔 (apps/backend/src/routes/jobs.py 與 packages.py) 原始碼裡的 _ROUTES 區塊，
// 一行一行讀 (不執行 Python，對照表的寫法改了就會失敗，要同步這個測試)，
// 確認 API Gateway 模板裡接到任務服務與打包服務函式的每條路由，路由鍵都在該服務的對照表裡 (對照表多出來的路由鍵不算問題：新增路由要先合併後端、再合併平台)。
// 兩個 CI 的觸發路徑都不改：Platform CI 不監聽 Python 後端，所以只改 Python 的 PR 由 Backend CI 的 apps/backend/tests/test_route_table_template.py 把關；
// Infra CI 以 ./... 執行全部測試，所以改 infra 底下其他檔案 (例如 photo-resources 模板) 的 PR 也會跑到它。
//
// 第三個例外是 go_handler_path_test.go：它以 go/parser 讀 Go 處理器原始碼 (apps/backend-go/http.go) 的常數 agentPhotoPath (不執行 Go)，
// api_gateway_test.go 用讀到的路徑組出 AI 路由的路由鍵與呼叫權限的路徑，所以 Go 的路徑與模板的 AI 路由對不上時，Platform CI 與 Backend Go CI 都會在各自的部署前失敗；
// 讀不到常數 (找不到、或值不是單一個字串字面值) 時，用到 AI 路由的測試失敗並說明怎麼改，不略過；和 AI 路由無關的測試照常執行。
//
// 載入模板與參數檔、化簡屬性、公開入口偵測、刪除政策分類表與帳號 ID 偵測等不依賴 testing 的檢查邏輯，
// 和 infra/contract/shared 共用根套件 infra/contract 的同一份程式 (刪除政策分類表連 infra/contract/aiparser 也共用)，
// 這個套件的 helpers_test.go 只留接 testing.T 的薄包裝。
package platform
