// Package aiparser 檢查 AI 解析器的 CloudFormation 模板 infra/ai-parser.yaml
// (Go 版 Lambda 函式、角色、日誌群組與對 bucket 的存取範圍)。
//
// 這個套件由 Backend Go CI 執行，和 apps/backend-go 的 Go 常數檢查一起把關。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件、export 名稱、權限邊界、IAM 範圍等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 儲存桶名稱不是參數：這份模板匯入照片儲存模板 (infra/platform/photo-storage.yaml) 匯出的 <環境>-PhotoBucketName，
// 這個套件確認匯入的名稱有提供方 (為此只讀照片儲存模板的輸出與儲存桶名稱，不檢查它的其他內容)，兩個參數檔也沒有儲存桶名稱。
//
// 刪除政策分類表與檢查在根套件 infra/contract，和 infra/contract/shared、infra/contract/platform 共用同一份；
// 這個套件的 helpers_test.go 其餘的輔助函式 (含多處理 Fn::ImportValue 的 Fn::Sub 化簡) 仍是自己的一份。
package aiparser
