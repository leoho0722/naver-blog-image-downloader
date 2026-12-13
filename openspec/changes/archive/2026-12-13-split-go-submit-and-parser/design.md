## Context

- `apps/backend-go` 是單一的 `package main`，16 個檔案（含測試）。`submit.go` 與 `parser.go` 各混了好幾層，測試檔 `submit_test.go`（2358 行）與 `parser_test.go`（2131 行）也一樣。
- `submit_test.go` 除了測試，還放了其他測試檔共用的替身與輔助函式。例如：
  - `loadAIPhotoJobFixtures`：讀取 `contracts/job/` 的共用案例，`contracts/job/README.md` 以檔名指向它。
  - `memoryJobStore`、`fakeDispatcher`、`fixedClock`：`worker_claim_test.go`、`job_state_test.go` 等也會用到。
- 檢查：Backend Go CI 在 `apps/backend-go` 執行三項，版號改變時 Backend Go CD 部署到正式環境：
  - `gofmt -l .`（PR 上不符時會自動修正）
  - `go vet ./...`
  - `go test -race -count=1 ./...`
- 其他地方以檔名引用這兩個檔案：
  - `apps/backend-go/infra_contract_test.go` 的註解說「Go 程式 (parser.go) 都是以字面值讀取」`ANTHROPIC_MODEL` 與 `IMAGE_HOSTS`。讀取它們的 `newProductionPhotoParser` 留在 `parser.go`，所以註解仍正確。
  - `infra/contract/workflows/backend_go_cd_test.go` 用 `apps/backend-go/parser.go` 當路徑樣本，`parser.go` 仍存在。
  - `openspec/specs/` 裡的 `@trace` 是過去 change 的歷史紀錄，不改。
  - `.archify/` 的架構圖見 Non-Goals。
- Python 後端的層次：
  - 路由層（`routes/`，入口）
  - 任務服務（`jobs/`）
  - 擷取（`extraction/`）
  - 儲存（`storage/`）
  - 另有共用的紀錄工具 `helper.py`
- 相關的既有決策：
  - `02-split-python-backend-by-responsibility` 的 Non-Goals「不改 Go 的程式（#62）……」是那個 change 的範圍限制，這個 change 就是 #62。
  - 同一個 change 的決策「版號：Python patch，Go 不升版」只適用於那次只改註解與測試路徑的情況；這次搬動了 Go 的原始碼，照專案規範 bump Go patch。

## Goals / Non-Goals

**Goals:**

- 每個 Go 檔案只負責一層，從檔名就能找到要改的程式。
- 測試檔的名稱對應到它測試的檔案，不再有以已不存在的檔案命名的測試檔。
- README 用和 Python 相同的層次名稱說明每個檔案。

**Non-Goals:**

- 不改任何行為、訊息、紀錄欄位與測試斷言，也不重新命名宣告。
- 不新增套件，不改用 `internal/`。
- 不拆 `worker.go`、`job_store.go`、`candidates.go`、`observability.go`、`secret.go`、`main.go`。
- 不重畫 `.archify/` 的架構圖（另開 issue，理由見 proposal）。

## Decisions

### 只搬移原文，以宣告為單位

每個頂層宣告連同它自己的註解原封不動地搬到新檔，只調整每個檔案的 import：

- 頂層宣告包括函式、方法、型別，以及 `const`、`var` 區塊中的每一項。
- 搬移以腳本或編輯器剪下貼上完成，不重新打字。

`const`、`var` 區塊裡的項目要分到不同檔案時，區塊拆開，每一項仍帶著自己的註解。區塊上方的分組註解（例如「提交入口直接回給呼叫端的固定說明文字」）跟著留在每個拆出來的區塊上方，不改字。這個專案每個識別字都有自己的註解，所以拆開區塊不會讓任何項目失去說明。

考慮過的做法：拆檔時順便整理命名或註解。不採用：搬移與修改混在一起，審閱時無法確認行為沒變。

### submit.go 的三個去處

