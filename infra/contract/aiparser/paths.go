package aiparser

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// AIParserTemplate 是 AI 解析器模板的路徑。
	AIParserTemplate = "infra/ai-parser.yaml"
	// PhotoStorageTemplate 是照片儲存模板 (照片服務與 AI 解析器共用的 S3 儲存桶) 的路徑，由平台發版線負責；
	// 這份模板匯入的儲存桶名稱由它匯出，一致性測試只讀它的輸出與儲存桶名稱，用來確認匯入的名稱有提供方。
	PhotoStorageTemplate = "infra/platform/photo-storage.yaml"
)
