// Package shared 檢查「各環境共用」的 CloudFormation 模板 infra/photo-resources.yaml (照片服務的資源)。
//
// 這個套件由 Backend CI 的「模板檢查」job 執行 (在 cfn-lint 之後接著跑)，作為部署前的關卡。
// 檢查的寫法是解析後的結構斷言 (刪除政策分類、條件與輸出、export 名稱、權限邊界、公開入口等)，
// 不比對原始文字排版，也不連線 AWS。
//
// 儲存桶原本也在這份模板，現在已搬到照片儲存模板 (infra/platform/photo-storage.yaml)；
// 這個套件只確認這份模板沒有儲存桶，函式與政策的儲存桶名稱都是匯入照片儲存模板匯出的 <環境>-PhotoBucketName，
// 也確認照片儲存模板真的以這個名稱匯出 (為此只讀它的輸出與儲存桶名稱，不檢查它的其他內容)。
// API Gateway 模板 (infra/platform/api-gateway.yaml) 與照片儲存模板的檢查在 infra/contract/platform，由 Platform CI 執行。
// 載入模板與參數檔、化簡屬性、公開入口偵測、刪除政策分類表與帳號 ID 偵測等不依賴 testing 的檢查邏輯，
// 和 infra/contract/platform 共用根套件 infra/contract 的同一份程式 (刪除政策分類表連 infra/contract/aiparser 也共用)，
// 這個套件的 helpers_test.go 只留接 testing.T 的薄包裝與這份模板專用的輔助函式 (例如 IAM 政策 statement 的整理，
// 以及先把 Fn::Sub 變數裡的 Fn::ImportValue 換成純文字再化簡，因為根套件的化簡只接受化簡成字串的 Fn::Sub 變數)。
//
// 不是只看模板的檢查有兩個，都會讀 Python 後端的原始碼，以根套件的 contract.ReadRepoPythonIntegerConstant 用文字取出期限常數 (單位是秒)，不執行 Python：
//   - package_lifetime_test.go：讀打包規則 (apps/backend/src/packager/service.py) 的 PACKAGE_LIFETIME_SECONDS (打包從建立起算的期限)，
//     對照兩個環境的打包服務函式 (PackagerFunction) 的 Timeout，要求期限至少比 Timeout 長 60 秒，
//     避免有人調高 Timeout 卻忘了調高期限，讓正常完成的打包被狀態查詢誤判成逾期。
//   - event_invoke_config_test.go：另外讀任務規則 (apps/backend/src/jobs/service.py) 的 SUBMISSION_LIFETIME_SECONDS (任務從建立起算的期限)，
//     要求三支函式的非同步呼叫設定 (AWS::Lambda::EventInvokeConfig) 的事件最長保留時間等於各自處理的工作的期限
//     (照片函式與任務服務函式是任務期限，打包服務函式是打包期限)，避免有人改了期限卻忘了改模板。
//
// 因為只以文字讀取，這兩個常數都必須獨立一行，寫成 <常數名稱> = <整數> (行首不縮排，不加型別註記與行尾註解)，docstring 等多行字串裡的同名行不算；
// 讀不到時測試會失敗，錯誤訊息會寫明檔案、常數與改法。
package shared
