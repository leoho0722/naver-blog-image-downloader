package platform

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// APIGatewayTemplate 是 API Gateway 模板 (HTTP API、路由、整合、呼叫權限與 stage) 的路徑。
	APIGatewayTemplate = "infra/platform/api-gateway.yaml"
	// PhotoStorageTemplate 是照片儲存模板 (照片服務使用的 S3 儲存桶) 的路徑，由平台發版線負責。
	PhotoStorageTemplate = "infra/platform/photo-storage.yaml"
	// WebHostingTemplate 是網站主機模板 (放網站檔案的 S3 儲存桶與 CloudFront distribution) 的路徑，由平台發版線負責。
	WebHostingTemplate = "infra/platform/web-hosting.yaml"
	// PhotoResourcesTemplate 是照片服務資源模板 (Python Lambda 函式與其角色、日誌群組等) 的路徑，
	// 屬於後端發版線，不在這個套件的檢查範圍；對照測試只讀它的輸出 (確認 API Gateway 匯入的任務服務與打包函式 ARN 有人 export，
	// 以及它和其他模板的 export 名稱不重複) 與它匯入的名稱 (確認 photo-storage 有匯出它匯入的儲存桶名稱)。
	PhotoResourcesTemplate = "infra/photo-resources.yaml"
	// AIParserTemplate 是 AI 解析器模板 (Go 函式、角色、日誌群組等) 的路徑，同樣不在這個套件的檢查範圍；
	// 對照測試只讀它的輸出 (用來分辨 API Gateway 匯入的名稱哪些是 Go 函式那一邊 export 的)
	// 與它匯入的名稱 (確認它不匯入 photo-storage 匯出的任何名稱)。
	AIParserTemplate = "infra/ai-parser.yaml"
)

// 以下是 Python 後端的路由檔，同樣以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置；
// 它們不屬於平台發版線，這個套件只讀檔案裡的 _ROUTES 路由對照表原始碼，不執行 Python。
const (
	// JobServiceRoutesFile 是任務服務的路由檔，裡面的 _ROUTES 是任務服務的路由對照表 (API Gateway 事件的 routeKey 對應到處理函式)；
	// route_tables_test.go 讀它，確認模板裡接到任務服務函式的每條路由，路由鍵都在這張對照表裡。
	JobServiceRoutesFile = "apps/backend/src/routes/jobs.py"
	// PackagerRoutesFile 是打包服務的路由檔，裡面的 _ROUTES 是打包服務的路由對照表 (API Gateway 事件的 routeKey 對應到處理函式)；
	// route_tables_test.go 讀它，確認模板裡接到打包服務函式的每條路由，路由鍵都在這張對照表裡。
	PackagerRoutesFile = "apps/backend/src/routes/packages.py"
)
