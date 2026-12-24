package account

// 以下是模板檔案以 repo 根目錄起算的路徑，測試用 contract.RepoPath 組出實際的檔案位置。
const (
	// AccountBootstrapTemplate 是帳戶基礎模板的路徑。
	AccountBootstrapTemplate = "infra/account-bootstrap.yaml"
	// WebCertificateTemplate 是 CloudFront 憑證模板的路徑，部署在 us-east-1。
	WebCertificateTemplate = "infra/web-certificate.yaml"
	// WebAccountBootstrapTemplate 是網站部署權限模板 (網站的執行政策與發布角色) 的路徑。
	WebAccountBootstrapTemplate = "infra/web-account-bootstrap.yaml"
)
