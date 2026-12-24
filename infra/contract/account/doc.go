// Package account 檢查帳戶基礎的 CloudFormation 模板 infra/account-bootstrap.yaml
// (部署角色、CloudFormation 執行角色與 ECR repository)、網站的部署權限模板 infra/web-account-bootstrap.yaml
// (網站的執行政策與發布角色)，以及 CloudFront 憑證模板 infra/web-certificate.yaml。這三份模板都只由本機部署。
//
// 這個套件由新的 infra-ci.yml 執行。檢查的重點是 IAM 的信任與權限範圍
// (信任關係、不可變的 sub、stack 名稱前綴、沒有 DeleteStack、不含 OIDC provider 資源)，
// 以及模板與參數檔不含 12 位數的 AWS 帳號 ID。
// 檢查的寫法是解析後的結構斷言，不比對原始文字排版，也不連線 AWS。
package account