| 新檔案 | 層次 | 放什麼 |
| --- | --- | --- |
| `http.go` | 入口 | 解讀 HTTP API v2 事件、驗證請求、組回應的宣告，例如：<br>• 方法：`Submitter.Handle`、`reject`、`busy`、`logRejected`<br>• 解讀與驗證：`parseSubmissionRequest`、`submissionRequest`、`submissionInput`、`uniqueHeaderValue`、`requestPathWithoutStage`、`normalizeUUID`、`NormalizeBlogURL`、`articleURLError`、`submissionRejectionMessage`<br>• 回應：`apiResponse`、`jsonResponse`、`errorResponse`、`acceptedResponse`、`serviceBusyResponse`、`failedJobResponse`、`failedJobMessage`<br>• 錯誤細節：`httpStatusError`、`errorDetailAttrs`、`invokedFunctionARN`<br>• 常數與變數：`agentPhotoPath`、`maxRequestBodyBytes`、三個驗證用的正規表示式、「提交入口直接回給呼叫端的固定說明文字」一組、`logEventSubmitRejected` 與全部的 `submitReason*` |
| `submission.go` | 任務 | 提交規則：<br>• 型別與建構：`Submitter`、`SubmitterOption`、`WithSubmitterLogger`、`NewSubmitter`、`ParserReadiness`、`isNilDependency`<br>• 流程：`submit`、`handleReplay`、`replayResponse`、`dispatchJob`、`confirmDispatch`、`persistDispatchFailure`、`logDispatchFailure`、`hasAcceptance`<br>• 常數：`maxConditionalWrites`、`defaultJobLifetime`、「寫進任務結果、會顯示給使用者的固定說明文字」一組 |
| `dispatch.go` | 任務 | 派送背景事件：<br>• 型別：`WorkerEvent`、`BackgroundDispatcher`、`DispatchFailureKind` 與它的常數、`DispatchFailure` 與它的方法、`lambdaInvokeAPI`、`LambdaDispatcher`、`NewLambdaDispatcher`、`Dispatch`<br>• 錯誤分類：`definiteRejectionErrorCodes`、`retryableLambdaErrorCodes`、`isDefiniteRejectionStatus`、`isRetryableLambdaErrorCode`、`isExplicitLambdaRejection`<br>• 常數：`workerTypeAgentPhoto`、`logEventDispatchFailure`、`dispatchKindRejected`、`dispatchKindOutcomeUnknown` |

`ErrParserUnavailable` 只有 `worker.go` 與 `main.go` 使用，搬到 `worker.go`。表中沒列到的宣告，依「只被哪個新檔使用就放哪裡」決定（使用者以非測試程式計算）；被兩個以上新檔使用、或只被其他檔案使用的，放 `submission.go`。

### parser.go 的四個去處

| 檔案 | 層次 | 放什麼 |
| --- | --- | --- |
| `article.go` | 擷取 | 讀文章頁：`fetchedDocument`、`articleCandidates`、`readArticleCandidates`、`candidatesFromPage`、`candidatesFromDocument`、`hasReadableArticleBody`、`mobileArticleURL`、`fetchDocument`、`parseHTMLDocument`、`findMatchingMainFrame`、`postIdentity`、`articleIdentityFromString`、`articleIdentityFromURL`、`samePostURL` |
| `selection.go` | 擷取 | 請模型挑選與備援規則：`selectionSystemPrompt`、`selectPhotos`、`useEditorRule`、`candidatesByID`、`selectionRequest`、`selectionOutputSchema`、`modelPhotoSelection`、`decodePhotoSelection`、`selectionResponseText`、`stringSlicesEqual` |
| `verify.go` | 擷取 | 驗證照片：`imageDimensions`、`verifyPhotos`、`verifyPhoto`、`fetchImageDimensions`、`supportedImageFormat`、`pixelArea`、`w3840Candidate`、`sameImageVariant` |
| `parser.go` | 擷取 | 設定與整體流程：<br>• 設定與建構：`NaverPhotoParser`、`parserSettings`、各個建構函式與 `validatePhotoParserSettings`、`parserSetupError` 與設定錯誤的分類<br>• 整體流程：`Parse`、`parse`、`parseContext`、`emptyPhotoResult`<br>• 連到 Anthropic 的元件：`messageCreator`、`messageCreateFunc`、`newAnthropicMessages`<br>• 兩個以上檔案共用的連線限制與工具：`newRestrictedHTTPClient`、`fetchBoundedResponse`、`validateRawURL`、`validateFetchURL`、`newOutboundTransport`、`isPublicAddress` 等 |

