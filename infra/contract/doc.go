// Package contract 提供「基礎設施一致性檢查」共用的輔助函式。
//
// 這個模組負責檢查 CloudFormation 模板與 GitHub Actions workflow 的結構是否符合約定，
// 例如刪除政策、條件與輸出、export 名稱、權限範圍、各 workflow 的觸發條件與權限分配。
// 它用 gopkg.in/yaml.v3 的 Node API 讀檔，所以 CloudFormation 的簡寫標籤
// (!Ref、!Sub、!If、!GetAtt、!ImportValue 等) 都會原樣保留，不會在解析時遺失。
//
// 檢查的寫法是「解析後的結構斷言」，不比對原始文字排版；所有檢查都只讀檔，不連線 AWS。
//
// 這個根套件只放共用的輔助函式 (載入模板、求值條件、取出屬性、載入 workflow 與參數檔)，
// 以及 shared 與 platform 子套件共用的檢查邏輯 (刪除政策分類表連 aiparser 也共用)：
//   - environment_view.go：模板套上某個環境的參數檔之後的檢視 (EnvironmentView)，含各種內建函式的化簡 (Render、Fn::Sub 等)。
//   - values.go 與 collect.go：化簡後的取值輔助，以及走訪節點收集文字、內建函式名稱與 Fn::If 條件名稱的函式。
//   - public_entry.go：公開入口偵測 (Function URL、Principal 為 * 的呼叫權限、ANY 路由與 $default 路由)。
//   - deletion.go：刪除政策分類表與檢查；photo-resources、photo-storage、API Gateway、AI 解析器、網站主機、憑證與網站部署權限模板共用同一張表，只在這裡維護。
//   - account_ids.go：模板與參數檔不可以寫死 12 位數帳號 ID 的偵測。
//   - retired_whats_new.go：已移除的 What's New 痕跡偵測。
//   - python_constant.go：以文字從 Python 原始碼讀出整數常數 (ReadPythonIntegerConstant 與讀真實檔案的 ReadRepoPythonIntegerConstant，不執行 Python，略過 docstring 等多行字串)；
//     shared 與 aiparser 用它讀 Python 後端的期限常數，和模板裡的數字對照。
//   - event_age.go：Lambda 非同步呼叫設定的事件最長保留時間要等於工作期限的比較 (CheckEventAgeMatchesLifetime)，shared 與 aiparser 共用。
//   - event_invoke_config.go：模板的非同步呼叫設定是否剛好符合預期 (CheckEventInvokeConfigs)，以及任務期限常數的檔案與名稱，shared 與 aiparser 共用。
//   - iam_action.go：判斷 IAM 動作會不會涵蓋某個服務 (ActionMatchesService，不分大小寫、認得萬用字元)，shared 與 aiparser 共用。
//
// 這些檢查邏輯都不依賴 testing：以回傳值、錯誤或問題清單提供，由各子套件的 helpers_test.go 接上 testing.T 讓測試失敗。
// 所以修改根套件的檢查邏輯會同時影響多個子套件，Backend CI、Backend Go CI、Platform CI 與 Infra CI 的觸發路徑都包含根套件的檔案，任何一條線都會跑到。
//
// 根套件自己的測試 (模板載入、條件求值與化簡、刪除政策分類表、公開入口偵測的自我檢查) 由四個 CI 執行：Infra CI 以 ./... 執行全部，Platform CI、Backend CI 與 Backend Go CI 的 go test 套件清單也含根套件 (.)，連同各自的子套件一起執行；所有子套件的檢查都建立在它上面。
// 真正的檢查依模板分成五個子套件，各自由對應的 CI 執行：
//   - shared：照片服務的 photo-resources 模板，由 Backend CI 的模板檢查 job 執行。
//   - platform：平台的 API Gateway 與照片儲存 (photo-storage) 模板，由 Platform CI 執行。
//   - aiparser：AI 解析器模板，由 Backend Go CI 執行。
//   - account：帳戶基礎模板，由 infra-ci.yml 執行。
//   - workflows：.github/workflows 底下的 workflow，由 infra-ci.yml 執行。
package contract
