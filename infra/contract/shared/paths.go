package shared

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// PhotoResourcesTemplate 是照片服務資源模板 (S3 儲存桶、Python Lambda 函式與其角色、日誌群組等) 的路徑。
	PhotoResourcesTemplate = "infra/photo-resources.yaml"
	// APIGatewayTemplate 是 API Gateway 模板 (HTTP API、路由、整合、呼叫權限與 stage) 的路徑。
	APIGatewayTemplate = "infra/api-gateway.yaml"
)
