package shared

// PhotoResourcesTemplate 是照片服務資源模板 (Python Lambda 函式與其角色、日誌群組等；S3 儲存桶已搬到 infra/platform/photo-storage.yaml) 以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const PhotoResourcesTemplate = "infra/photo-resources.yaml"
