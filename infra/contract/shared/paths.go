package shared

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// PhotoResourcesTemplate 是照片服務資源模板 (Python Lambda 函式與其角色、日誌群組等；S3 儲存桶在 infra/platform/photo-storage.yaml) 的路徑。
	PhotoResourcesTemplate = "infra/photo-resources.yaml"
	// PhotoStorageTemplate 是照片儲存模板 (照片服務與 AI 解析器共用的 S3 儲存桶) 的路徑，由平台發版線負責；
	// 這份模板匯入的儲存桶名稱由它匯出，一致性測試只讀它的輸出，用來確認匯入的名稱有提供方。
	PhotoStorageTemplate = "infra/platform/photo-storage.yaml"
)
