package platform

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// APIGatewayTemplate 是 API Gateway 模板 (HTTP API、路由、整合、呼叫權限與 stage) 的路徑。
	APIGatewayTemplate = "infra/platform/api-gateway.yaml"
	// PhotoStorageTemplate 是照片儲存模板 (照片服務與 AI 解析器共用的 S3 儲存桶) 的路徑，由平台發版線負責。
	PhotoStorageTemplate = "infra/platform/photo-storage.yaml"
	// PhotoResourcesTemplate 是照片服務資源模板 (Python Lambda 函式與其角色、日誌群組等) 的路徑，
	// 屬於後端發版線，不在這個套件的檢查範圍；對照測試只讀它的輸出 (確認 API Gateway 匯入的 Python 函式 ARN 有人 export)
	// 與它匯入的名稱 (確認 photo-storage 有匯出它匯入的儲存桶名稱)。
	PhotoResourcesTemplate = "infra/photo-resources.yaml"
	// AIParserTemplate 是 AI 解析器模板 (Go 函式、角色、日誌群組等) 的路徑，同樣不在這個套件的檢查範圍；
	// 對照測試只讀它的輸出 (用來分辨 API Gateway 匯入的名稱哪些是 Go 函式那一邊 export 的)
	// 與它匯入的名稱 (確認 photo-storage 有匯出它匯入的儲存桶名稱)。
	AIParserTemplate = "infra/ai-parser.yaml"
)