表中沒列到的宣告，例如：

- 常數 `articleHTMLMaxBytes`、`imageHeaderMaxBytes`、`selectionMaxTokens`。
- 錯誤 `errArticleRead`、`errNoVerifiedPhotos`。
- HTML 工具 `hasClass`、`attributeValue`。

這些依「只被哪個拆出的新檔使用就放哪裡」決定，使用者只計算 `article.go`、`selection.go`、`verify.go`、`parser.go` 中的非測試程式；`candidates.go`、`worker.go` 等其他檔案的使用不影響去處。被兩個以上檔案使用的留在 `parser.go`。

考慮過的做法：把共用的連線工具另外拆成 `outbound.go`。不採用：#62 列出的檔案只有三個新檔，建立連線也屬於解析器的設定；之後若 `parser.go` 仍太大再另外處理。

### 測試檔跟著拆，共用的放 helpers_test.go

- `submit_test.go` 拆成 `http_test.go`、`submission_test.go`、`dispatch_test.go`。
- `parser_test.go` 拆出 `article_test.go`、`selection_test.go`、`verify_test.go`，其餘留在 `parser_test.go`。

每個 `Test*` 函式放到它的受測宣告所在檔案對應的測試檔；受測的宣告依測試名稱與它的註解判斷。一個測試同時涵蓋多層時（例如經 `Handle` 走完整個重送流程），以它名稱與註解描述的規則為準：描述重送、確認派送等提交規則的放 `submission_test.go`，描述請求驗證與回應的放 `http_test.go`。

替身、案例讀取與輔助函式：

- 只被一個測試檔使用的，跟著那個測試檔。
- 被兩個以上測試檔使用的（包含既有的 `worker_claim_test.go`、`job_state_test.go`、`observability_test.go` 等），放新的 `helpers_test.go`。

`submit_test.go` 拆完後刪除。

封存前補充（2026-12-13，依 verify 與 review 的建議）：實作時有兩種情況，上面的規則沒有寫到，記下當時的做法：

- **受測宣告不在這次拆檔範圍內的測試，跟著原本的測試內容走**：`TestS3JobStoreRequiresExplicitBucketName`、`TestS3JobStoreUsesNativeCreateAndUpdateConditions`（受測的是 `job_store.go`）放在 `submission_test.go`，`TestLambdaHandlerDirectErrorsUsePlainLanguage`（受測的是 `main.go`）放在 `http_test.go`。它們原本都在 `submit_test.go`，這次沒有另建 `job_store_test.go` 或 `main_test.go`。搬到名稱對應的測試檔追蹤在 #135。
- **只被範圍外既有測試檔使用的替身與常數，也放 `helpers_test.go`**：例如 `wantParserUnavailableMessage` 只有 `worker_claim_test.go` 用，`wantResultTooLargeMessage` 只有 `job_state_test.go` 用。那兩個測試檔不在這次範圍內，所以不搬進去。

考慮過的做法：只拆原始碼，測試檔不動。不採用：`submit_test.go` 會以一個已不存在的檔案命名，讀者找不到對應的程式，正是這次要解決的問題。

### README 用和 Python 相同的層次名稱

`apps/backend-go/README.md` 新增一段「程式的分層」，以表格列出每個非測試的 `.go` 檔案、所屬的層次與一句說明：

| 層次 | 檔案 |
| --- | --- |
| 入口 | `main.go`（Lambda 入口，依事件種類交給提交入口或背景 worker）、`http.go` |
| 任務 | `submission.go`、`dispatch.go` |
| 擷取 | `worker.go`、`parser.go`、`article.go`、`selection.go`、`verify.go`、`candidates.go`、`secret.go` |
| 儲存 | `job_store.go` |
| 共用：紀錄 | `observability.go` |

表格後說明兩點：

- 對應 Python 的層次：路由層對應入口、`jobs/` 對應任務、`extraction/` 對應擷取、`storage/` 對應儲存、`helper.py` 對應共用的紀錄。
- `worker.go` 也包含背景 worker 寫回結果時的任務狀態轉換（逾期、解析器無法使用），這次沒有搬到任務層。

