// Package workflows 檢查 .github/workflows 底下的 GitHub Actions workflow 檔案。
//
// 這個套件由新的 infra-ci.yml 執行。檢查的重點是各 workflow 的觸發條件、來源條件、
// 權限分配、needs、environment、concurrency、映像標籤格式，
// 以及部署時只傳入參數檔與映像參數。
// 檢查的寫法是解析後的結構斷言，不比對原始文字排版，也不連線 GitHub 或 AWS。
package workflows
