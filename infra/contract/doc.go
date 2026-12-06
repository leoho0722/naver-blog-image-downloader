// Package contract 提供「基礎設施一致性檢查」共用的輔助函式。
//
// 這個模組負責檢查 CloudFormation 模板與 GitHub Actions workflow 的結構是否符合約定，
// 例如刪除政策、條件與輸出、export 名稱、權限範圍、各 workflow 的觸發條件與權限分配。
// 它用 gopkg.in/yaml.v3 的 Node API 讀檔，所以 CloudFormation 的簡寫標籤
// (!Ref、!Sub、!If、!GetAtt、!ImportValue 等) 都會原樣保留，不會在解析時遺失。
//
// 檢查的寫法是「解析後的結構斷言」，不比對原始文字排版；所有檢查都只讀檔，不連線 AWS。
//
// 這個根套件只放共用的輔助函式 (載入模板、求值條件、取出屬性、載入 workflow 與參數檔)。
// 根套件自己的測試 (模板載入、條件求值與化簡) 由 infra-ci.yml 執行，所有子套件的檢查都建立在它上面。
// 真正的檢查依模板分成五個子套件，各自由對應的 CI 執行：
//   - shared：照片服務的 photo-resources 模板，由 Backend CI 的模板檢查 job 執行。
//   - platform：平台的 API Gateway 模板，由 Platform CI 執行。
//   - aiparser：AI 解析器模板，由 Backend Go CI 執行。
//   - account：帳戶基礎模板，由 infra-ci.yml 執行。
//   - workflows：.github/workflows 底下的 workflow，由 infra-ci.yml 執行。
package contract