README 其他段落目前沒有以檔名提到 `submit.go`、`parser.go` 或兩個測試檔，所以不改。

### Go 版號 bump patch

外部行為不變，照專案規範屬於 patch：`apps/backend-go/VERSION` 從 1.0.5 改成 1.0.6。合併後 Backend Go CD 會以新映像更新正式的 Go 函式。

## Implementation Contract

**行為不變**：這個 change 不改任何 capability 層級的可觀察行為。API 回應、錯誤訊息、結構化紀錄、任務文件與解析結果都和 1.0.5 相同。

**搬移前後的對照（驗收時執行）**：

- **宣告原文一致**：以 Go 標準函式庫的 `go/parser` 寫一個一次性的比對腳本（放在 scratchpad，不進 repo），列出每個頂層宣告的原文（含它自己的註解）：
  - 搬移前取 main 上的 `submit.go`、`parser.go`、`worker.go`、`submit_test.go`、`parser_test.go`。
  - 搬移後取所有新檔與 `parser.go`、`parser_test.go`、`worker.go`。
  - 兩邊都納入整份 `worker.go`，原本就在 `worker.go` 的宣告才不會被當成新增。
  - 頂層宣告包括函式、方法、型別，以及 `const`、`var` 區塊中的每一項。
  - 兩邊排序後比對，必須完全相同。`ErrParserUnavailable` 從 `submit.go` 搬到 `worker.go` 只改變檔案位置，兩邊各出現一次，排序後的集合沒有差異。
  - （依 PR #129 的 LKAIKit 審查更正：原本搬移前的清單漏列 `worker.go`；實際執行的比對見 tasks 1.1 與 3.2，兩邊都已納入。）
  - import 區塊與分組註解不在比對範圍。
- **測試名稱一致**：在 `apps/backend-go` 執行 `go test -list '.*' .`，搬移前後的輸出排序後完全相同。
- **CI 檢查**：`gofmt -l .` 沒有輸出，`go vet ./...` 與 `go test -race -count=1 ./...` 通過。
- **檔案**：`apps/backend-go` 不再有 `submit.go` 與 `submit_test.go`。`git grep -n "submit\.go\|submit_test\.go"` 只出現在以下位置：
  - `openspec/changes/archive/`
  - `openspec/specs/`（歷史 `@trace`）
  - `.archify/`
  - 這個 change 自己的檔案

**Failure modes**：

- 比對腳本出現差異 → 找出被改到的宣告，還原成原文。
- `go test -list` 少了或多了測試 → 檢查拆分時是否漏搬或重複。
- import 沒用到或缺少 → `go vet` 與編譯會失敗，逐檔修正 import。

**Scope**：

- 範圍內：
  - `apps/backend-go` 的拆檔、README、VERSION。
  - `contracts/job/README.md` 中指向 `submit_test.go` 的說明。
- 範圍外：
  - 其他 Go 檔案的內容（`worker.go` 只多一個搬進來的 `ErrParserUnavailable`）。
  - Python、Web、infra 模板。
  - `.archify/` 架構圖。
  - `openspec/specs/` 的 `@trace`。

## Risks / Trade-offs

- [拆分時不小心改到內容] → 以宣告原文比對與測試名稱比對兩道檢查，任何差異都必須還原。
- [差異很大，審閱困難] → PR 說明附上比對腳本的結果與 `go test -list` 的比對；審閱時用 `git diff --color-moved` 看搬移。
- [宣告放錯層] → 以 design 的表格與規則為準；只影響閱讀，不影響行為，之後可以再搬。
- [和其他 Go 的 change 衝突] → 拆檔會改到幾乎所有的 Go 原始碼位置，其他 Go 的 change 應在這個 change 合併後再開始，或在合併後 rebase。

## Migration Plan

1. 合併後 Backend Go CD 以 1.0.6 的映像更新正式的 Go 函式。
2. 部署後以一次不需要 AI 解析的請求做煙霧測試，確認提交入口仍正常回應：缺少 `Idempotency-Key` 的請求回 400，訊息是 `requestFormatMessage`。
3. 回復：還原這次的合併並再 bump 一次 Go patch。

## Open Questions

（無）
