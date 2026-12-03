## 1. 前置與查證

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的 repo 相對路徑；共同參考為根目錄 `CLAUDE.md`、本變更的設計與規格。實作者依清單修改原始碼、模板、參數檔、workflow 或測試檔，並回報修改摘要、實際自檢與阻礙；各任務中的「Luna」指當次交辦的實作者：2026-12-02 起改由 Claude 實作 subagent 擔任，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`。主對話執行建置、測試、`cfn-lint`、`actionlint`、AWS 與 GitHub 操作、部署及 Spectra 狀態更新；凡會修改 AWS 資源、GitHub 設定或刪除資料的步驟，執行前先向使用者說明並取得同意。`naver-prod-deployer` 自 2026-12-03 起平時停用：需要它的步驟（5.1 的確認、5.2～5.4 與 6.1 的驗收）前，由使用者以本機具名 profile `naver-root`（root 金鑰所在，`default` 沒有金鑰）暫時啟用，用完立即停用，程序見 `infra/README.md`「本機操作身分」。Anthropic 金鑰只由使用者輸入，主對話與實作者都不經手。repo 為公開，任何紀錄（含本檔的驗收紀錄）都不得寫入帳號 ID、含帳號 ID 的 ARN 或 URI。workflow 沿用 01 的慣例：workflow 層級權限 `{}`，執行第三方安裝或建置的 job 不帶寫入或 OIDC 權限，checkout 設 `persist-credentials: false`；一致性檢查寫成解析後的結構斷言。

依 design「與 01 並行開發」分兩階段：第一階段（1.1、1.2、4.1、4.2、5.1、5.5）與 01 並行，只改 01 不改的檔案；第二階段從 1.3 開始，要等 01 合併並封存。所有工作都在 worktree `.spectra/worktrees/02-launch-ai-parser-in-production` 進行。`spectra` 以主工作目錄為專案根目錄（在 worktree 中執行也一樣，2026-12-02 實測）：本變更的目錄平常放在 worktree 並 commit 在本變更的分支；需要 Spectra 指令（`task start`、`task done`、`analyze`、`validate`、`/spectra-ingest`）時，才把 `openspec/changes/02-launch-ai-parser-in-production` 暫時移到主工作目錄，執行完立刻移回 worktree 再 commit；主工作目錄的 commit 不得包含它。2026-12-03 使用者決定：01 已合併、不再需要並行，2.2、2.3、3.1 完成並 commit 後移除 worktree，主工作目錄切到本變更的分支，之後的工作與 Spectra 指令都在主工作目錄進行，不再搬移本變更的目錄。

- [x] 1.1 主對話依「與 01 並行開發」開分支與 worktree。先 `git fetch origin main`，以 `git worktree add -b features/launch-ai-parser-in-production .spectra/worktrees/02-launch-ai-parser-in-production origin/main` 從最新的 `main` 建立 worktree；在主工作目錄以 `spectra unpark 02-launch-ai-parser-in-production` 解除暫存，再把 `openspec/changes/02-launch-ai-parser-in-production` 移進 worktree，commit 為該分支的第一個 commit。完成後：`git worktree list` 列出該 worktree 與分支；分支的第一個 commit 只含本變更的文件；主工作目錄沒有本變更的檔案。
- [x] 1.2 [after: 1.1] 主對話查證兩件事並寫回 design：(b) 讀 `apps/backend-go/parser.go` 列出送給模型的內容，記錄在「隱私政策揭露 Anthropic 的處理」作為 4.2 的依據；(c) 依 GitHub 文件確認 `workflow_run` 觸發時 `uses: ./.github/workflows/…` 的解析來源，以及被呼叫 workflow 內宣告 `environment` 的 job 能讀取該 environment 的 secret，寫回「先抽出 CD 的共用部分」。結論與現有做法不同時，先以 `/spectra-ingest` 改寫再繼續。完成後：design 的兩節各記錄查證結論與出處。
- [x] 1.3 [after: 1.1] 主對話在 01 合併並封存後，依「與 01 並行開發」開始第二階段。`git fetch --tags origin`，確認 `openspec/changes/archive/` 下有 01、`openspec/specs/infrastructure-environments/spec.md` 存在、`infra/ai-parser.yaml` 與 `infra/contract` 在 `main`、`backend-v1.6.1` 與 `web-v1.7.1` 的 tag 與 Release 存在；在 worktree 中 `git rebase origin/main`，`apps/web/package.json` 的版號衝突取 `1.8.0`，其他衝突時停下回報。完成後：分支位於最新的 `main` 之上；Web CI 的單元測試與建置在 worktree 中通過；上述檢查結果寫進驗收紀錄。

## 2. 模板與參數檔

- [x] 2.2 [after: 1.3] 落實「拿掉 AI 路由的開關」「正式 API 加入 AI 路由並只對 AI 路由節流」與「正式 API 的 CORS 加上 Idempotency-Key」，涵蓋 Production AI extraction runs on dedicated production resources 與 The AI route answers cross-origin requests in production 的模板與參數檔部分、Test API submits AI photo extraction asynchronously（本變更更名為 API submits AI photo extraction asynchronously）的正式路由部分，以及 `infrastructure-environments` 修改後的 Environments are defined by shared templates。Luna 可新增 `infra/params/prod-ai-parser.json`，可修改 `infra/photo-resources.yaml`、`infra/api-gateway.yaml`、四個共用參數檔（`infra/params/test-photo-resources.json`、`prod-photo-resources.json`、`test-api-gateway.json`、`prod-api-gateway.json`）、`infra/README.md` 中提到 `EnableAiParser` 的段落、`apps/backend/pyproject.toml`、`apps/backend-go/infra_contract_test.go` 與 `infra/contract` 的 `shared`、`aiparser` 子套件。完成後：兩份共用模板與四個共用參數檔沒有 `EnableAiParser` 參數與 `AiParserEnabled` 條件；AI 路由、整合與呼叫權限沒有條件，以 `Fn::ImportValue: !Sub "${Environment}-GoFunctionArn"` 連到 Go 函式；stage 的 `DependsOn` 含 `PhotosRoute` 與 AI 路由；Python 一律有 `AI_IMAGE_HOSTS`；只在正式（以功能命名的條件）以 stage 的 `RouteSettings` 對 `POST /api/photos/agent` 設定每秒 2 個請求、突發 5 個（值寫在模板），測試維持整個 stage 節流，stage 預設節流與其他路由不變；正式 CORS 的允許標頭為 `content-type` 與 `idempotency-key`，允許來源與方法不變；模板沒有 `OPTIONS` 路由；`prod-ai-parser.json` 只含 `Environment: prod` 等公開參數，`TestAIParserParameterFile` 改為接受它；後端版號 `1.7.0`；以測試參數檔求值時，兩份共用模板的資源與屬性和目前的測試 stack 相同。`infra/contract` 檢查：沒有 `EnableAiParser`／`AiParserEnabled`、AI 路由在兩個環境存在且 stage 依賴它、正式 CORS 的允許標頭含 `idempotency-key` 且來源與方法不變、沒有 `OPTIONS` 路由、AI 路由的 `RouteSettings` 只在正式存在、stage 其他節流不變、Python 一律有 `AI_IMAGE_HOSTS`、參數檔不含帳號 ID。測試涵蓋規格情境「Throttle only the AI route」「Answer the AI preflight in production」「Keep the Python routes' CORS origin and methods」「Keep Go resources out of the shared templates」的模板部分與「Keep the API key out of the production function configuration」。主對話執行 `cfn-lint`、`infra/contract` 與 `apps/backend-go` 的 `go test -race ./...`，並以 `naver-test-deployer` 對 `test-photo-resources` 與 `test-api-gateway` 建立預覽用 change set（受保護參數沿用前值），確認沒有任何變更後刪除。
- [x] 2.3 [after: 1.3] 落實「帳戶基礎 stack 的正式 Go 範圍」。Luna 可修改 `infra/account-bootstrap.yaml`、`infra/params/naver-account-bootstrap.json` 與 `infra/contract/account` 的測試。完成後：新增正式 Go 的 ECR repository（新建、`RetainExceptOnCreate`、標籤不可變、生命週期保留最近 10 個發版映像、名稱寫在參數檔、輸出 URI）；正式執行角色可管理 `prod-ai-parser-*` 開頭的 Lambda 函式、IAM 角色與 `/aws/lambda/prod-ai-parser-*` 日誌群組，並可把這些角色交給 Lambda；正式部署角色可推送該 repository；既有 Python 資源仍逐一列名。`infra/contract/account` 檢查上述範圍與刪除政策。主對話執行 `cfn-lint` 與 `infra/contract` 的 `go test -race ./...`。 加入正式 Go 後，模板仍須小於直接送出的上限 51,200 位元組（目前約 48,135，`TestTemplateFitsInlineTemplateLimit` 守住）；超過時以精簡 YAML 註解處理，不另建 S3 bucket。部署角色已有 01 補上的 `cloudformation:GetTemplateSummary`，`naver-test-boundary` 不需要改；正式 Go 的部署由正式部署角色經正式執行角色進行，01 的 `aws cloudformation deploy` 動作清單不需要再補。

## 3. 發布流程

- [x] 3.1 [after: 1.2, 1.3] 落實「先抽出 CD 的共用部分」。Luna 可新增 `.github/workflows/` 下的 reusable workflow，可修改 `.github/workflows/backend-cd.yml` 與 `infra/contract/workflows` 的測試。完成後：Backend CD 的 `build`、`deploy`、`release` 移到以 `workflow_call` 呼叫的 reusable workflow，輸入涵蓋 design 列出的項目；`backend-cd.yml` 只剩觸發條件、來源條件與呼叫，部署行為與 01 相同（版號已發布時失敗、參數檔、映像標籤、`retention-days: 1`、workflow 層級 concurrency）；`infra/contract/workflows` 改為檢查被呼叫的 workflow 與呼叫端的輸入，01 的 Backend CD 檢查全部仍成立。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。 抽出時保留 01 最終的全部保護，並以 `infra/contract/workflows` 的既有檢查證明仍然成立：build 與 deploy 都要求被部署 commit 的版號等於 `origin/main` 宣告的版號（deploy 在取得 AWS 憑證前重新 fetch main、不執行語言環境）；呼叫端 workflow 層級 concurrency 的 group 依來源條件決定，不合格的 run 以 `run_id` 各自成組；持有 OIDC 的 deploy job 只允許 docker `load`、`image inspect`、`tag`、`push`、`login`；`release` 保留 checkout 憑證以推送 tag。reusable workflow 的輸入另含版號檔的讀取方式（Python：`apps/backend/pyproject.toml` 的 `[project].version`；Go：`apps/backend-go/VERSION` 純文字），以及環境變數 `AWS_REGION` 的傳遞方式（依 1.2 的查證以輸入傳入，或實測確認 `vars` 可用）。
- [x] 3.2 [after: 2.3, 3.1] 落實「Go 的獨立版號與 Backend Go CD」與「AI 費用的緊急關閉」的文件部分，涵蓋 Go releases deploy production through their own workflow。Luna 可新增 `apps/backend-go/VERSION`（`1.0.0`）與 `.github/workflows/backend-go-cd.yml`，可修改 `CLAUDE.md`（版號表加入 backend-go：`apps/backend-go/VERSION`、`backend-go-v<version>`、Skip（notice））、`apps/backend-go/README.md`、`infra/README.md` 與 `infra/contract/workflows` 的測試。完成後：Backend Go CD 以 `workflow_run` 接在 Backend Go CI 之後，帶 01 的來源條件，workflow 層級權限 `{}` 與獨立的 workflow 層級 concurrency，呼叫 3.1 的 reusable workflow：版號已發布時略過並輸出註明 AI 解析器模板或其正式參數檔是否變更的 notice；映像標籤 `<version>-<commit 前 12 碼>`；傳入 `infra/params/prod-ai-parser.json` 與 `GoImageUri` 並以 `--role-arn` 更新 `prod-ai-parser`；Release notes 路徑為 `apps/backend-go`、`infra/ai-parser.yaml` 與其正式參數檔。README 說明正式部署、Backend Go CD、正式 secret 的命名規則（不寫 ARN）、緊急止血（保留並行數設為 0，以 `delete-function-concurrency` 恢復並以 `get-function-concurrency` 確認）與長期關閉、兩條發版線的順序規則。`infra/contract/workflows` 檢查上述各項，涵蓋規格情境「Release a new Go version」「Skip an unchanged Go version」「Keep Python and Go releases independent」「Do not release Go after a failed stack update」的 workflow 部分。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`，並審閱文件不含帳號 ID。 補充（2026-12-03）：Luna 另可修改 `.github/workflows/backend-go-ci.yml`，觸發路徑加入 `infra/params/prod-ai-parser.json`；Backend Go CD 同樣要求被部署 commit 的 Go 版號等於 `origin/main` 宣告的版號，不相等時失敗（tag 已存在時才略過）；README 的緊急關閉依 design 改寫：保留並行數設為 0 是立即止血，帳戶不允許時改以 `aws apigatewayv2 update-stage` 把 AI 路由的節流暫時設為 0、事後以模板重新套用並做漂移偵測，長期關閉是修改模板移除 AI 路由並發版。`infra/contract/workflows` 另檢查 Backend Go CI 的觸發路徑與 Go 的版號比對。 補充（2026-12-03，2.2、2.3 實作後）：`infra/README.md` 另更新帳戶基礎 stack 的說明（四個 ECR repository、正式執行角色的 `prod-ai-parser-*` 範圍、正式部署角色可推送正式 Go repository、`NaverProdDeployerPolicy` 一列加入建立正式 Go repository）、移除測試網站建置指令中的 `VITE_ENABLE_AI_PHOTO_PARSER`，並檢查測試 AI 費用由整個 stage 節流的說明；`apps/backend-go/README.md` 中「AI 路由只在 `AiParserEnabled` 時建立」改寫為兩個環境都有。補充（2026-12-03，3.2 實作後）：Luna 另可修改根目錄 `README.md`（AI 解析器只部署到測試環境的說明、CI／CD 表缺少 Backend Go CD 與 reusable workflow）與 `infra/ai-parser.yaml` 的檔頭註解（只改註解）；`infra/README.md` 的首次建立 `prod-ai-parser` 要寫開啟 termination protection，`NaverProdDeployerPolicy` 一列與首次建立步驟依 design 的三組權限改寫。3.1 讓 Backend CD 由呼叫端傳入區域、不再讀 production environment 的 `AWS_REGION` 變數，`AWS_ACCOUNT_ID` 由被呼叫的 deploy job 直接讀 production environment 的 secret（呼叫端不傳入）：`infra/README.md` 與 `apps/backend/README.md`（Luna 另可修改）中 Backend CD 讀取這兩個值的說明一併更新，Backend Go CD 的呼叫端比照。
  - 註：上面補充中「事後以模板重新套用並做漂移偵測」的備案恢復方式，已由變更紀錄「3.2 實作後的修正」取代：模板沒有變更時重新部署不會改回 stack 外的修改，改以 `update-stage` 設回模板的值，再以 `get-stage` 與漂移偵測確認。

## 4. 網站

- [x] 4.1 [after: 1.1] 落實「正式網站開放 AI 開關」，涵蓋 Test web users can choose AI photo extraction（本變更更名為 Web users can choose AI photo extraction）。第一階段任務。Luna 可修改 `.github/workflows/deploy-pages.yml`、`apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx`、`apps/web/src/__tests__/lib/api/client.test.ts`、`apps/web/package.json`。完成後：Deploy Pages 的建置步驟設定 `VITE_ENABLE_AI_PHOTO_PARSER: 'true'`；原本以旗標關閉代表正式的測試改為旗標開啟、開關預設未勾選、送 `POST /api/photos`；新增開啟開關後送 `POST /api/photos/agent` 與新 `Idempotency-Key` 的正式情境測試；旗標關閉時沒有開關的測試保留在「Use LeoKit controls in every deployment」；Web 版號 `1.8.0`。測試的情境註解對應「Use production photo extraction」（含 Example「Production submission uses the Python route」）與「Use AI extraction in production」。主對話執行 Web CI 的 lint、格式檢查、單元測試與建置。
- [x] 4.2 [after: 1.2] 落實「隱私政策揭露 Anthropic 的處理」。第一階段任務。Luna 可修改 `apps/web/src/lib/i18n/messages/zh-TW.json`、`en.json`、`ja.json`、`ko.json` 與 `apps/web/src/lib/config/privacy-policy.ts`。完成後：四個語系的 `dataCollection`、`thirdParty`、`dataTransfer` 依 1.2 (b) 的結論說明開啟 AI 解析時送到 Anthropic 的內容，未開啟時的說明與現況相同，不寫未經查證的保存期限或用途；`PRIVACY_POLICY_LAST_UPDATED` 為實作當天。驗證：主對話審閱四語系內容一致，`privacy-parity.test.ts` 通過；使用者審閱記錄於 5.5。
- [x] 4.3 [after: 1.3] 落實「拿掉網站的 AI 建置旗標」，涵蓋 Test web users can choose AI photo extraction（本變更更名為 Web users can choose AI photo extraction）的情境「Show the AI switch without a build setting」，以及 Accessible URL input field 的情境「Use LeoKit controls in every deployment」與「Refresh accessible labels when the locale changes」。補償已完成的 4.1：4.1 在 Deploy Pages 加入的旗標由本項移除。Luna 可修改 `apps/web/src/lib/config/api.ts`、`apps/web/src/components/blog-input/BlogInputForm.tsx`、`apps/web/src/components/blog-input/LeoKitBlogControls.tsx`（2026-12-03 實作時補列：它以 prop `aiPhotoParserAvailable` 處理開關不存在的情況，旗標拿掉後這個 prop 與相關分支沒有作用）、`apps/web/src/lib/stores/use-blog-input-store.ts`、`apps/web/src/vite-env.d.ts`、`apps/web/.env.example`、`.github/workflows/deploy-pages.yml`，以及 `apps/web/src/__tests__` 中因開關一律顯示而需要調整的測試。完成後：`apps/web` 與 `.github/workflows` 中沒有 `VITE_ENABLE_AI_PHOTO_PARSER` 與 `isAiPhotoParserEnabled`；表單在每個建置都顯示預設關閉的開關，送出路徑只依使用者的選擇；`BlogInputForm.tsx` 與 `api.ts` 不再把開關描述為測試部署專用；測試不再以 `vi.stubEnv` 設定旗標，並有一個只設定 `VITE_API_BASE_URL` 與 `VITE_API_STAGE` 時仍顯示開關的測試。Web 版號維持 `1.8.0`。主對話在 `naver-web-test-preview` 映像中執行 Web 的格式檢查、lint、型別檢查、測試與建置，並以 Claude in Chrome 在本機預覽確認開關顯示且預設關閉。

## 5. 正式上線（合併前）

- [x] 5.1 [after: 1.1] 使用者在 Secrets Manager 建立正式 secret（名稱在 `prod/` 之下，欄位 `ANTHROPIC_API_KEY`）並寫入金鑰，建議同時在 Anthropic Console 設定用量上限。第一階段任務。完成後：使用者回報 secret 名稱；主對話以 `naver-prod-deployer` 執行 `describe-secret` 確認存在，不讀取值。 需要 `naver-prod-deployer` 的步驟，先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用（見開頭說明）。
- [x] 5.2 [after: 2.3, 5.1] 主對話依「上線順序」步驟 2，取得使用者同意後以 `naver-prod-deployer` 更新 `naver-account-bootstrap`，執行前向使用者展示 change set。完成後：change set 只含正式 Go ECR、執行角色的 `prod-ai-parser-*` 範圍與部署角色的推送權限；更新後 stack 輸出正式 Go ECR 的 URI。 需要 `naver-prod-deployer` 的步驟，先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用（見開頭說明）。 補充（2026-12-03）：部署前依 design「帳戶基礎 stack 的正式 Go 範圍」，主對話展示 `NaverProdDeployerPolicy` 新版本的差異與政策模擬結果（design 列出的三組權限：正式 Go repository 的建立、刪除、設定與推送，`prod/` 之下 secret 的 `DescribeSecret`，以及緊急止血的保留並行數與正式 stage 的 `apigateway:PATCH`；其他專案的資源仍拒絕），取得使用者同意後以 `--profile naver-root` 新增政策版本並設為預設。
- [x] 5.3 [after: 2.2, 5.2] 主對話依「上線順序」步驟 3、4：以本分支的 Go 程式建置 `linux/amd64` 映像並推送到正式 Go ECR，取得使用者同意後經正式執行角色以 `infra/params/prod-ai-parser.json` 與 secret ARN（只在本機給定）建立 `prod-ai-parser` 並開啟 termination protection；再以本分支的模板與正式參數檔、現有的 `PythonImageUri` digest 更新 `prod-photo-resources` 與 `prod-api-gateway`；每次執行前展示 change set。完成後：第二步的 change set 只含 `AI_IMAGE_HOSTS`、AI 路由、整合、呼叫權限、AI 路由的節流、stage 對 AI 路由的依賴與 CORS 允許標頭；正式 API 有 `POST /api/photos/agent` 路由、沒有 `OPTIONS` 路由，AI 路由的節流為每秒 2 個、突發 5 個。 需要 `naver-prod-deployer` 的步驟，先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用（見開頭說明）。
- [x] 5.4 [after: 5.3] 主對話以 curl 驗收正式 API 並把結果記錄在本檔：AI 路由的預檢回應符合 Example「Preflight response headers」；`POST /api/photos` 的預檢仍允許來源 `*` 與方法 `OPTIONS,POST`；以 01 驗收使用的桌面版測試文章提交 AI 解析得到 23 張照片並完成打包下載；以無效 body 在一秒內送出 10 次 AI 請求，超出的請求回 429，同時 `POST /api/photos` 正常；取得使用者同意後演練緊急止血：以 `put-function-concurrency` 把正式 Go 函式的保留並行數設為 0，確認 AI 提交失敗、`POST /api/photos` 正常，再以 `delete-function-concurrency` 恢復並以 `get-function-concurrency` 確認沒有殘留設定；帳戶不允許設為 0 時記錄錯誤訊息，改演練以 `aws apigatewayv2 update-stage` 把 AI 路由的 `RouteSettings` 設為每秒 0、突發 0，確認 AI 提交回 429、`POST /api/photos` 正常，再以 `update-stage` 設回模板的值（每秒 2、突發 5），以 `get-stage` 確認與模板相同，並對 `prod-api-gateway` 做漂移偵測（模板沒有變更時重新部署不會改回 stack 外的修改）。涵蓋規格情境「Accept AI submission in production」「Package an AI job in production」「Throttle only the AI route」「Answer the AI preflight in production」「Keep the Python routes' CORS origin and methods」「Stop AI extraction in an emergency」「Production extraction and packaging stay in the production environment」的正式驗證。 需要 `naver-prod-deployer` 的步驟，先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用（見開頭說明）。
  - spectra-exclude: backend-ai-photo-parser / Accept AI submission in production | 需要正式 API 與正式 Go 函式才能觀察；以 5.4 的端到端紀錄為證據
  - spectra-exclude: backend-ai-photo-parser / Package an AI job in production | 需要正式 Go 函式、正式 bucket 與正式 Python 打包才能觀察；以 5.4 的端到端紀錄（ZIP 23 個檔案）為證據
  - spectra-exclude: backend-ai-photo-parser / Stop AI extraction in an emergency | 需要對正式 Go 函式設定保留並行數才能觀察；以 5.4 的緊急止血演練紀錄為證據
  - spectra-exclude: backend-ai-photo-parser / Production extraction and packaging stay in the production environment | 需要正式環境的兩種模式與打包才能觀察；以 5.4 的端到端紀錄與正式 Go 函式的日誌為證據
  - spectra-exclude: backend-ai-photo-parser / Test extraction and packaging stay in the test environment | 需要測試環境的兩種模式與打包才能觀察；本變更對測試 stack 的預覽 change set 沒有任何變更（2.2），沿用 01 的端到端驗收為證據
  - spectra-exclude: backend-ai-photo-parser / Answer the AI preflight in production / Preflight response headers | HTTP 204 與實際回傳的標頭是 API Gateway 部署後的行為；模板設定由 `TestAPIGatewayProductionCorsAnswersAiPreflight` 檢查，實際回應以 5.4 的預檢紀錄為證據
- [x] 5.5 [after: 4.2] 使用者審閱隱私政策四個語系的修改。第一階段任務。完成後：使用者同意上線，或提出的修改已完成並再次審閱。

## 6. 合併與驗收

- [x] 6.1 [after: 3.2, 4.1, 4.3, 5.4, 5.5, 6.2] 主對話推送分支並開 PR，CI 通過後依使用者指示合併。合併後確認 Backend CD 發布 `backend-v1.7.1`、Backend Go CD 發布 `backend-go-v1.0.1`（PR #43 合併後兩者失敗，由 6.2 修正並 patch bump）、Web CD 發布 `web-v1.8.0`、Deploy Pages 成功；以 Claude in Chrome 在正式網站確認開關預設關閉、關閉時走 Python 路徑、開啟後完成一次解析與 ZIP 下載。完成後：三個 tag 與 Release 存在，Backend CD 與 Backend Go CD 的 deploy job 成功（證明被呼叫的 deploy job 讀得到 production environment 的 `AWS_ACCOUNT_ID`，environment 的部署分支規則與 OIDC `sub` 也套用在被呼叫的 job），瀏覽器驗收結果記錄在本檔。本變更的 worktree 已在 2026-12-03 第二階段移回主工作目錄時移除。涵蓋規格情境「Release a new Go version」「Use production photo extraction」「Use AI extraction in production」的正式驗證。 需要 `naver-prod-deployer` 的步驟，先由使用者以 `--profile naver-root` 暫時啟用，用完立即停用（見開頭說明）。
  - 合併前的決定（2026-12-03，PR #43 第三輪審查後）：使用者維持 5.5 的決定先上線，隱私政策對歐盟／歐洲經濟區使用者的資料傳到 Anthropic 的傳輸依據以 issue #45 追蹤，之後補寫四個語系；使用者確認已在 Anthropic Console 為正式使用的 API key 設定用量上限（不記金額）。

- [x] 6.2 [after: 5.4] 修正 PR #43 合併後 Backend CD 與 Backend Go CD 的失敗：共用部署 workflow 的 deploy job 讀到空的 `AWS_ACCOUNT_ID`（3.1 誤改為 `required: false`、呼叫端不傳）。依 design「先抽出 CD 的共用部分」改回：reusable workflow 以 `required: true` 宣告 `AWS_ACCOUNT_ID`，`backend-cd.yml` 與 `backend-go-cd.yml` 都以 `AWS_ACCOUNT_ID: ${{ secrets.AWS_ACCOUNT_ID }}` 指名傳入（另三個 `LKAI_*` 不變，不用 `inherit`）。Luna 可修改 `.github/workflows/deploy-backend-component.yml`、`backend-cd.yml`、`backend-go-cd.yml`、`infra/contract/workflows` 的測試、`infra/README.md`、`apps/backend/README.md`、`apps/backend-go/README.md`，並依 CLAUDE.md 把 `apps/backend/pyproject.toml` 改為 `1.7.1`、`apps/backend-go/VERSION` 改為 `1.0.1`（CI／CD 修正屬 patch）。完成後：`infra/contract/workflows` 檢查 `AWS_ACCOUNT_ID` 為 required、兩個呼叫端都以同名運算式傳入、只有宣告 `environment: production` 的 job 引用它；文件不再寫「呼叫端不傳入」。主對話從 `main` 開分支 `fix/backend-cd-account-id-secret`，執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`，開 PR、CI 通過後依使用者指示合併，並確認 Backend CD 發布 `backend-v1.7.1`、Backend Go CD 發布 `backend-go-v1.0.1`。
## 變更紀錄

### 改為與 01 並行開發、CORS 與費用上限（2026-12-02）

- 原任務 2.1「落實『Go 在正式環境自行處理 AI 路由的 CORS』」取消，沒有完成：01 的 1.2 盤點與實測發現正式 API 由 API Gateway 處理 CORS，會覆寫 Go 回傳的標頭；改由 design「正式 API 的 CORS 加上 Idempotency-Key」，在 2.2 修改模板的 CORS 允許標頭。原 1.2 (a)「確認正式 API 的 `OPTIONS` 處理」已由 01 的盤點回答，一併刪除。
- 拿掉正式 Go 函式的保留並行數（帳戶並行上限 10），改依 design「費用上限只靠 AI 路由節流」；5.4 移除「兩個解析同時進行時第三個提交」的驗收，緊急止血的恢復改為 `delete-function-concurrency`。
- 依 design「與 01 並行開發」：1.1 改為立即從 `main` 開 worktree；新增 1.3（01 合併後 rebase）；2.2、2.3 改接在 1.3 之後，3.1 改接在 1.2 與 1.3 之後，5.3 改接在 2.2 與 5.2 之後。

### 依 01 的最終狀態更新（2026-12-03，第二階段開始時）

- 使用者決定拿掉 AI 路由的開關：原 2.2 要求「只在正式且啟用 AI 解析器時，stage 以 `DependsOn` 等候 AI 路由」，但 CloudFormation 與 cfn-lint（E3005）不允許 `DependsOn` 指向有條件的資源（01 的 2.3 遇過）。改依 design「拿掉 AI 路由的開關」：AI 路由在兩個環境一律建立，移除 `EnableAiParser`／`AiParserEnabled`，stage 直接依賴 AI 路由。2.2 依此改寫（可修改的檔案加入 `infra/photo-resources.yaml`、測試參數檔、`infra/README.md` 與 `apps/backend-go/infra_contract_test.go`）；新增 `infrastructure-environments` 的 delta spec。
- design「AI 費用的緊急關閉」的備案改為以 `update-stage` 把 AI 路由節流暫設為 0，長期關閉改為修改模板並發版；5.4 的備案演練依此改寫。
- 3.1、3.2 補上 01 合併前加入的 Backend CD 保護（版號等於 main 宣告的版號、依來源條件的 concurrency group、deploy job 的 docker 白名單），3.2 的可修改檔案加入 `backend-go-ci.yml`。
- 2.3 補上帳戶模板大小上限的處理方式；5.1～5.4 與 6.1 補上 `naver-prod-deployer` 的暫時啟用步驟。
- 沒有取消任何任務，已完成的任務不變。

### 拿掉網站的 AI 建置旗標與移回主工作目錄（2026-12-03）

- 使用者決定拿掉網站的建置旗標 `VITE_ENABLE_AI_PHOTO_PARSER`：AI 路由在兩個環境都存在後，旗標不再區隔任何環境。依 design「拿掉網站的 AI 建置旗標」新增 4.3；4.1 已完成（在 Deploy Pages 開啟旗標），內容不變，被取代的部分由 4.3 移除。`web-blog-input` 的 delta 另以 MODIFIED 改寫 `Accessible URL input field`，因為它原本要求未設定旗標的建置不顯示開關；6.1 改接在 4.3 之後。
- 2.2 實作時，AI 路由的 `RouteSettings` 另明確寫出與 stage 預設相同的詳細指標（design「正式 API 加入 AI 路由並只對 AI 路由節流」）。
- 2.3 驗證時查到 `NaverProdDeployerPolicy` 不能建立 ECR repository：5.2 加入部署前由帳戶擁有者新增政策版本的步驟（design「帳戶基礎 stack 的正式 Go 範圍」）。
- 3.2 的文件範圍加入帳戶基礎 stack 的說明、`apps/backend-go/README.md` 中過時的開關說明、`infra/README.md` 測試網站建置指令中的旗標，以及 3.1 改變的區域與帳號 ID 來源（可修改檔案加入 `apps/backend/README.md`）。
- 使用者決定第二階段移回主工作目錄，不再搬移本變更的目錄（見開頭說明）。
- 沒有取消任何任務，已完成的任務不變。

### 3.2 實作後的修正（2026-12-03）

- design「AI 費用的緊急關閉」的備案恢復方式修正：模板沒有變更時重新部署只會得到空的 change set，不會改回 stack 外的修改，改為以 `update-stage` 設回模板的值，再以 `get-stage` 與漂移偵測確認；5.4 依此改寫。
- 對照 `NaverProdDeployerPolicy` v2 查到 5.3 推送第一個映像、5.1 確認 secret、5.4 演練緊急止血需要的權限都沒有：design「帳戶基礎 stack 的正式 Go 範圍」列出 v3 要補的三組權限，5.2 依此改寫。
- 3.2 的可修改檔案加入根目錄 `README.md` 與 `infra/ai-parser.yaml` 的檔頭註解（內容已過時）。
- 沒有取消任何任務，已完成的任務不變。

## 驗收紀錄
- 1.1 與開頭說明依使用者 2026-12-02 的指示改寫：`spectra` 只認主工作目錄，本變更平常放在 worktree，只在需要 Spectra 指令時暫時移到主工作目錄；原本「在 worktree 中 `spectra list` 列出本變更」的完成條件做不到，改為檢查分支的第一個 commit 與主工作目錄沒有本變更的檔案。

### 1.1 開分支與 worktree（2026-12-02）

- 以 `git worktree add` 從 `origin/main`（`cccf85a`）建立 `.spectra/worktrees/02-launch-ai-parser-in-production` 與分支；`git worktree list` 列出該 worktree。
- 在主工作目錄解除暫存後把本變更的目錄移進 worktree，分支的第一個 commit（建立時為 `bacbdd7`，勾選 1.1 後以 amend 併入本紀錄）只含本變更的 6 個文件檔；commit 前確認不含帳號 ID、ARN 或 API 網址。主工作目錄沒有本變更的檔案。

### 1.2 查證（2026-12-02）

- (b) 送給模型的內容：讀 `apps/backend-go/parser.go` 的 `selectionRequest` 與 `candidates.go` 的 `formatCandidatesForModel`，結論寫入 design「隱私政策揭露 Anthropic 的處理」：只有固定的系統提示與候選圖片清單（編號、位置、模組與 class、寬高、主機與檔名、alt、照片說明、前後各最多 80 字的鄰近文字），不送文章網址、整篇正文或圖片檔案。
- (c) reusable workflow：依 GitHub 文件（Reuse workflows、Events that trigger workflows、OpenID Connect）寫入 design「先抽出 CD 的共用部分」：被呼叫的 workflow 來自呼叫端的 commit（`workflow_run` 時為 `main` 的最新 commit）；被呼叫的 job 可宣告 `environment` 並讀取其 secret，但呼叫端須傳入 secret（以 `required: true` 防止變成空字串）；權限只能沿呼叫鏈縮小；`sub` 與一般 job 相同。文件沒有說明 environment 變數是否傳入被呼叫的 job，3.1 改以輸入傳入或實測確認。結論與既有做法一致，不需要 ingest。（註：3.1 實作時查到 `AWS_ACCOUNT_ID` 只存在 production environment，改為 `required: false`、呼叫端不傳入，由宣告 `environment: production` 的 deploy job 讀取，見 3.1 的驗收紀錄與 design「先抽出 CD 的共用部分」。）

### 4.1 正式網站開放 AI 開關（2026-12-02）

- 由 `sonnet-xhigh-implementer` 實作：`deploy-pages.yml` 的建置加入 `VITE_ENABLE_AI_PHOTO_PARSER: 'true'`；`BlogInputForm.test.tsx` 與 `client.test.ts` 新增正式情境（旗標開啟、開關預設未勾選走 `POST /api/photos`；開啟後送 `POST /api/photos/agent` 並帶新的 `Idempotency-Key`、以回傳的任務編號走 Python 狀態路由）；旗標關閉時沒有開關的測試改對應「Use LeoKit controls in every deployment」；Web 版號 `1.8.0`。
- 本機沒有 GitHub Packages 的 token，以既有開發容器映像與複製自 `naver-web-preview-nm` 的 volume `naver-web-02-nm` 執行：`pnpm exec tsc -b` 沒有錯誤；`pnpm test` 27 個測試檔、248 個測試全部通過；`pnpm format:check` 通過；`pnpm build` 成功。`actionlint .github/workflows/deploy-pages.yml` 沒有訊息。
- 實作者指出不在本任務檔案清單內、內容已過時的註解：`apps/web/src/components/blog-input/BlogInputForm.tsx` 與 `apps/web/src/lib/config/api.ts` 仍把旗標描述為「測試部署」專用，留待後續任務一併更新。

### 4.2 隱私政策揭露 Anthropic 的處理（2026-12-02）

- 由 `sonnet-xhigh-implementer` 修改四個語系的 `dataCollection`（新增 AI 解析一條）、`thirdParty`（新增 Anthropic 一條）、`dataTransfer`（說明唯一例外，並把 AWS 的 SCC 限縮為只涵蓋 AWS），沒有新增或刪除鍵與章節；`PRIVACY_POLICY_LAST_UPDATED` 為 `2026-12-02`。內容依 1.2 (b)：只在使用者開啟「使用 AI 解析」時可能送出圖片的文字特徵（前後文字各最多 80 字），不送文章網址、整篇正文與圖片檔案；Anthropic 自身的資料處理只寫「請另行參閱其隱私政策」，不寫未經查證的保存期限或用途。
- 主對話審閱英文版與繁中版逐條意思一致；在開發容器中 `pnpm exec tsc -b` 沒有錯誤、`pnpm test` 27 個測試檔 248 個測試通過（含 `privacy-parity.test.ts` 4 個測試）、`pnpm format:check` 與 `pnpm build` 通過。使用者審閱待 5.5。

### 5.5 使用者審閱隱私政策（2026-12-02）

- 主對話向使用者展示繁中版三個章節的新增與改寫，以及實作者提出的三點（資料用途章節未提 AI 解析、Anthropic 部分沒有寫出 GDPR 保障措施、文案使用「可能會」）。使用者選擇「同意上線」，四語系文案維持 4.2 的版本（commit `ee6c544`）。

### 1.3 開始第二階段（2026-12-03）

- 01 已合併並封存：`main` 有 `openspec/changes/archive/2026-12-03-01-manage-all-environments-with-cloudformation/`、`openspec/specs/infrastructure-environments/spec.md`、`infra/ai-parser.yaml` 與 `infra/contract`；`backend-v1.6.1`、`web-v1.7.1` 的 tag 與 Release 都存在。
- 在 worktree 執行 `git rebase origin/main`：只有 `apps/web/package.json` 的版號衝突，依任務取 `1.8.0`；四個 commit 位於 `897de7a`（PR #42）之上，落後 0 個。
- Web CI 的檢查在測試預覽的容器映像中執行（本機沒有 `NODE_AUTH_TOKEN`，沿用第一階段複製的 `node_modules` volume，並帶入 Web CI 使用的 `VITE_API_BASE_URL`、`VITE_API_STAGE`）：`prettier --check src/` 通過；`vitest run` 27 個測試檔、248 個測試全部通過；`tsc -b && vite build` 成功。

### 2.2 拿掉 AI 路由的開關、正式 AI 路由的節流與 CORS（2026-12-03）

- 由 `sonnet-xhigh-implementer` 實作（commit `771d8ab`）：兩份共用模板與四個共用參數檔移除 `EnableAiParser`／`AiParserEnabled`；AI 路由、整合與呼叫權限沒有條件；stage 的 `DependsOn` 為 `PhotosRoute` 與 `AiAgentRoute`；新增條件 `ThrottleAiRouteOnly`，正式 stage 以 `RouteSettings` 對 `POST /api/photos/agent` 設每秒 2、突發 5；正式 CORS 允許標頭為 `content-type`、`idempotency-key`；Python 的 `AI_IMAGE_HOSTS` 改為字面值；新增 `infra/params/prod-ai-parser.json`（只有 `Environment: prod`）；後端版號 `1.7.0`。
- 主對話補上 AI 路由的 `DetailedMetricsEnabled`（值取自 `Mappings`，與正式 stage 預設相同），並在 `TestAPIGatewayThrottlesOnlyTheAiRoute` 檢查。
- 新增與改寫的測試：`TestAPIGatewayAiResourcesExistInBothEnvironments`、`TestAPIGatewayThrottlesOnlyTheAiRoute`、`TestAPIGatewayProductionCorsAnswersAiPreflight`、`TestAPIGatewayProductionCorsKeepsPythonRoutes`、`TestSharedFilesHaveNoAiParserSwitch`、`TestAIParserProductionFunctionConfigHasNoAPIKey`、`TestInfraAIResourcesHaveNoSwitch`；原本「關閉 AI 解析器」的案例改寫成兩個環境一律有 AI 資源與 `AI_IMAGE_HOSTS` 的不變量。
- 驗證：`cfn-lint`（三份模板）通過；`infra/contract` 的 `go test -race ./...`（5 個套件）與 `apps/backend-go` 的 `go test -race ./...` 通過，`gofmt`、`go vet` 乾淨。以 `naver-test-deployer` 對 `test-photo-resources` 與 `test-api-gateway` 建立預覽用 change set（`PythonImageUri`、`WebOrigin` 沿用前值），兩者都回應「沒有變更」，已刪除。
- 實作者以 `git show origin/main` 的模板與參數檔，對新舊版本各求值一次比對：測試環境的資源與屬性完全相同；正式環境只多 `AI_IMAGE_HOSTS`、AI 路由三個資源、stage 的 `RouteSettings` 與 CORS 的 `idempotency-key`。
- 留給 3.2：`apps/backend-go/README.md` 仍寫 AI 路由只在 `AiParserEnabled` 時建立；`infra/README.md` 的「AI 費用的緊急關閉」與「不設定保留並行數」。

### 2.3 帳戶基礎 stack 的正式 Go 範圍（2026-12-03）

- 由 `sonnet-xhigh-implementer` 實作（commit `39a247e`）：新增參數 `ProdGoEcrRepositoryName`（`prod-go-agent-photo-parser`）、資源 `ProdGoEcrRepository`（`RetainExceptOnCreate`、`IMMUTABLE`、推送時掃描、AES256、生命週期保留 10 個、repository policy 比照測試 Go repository 並使用 `2012-10-17`，不需要 W2511 的忽略）與輸出 `ProdGoEcrRepositoryUri`。
- 正式執行角色新增 `ManageProdAiParserFunctions`（`function:prod-ai-parser-*` 與其版本）與 `ManageProdAiParserRoles`（`role/prod-ai-parser-*`，沒有受管政策的 Attach／Detach 與權限邊界動作）；`PassProdRolesToLambda` 加入 `role/prod-ai-parser-*`（`iam:PassedToService` 為 `lambda.amazonaws.com`）；`PullProdImages` 與 `ManageProdLogGroup` 加入正式 Go 的 repository 與日誌群組。正式部署角色的 `PushProdImages` 加入正式 Go repository。正式 Go 角色不帶權限邊界，依 design 的範圍外與 01 的信任假設。
- 新增測試：`TestProductionExecutionRoleManagesGoParserByPrefix`（51 個政策模擬案例）、`TestProductionExecutionRoleUsesPrefixWildcardsOnlyForGoParser`、`TestProdGoEcrRepositoryHasItsOwnName`，並擴充資源清單、刪除政策、ECR 設定、輸出、參數檔、讀取權限、測試角色與部署角色範圍的檢查。
- 驗證：`cfn-lint` 通過；模板 50,938 位元組（上限 51,200，只精簡了 YAML 註解，權限由來的說明保留）；`infra/contract` 的 `go test -race ./...` 通過。
- 查到 `NaverProdDeployerPolicy` 只能修改既有三個 repository 的設定、沒有 `ecr:CreateRepository`：記錄在 design「帳戶基礎 stack 的正式 Go 範圍」，5.2 部署前處理。

### 3.1 抽出 CD 的共用部分（2026-12-03）

- 由 `sonnet-xhigh-implementer` 實作（commit `15d730a`）：新增 `.github/workflows/deploy-backend-component.yml`（只以 `workflow_call` 觸發），輸入為 `component_name`、`version_file`、`version_format`（`pyproject` 或 `plain-text`）、`tag_prefix`、`dockerfile_path`、`build_context`、`ecr_repository`、`aws_region`、`stacks`（每行 `stack|模板|參數檔|映像參數`，以 `STACK_PATTERN` 驗證，stack 必須以 `prod-` 開頭）、`release_notes_paths`、`on_tag_exists`（`fail` 或 `skip`）與選填的 `skip_notice_paths`。`backend-cd.yml` 只剩觸發、`permissions: {}`、依來源條件的 concurrency 與呼叫 job。
- 01 的保護都保留：四個來源條件、checkout 後確認位於 `origin/main`、build 與 deploy 都比對 `origin/main` 宣告的版號（deploy 在取得憑證前以 sed 讀取）、映像標籤與 digest 沿用、`retention-days: 1`、deploy 的 docker 白名單、`--role-arn` 等參數、`release` 保留 checkout 憑證、外部值經 `env:` 傳入。
- 驗證時發現兩項並由實作者修正：`TestDeployTestIsNotTriggeredByMerges` 不接受以變數指定 stack，改為只在「僅 `workflow_call` 觸發、`STACK_PATTERN` 要求 `prod-`、變數讀自已驗證的 `stacks` 輸入」時放行，並檢查每個呼叫端的 `with.stacks` 沒有測試 stack；`AWS_ACCOUNT_ID` 只存在 production environment，呼叫端讀不到，改由宣告 `environment: production` 的 deploy job 直接讀取（GitHub 文件：environment secret 不能由呼叫端傳入，job 宣告 environment 時使用該 environment 的 secret），reusable 宣告為非必填，呼叫端只傳三個 `LKAI_*`。
- 區域依 1.2 的查證以輸入傳入（`ap-northeast-1`），Backend CD 不再讀 production environment 的 `AWS_REGION` 變數；README 的對應說明留給 3.2。
- 驗證：`actionlint` 通過；`infra/contract` 的 `go test -race ./...` 通過，`gofmt`、`go vet` 乾淨。
- 只能在合併後確認：被呼叫的 deploy job 讀得到 production environment 的 `AWS_ACCOUNT_ID`、environment 的部署分支規則與 OIDC `sub` 套用在被呼叫的 job、`release` 在 macOS runner 的 bash 相容性。6.1 合併後的 Backend CD 執行即為驗收。

### 4.3 拿掉網站的 AI 建置旗標（2026-12-03）

- 由 `sonnet-xhigh-implementer` 實作：移除 `api.ts` 的 `isAiPhotoParserEnabled`、`vite-env.d.ts` 的 `ImportMetaEnv` 宣告、`.env.example` 與 `deploy-pages.yml` 的旗標；`BlogInputForm` 一律顯示開關、送出時只依使用者的選擇；`use-blog-input-store` 的 `fetchPhotos` 不帶參數時走 Python 路徑。實作時補列 `LeoKitBlogControls.tsx`：移除 prop `aiPhotoParserAvailable`，開關改為一律建立，`MountedControls.toggle` 不再可為 null，建立控制項的 effect 依賴改為空陣列。
- 測試：移除所有 `vi.stubEnv("VITE_ENABLE_AI_PHOTO_PARSER", …)`；「旗標關閉時不顯示開關」的兩則測試改為驗證開關一律顯示且預設關閉，保留 LeoKit 控制項與預設送 Python 路徑的檢查；新增「沒有任何 AI 建置設定的建置」測試（只設定 `VITE_API_BASE_URL` 與 `VITE_API_STAGE`、重新載入模組，開關存在、`aria-checked="false"`、位於網址輸入框之後）；`client.test.ts` 中「旗標不在時 `fetchPhotos(true)` 也走 Python」改為「`fetchPhotos()` 不帶參數時走 Python」。
- 驗證：`naver-web-test-preview` 映像中 `format:check` 通過、27 個測試檔共 249 個測試通過、`tsc` 與建置通過（本專案沒有 lint 指令）。以 Claude in Chrome 開啟本機預覽（只設定 `VITE_API_BASE_URL=https://example.invalid` 與 `VITE_API_STAGE=test` 的建置）：「使用 AI 解析」開關顯示在網址輸入框下方、位於表單內、`aria-checked="false"`。
- `apps/web` 與 `.github/workflows` 已沒有 `VITE_ENABLE_AI_PHOTO_PARSER`、`isAiPhotoParserEnabled` 與 `aiPhotoParserAvailable`；`infra/README.md` 的那一處由 3.2 移除。

### 3.2 Go 的獨立版號、Backend Go CD 與文件（2026-12-03）

- 由 `sonnet-xhigh-implementer` 實作：新增 `apps/backend-go/VERSION`（`1.0.0`）與 `.github/workflows/backend-go-cd.yml`。它以 `workflow_run` 接在 Backend Go CI 之後，帶四個來源條件、`permissions: {}` 與依來源條件的 concurrency（合格為 `backend-go-cd`），呼叫 `deploy-backend-component.yml`：`plain-text` 版號、`backend-go-v`、ECR `prod-go-agent-photo-parser`、stack `prod-ai-parser|infra/ai-parser.yaml|infra/params/prod-ai-parser.json|GoImageUri`、`on_tag_exists: skip`、`skip_notice_paths` 為模板與正式參數檔，secrets 只指名傳三個 `LKAI_*`。Backend Go CI 的觸發路徑加入 `infra/params/prod-ai-parser.json`；`CLAUDE.md` 版號表加入 backend-go。
- `AnthropicSecretArn` 沿用前值：AWS CLI 2.42.3 的 `aws cloudformation deploy` 對沒有列在 `--parameter-overrides` 的參數一律送出 `UsePreviousValue`（`customizations/cloudformation/deploy.py` 的 `merge_parameters`），reusable 傳入的參數檔不含這個參數，模板的參數沒有預設值；`TestBackendGoCDParameterFileKeepsProtectedValue` 守住這些前提，reusable 不需要修改。
- Dockerfile 相容：reusable 以 `--platform linux/amd64 --provenance=false --sbom=false` 建置，Dockerfile 以 `GOARCH=${TARGETARCH}` 交叉編譯，與模板的 `x86_64` 一致；`TestBackendGoDockerfileMatchesImageBuild` 檢查。
- 新增 `infra/contract/workflows/backend_go_cd_test.go`，以 `spectra-scenario` 標註「Release a new Go version」「Skip an unchanged Go version」「Keep Python and Go releases independent」「Do not release Go after a failed stack update」；concurrency 的解析抽成通用的 `cdGroupClauses`／`cdGroupProblems`，Backend CD 的檢查不變。
- 文件：`infra/README.md`（Backend Go CD、兩條發版線的順序、正式 secret 的命名規則、首次建立 `prod-ai-parser` 並開啟 termination protection、`NaverProdDeployerPolicy` 新版本的三組權限、緊急關閉的立即止血與備案的恢復方式、四個 ECR repository、區域與帳號 ID 的來源、移除測試網站建置指令中的旗標）、`apps/backend/README.md`、`apps/backend-go/README.md`、根目錄 `README.md` 與 `infra/ai-parser.yaml` 的檔頭註解（只改註解）。
- 驗證：`actionlint` 通過；`cfn-lint infra/ai-parser.yaml` 通過且 diff 只有註解；`infra/contract` 的 `go test -race ./...`（5 個套件）與 `apps/backend-go` 的 `go test -race ./...` 通過，`gofmt`、`go vet` 乾淨；文件沒有帳號 ID、ARN、測試 API 的 ID 或網址。
- 待演練或合併後確認：保留並行數能否設為 0、`update-stage` 是否接受 0（5.4）；README「災難復原」中 `prod-ai-parser` 被刪除時以匯入重建的做法依現有匯入程序推論，未實測；被呼叫的 deploy job 讀得到 production environment 的 `AWS_ACCOUNT_ID`（6.1）。

### 5.1 正式 secret（2026-12-03）

- 使用者以 `--profile naver-root` 建立 `prod/ai-photo-parser/anthropic`（描述為 Anthropic API key for the production AI photo parser）。第一次建立時寫入的值格式不正確（檢查回報 `false`），使用者改以 macOS Keychain 讀出金鑰、經標準輸入以 `put-secret-value` 寫入新版本（輸出 `AWSCURRENT`），金鑰沒有出現在畫面、shell history 或程序清單。AWS CLI 讀取 `--secret-string file:///dev/stdin` 的行為先以假值與不存在的本機端點實測確認。
- 5.2 新增政策版本後，主對話以 `naver-prod-deployer` 執行 `describe-secret`（只查名稱、最後修改時間與版本數）確認存在：最後修改 2026-12-03 20:14、兩個版本，沒有讀取值，ARN 沒有寫入任何檔案。

### 5.2 更新 NaverProdDeployerPolicy 與帳戶基礎 stack（2026-12-03）

- 使用者同意後以 `--profile naver-root`：確認預設版本為 v2 且與本機記錄相同（版本數 2），建立 v3 並設為預設。v3 比 v2 多：`ManageEcrRepositorySettings` 加入正式 Go repository；新增 `CreateAndPushProdGoRepository`、`GetEcrAuthorizationToken`、`DescribeProdSecrets`（`secret:prod/*`）、`StopProdAiParserInEmergency`（`function:prod-ai-parser-*`）、`ThrottleProdApiStageInEmergency`（正式 API 的 `default` stage）；4,917 字元。
- 第一次執行的檢查腳本判斷式寫錯（bash 的 `&&` 與 `||` 同優先），把正確的模擬結果判為不符合並依設計改回 v2、沒有啟用金鑰；修正判斷式後確認 AWS 上的 v3 與本機草稿相同，再設為預設。政策模擬 21 項全部符合：正式 Go repository 的建立、刪除、設定、推送與 `GetAuthorizationToken`，正式 secret 的 `DescribeSecret`，`prod-ai-parser-*` 的保留並行數，正式 API `default` stage 的 `PATCH` 為允許；其他名稱與正式 Python repository、測試 Go repository、正式 secret 的 `GetSecretValue`、測試 secret、正式 Python 與測試 Go 函式的保留並行數、`UpdateFunctionCode`、正式 API 本身、其他 API 的 stage、刪除 stage 皆為 `implicitDeny`。之後啟用 `naver-prod-deployer` 的金鑰（5.4 結束後停用）。
- 以 `naver-prod-deployer` 建立帳戶 stack 的 change set：新增 `ProdGoEcrRepository`，修改 `ProdExecutionRole` 與 `ProdDeployRole` 的 `Policies`（`Replacement: False`），測試角色與 `naver-test-boundary` 不在其中。使用者同意後執行：`UPDATE_COMPLETE`、termination protection 仍開啟、沒有失敗事件，輸出多了 `ProdGoEcrRepositoryUri`；正式 Go repository 為 `IMMUTABLE`、推送時掃描、AES256、生命週期保留 10 個（`tagStatus: any`）。漂移偵測 9 個資源全部 `IN_SYNC`。

### 5.3 建立 prod-ai-parser 並更新正式共用 stack（2026-12-03）

- 以 `naver-prod-deployer` 依 `infra/README.md`「首次建立 `prod-ai-parser`」建置 Go 映像（`linux/amd64`、關閉 provenance 與 SBOM，單一 OCI manifest），以 `1.0.0-<HEAD 前 12 碼>-manual-<時間>` 標籤推送到正式 Go repository；以 `describe-secret` 在本機取得 secret ARN（沒有印出，暫存參數檔用後刪除）。
- `prod-ai-parser` 的 change set 只新增 `GoFunction`、`GoRole`、`GoLogGroup`；使用者同意後經 `naver-cfn-exec-prod` 執行：`CREATE_COMPLETE`，函式 `prod-ai-parser-go-photo-parser` 為 `Active`、`x86_64`、映像套件，環境變數名稱只有 `AI_IMAGE_HOSTS`、`ANTHROPIC_MODEL`、`ANTHROPIC_SECRET_ARN`、`S3_BUCKET_NAME`（沒有 `ANTHROPIC_API_KEY`）；已開啟 termination protection，export `prod-GoFunctionArn` 存在。
- 以本分支的模板與正式參數檔建立兩個共用 stack 的 change set（沒有列在參數檔的 `PythonImageUri`、`WebOrigin` 沿用現值）：`prod-photo-resources` 只修改 `PythonFunction` 的 `Environment`（目前的 `DEBUG_MODE`、`S3_BUCKET_NAME` 之外新增 `AI_IMAGE_HOSTS`）；`prod-api-gateway` 新增 `AiAgentIntegration`、`AiAgentInvokePermission`、`AiAgentRoute`，修改 `ApiStage` 的 `RouteSettings` 與 `HttpApi` 的 `CorsConfiguration`，全部不替換。使用者同意後依序執行，兩者 `UPDATE_COMPLETE`、termination protection 仍開啟、沒有失敗事件。
- 結果：正式 API 的路由為 `POST /api/whatsNew`、`POST /api/photos`、`POST /api/photos/agent`，沒有 `OPTIONS` 路由；CORS 為來源 `*`、方法 `POST`、`OPTIONS`、標頭 `content-type`、`idempotency-key`；stage 預設只有詳細指標，`RouteSettings` 只有 `POST /api/photos/agent`（每秒 2、突發 5、詳細指標開啟）。漂移偵測：`prod-ai-parser`、`prod-photo-resources`、`prod-api-gateway` 全部 `IN_SYNC`。
- 自此到合併前，凍結其他會 bump 後端版號的合併（design「上線順序」）。

### 5.4 正式驗收與緊急止血演練（2026-12-03）

- 預檢：`OPTIONS /api/photos/agent`（`Access-Control-Request-Headers: content-type,idempotency-key`）回 204，`access-control-allow-origin: *`、`access-control-allow-methods: OPTIONS,POST`、`access-control-allow-headers: content-type,idempotency-key`，符合 Example「Preflight response headers」；`OPTIONS /api/photos` 同樣允許來源 `*` 與方法 `OPTIONS,POST`。
- 端到端（scratchpad 的 `e2e-test-api.py`，對正式 API）：以 01 的桌面版測試文章，Python 模式提交 202、23 張、7 秒，ZIP 23 個檔案；AI 模式提交 202、23 張、3 秒，ZIP 23 個檔案。正式 Go 函式 `prod-ai-parser-go-photo-parser` 的日誌有這次的 `model_call` 與 `job_summary`（`outcome: success`），任務與 ZIP 都在正式 bucket（打包走正式 Python 路由）。
- 節流：依任務條件在一秒內送出 10 個無效 body 的 AI 請求、同時 1 個 Python 請求，AI 為 3 個 429、7 個 400，Python 為 400（請求驗證的正常回應，不是 429）。API Gateway 的節流是盡力而為：部署後第一次的突發（10 個與 20 個）沒有出現 429，之後每輪 20 個並行請求有 6～16 個 429。Python 路由同樣送 20 個並行請求沒有 429，有 6 個 503，來自帳戶 Lambda 並行上限 10（與 API 節流無關，02 之前就存在）。
- 緊急止血演練（使用者同意後）：以 `put-function-concurrency` 把正式 Go 函式的保留並行數設為 0（帳戶允許），AI 請求連續三次回 503、Python 路由維持 400；以 `delete-function-concurrency` 恢復，`get-function-concurrency` 沒有輸出（沒有殘留設定），AI 請求恢復為 400。不需要演練 `update-stage` 備案。演練後 `prod-ai-parser` 與 `prod-api-gateway` 的漂移偵測都是 `IN_SYNC`。
- 演練結束後以 `--profile naver-root` 停用 `naver-prod-deployer` 的金鑰（狀態 `Inactive`）。
- 另外發現既有問題（不是 02 造成，02 沒有改動 Python 的程式或權限）：以不存在的 `job_id` 查詢 `POST /api/photos` 的 `status`，回 HTTP 500 `Internal Server Error`。日誌顯示正式 Python 角色沒有 `s3:ListBucket`，S3 對不存在的物件回 `AccessDenied` 而不是 `NoSuchKey`，程式沒有接住；預期應回 404「任務不存在」。留待另開變更處理，以 issue #44 追蹤。
- 規格情境中只能在部署環境觀察的項目：「Accept AI submission in production」「Package an AI job in production」「Stop AI extraction in an emergency」「Production extraction and packaging stay in the production environment」與 Example「Preflight response headers」由本項驗證；「Test extraction and packaging stay in the test environment」所依據的測試 stack 在 2.2 的預覽 change set 中沒有任何變更，沿用 01 的端到端驗收。

### verify 與 review 的處理（2026-12-03）

- `/spectra-verify`：唯一的 CRITICAL 是 6.1 尚未完成（預期）。WARNING 處理：5.4 加上六個只能在部署後觀察的情境的 `spectra-exclude`（`spectra coverage` 為 45 個有測試、6 個排除、0 個缺漏）；design 的 `AWS_ACCOUNT_ID` 說明改為實際做法。SUGGESTION 處理：proposal 刪除 Deploy Pages 開啟旗標的過時說明。6.1 的完成條件改為確認被呼叫的 deploy job 讀得到 secret，worktree 已移除。
- `/spectra-review`（部分審查，1.3 的 rebase 讓 Spectra 記錄的比對起點失效）：採納唯一的建議。`deploy-backend-component.yml` 的 build job 改為先 `git fetch --tags` 並檢查 tag，`skip` 模式且 tag 已存在時 `SKIP=true` 並略過 main 版號比對；沒有略過時才比對 `origin/main` 宣告的版號，不相等時失敗；`fail` 模式下 tag 已存在或版號不符都照舊失敗。`backend_go_cd_test.go` 的 `TestBackendGoCDComparesVersionWithMain` 改為固定新順序（`git fetch --tags` < `git rev-parse --verify` < `SKIP=true` < `git show origin/main` < 版號比對，且都在建置之前），新增 `requireMainComparisonOnlyWhenNotSkipping` 並在 `TestBackendGoCDSkipsPublishedVersion` 呼叫；`backend_cd_test.go` 只更新說明，01 的斷言都保留。design、`infra/README.md`、`apps/backend-go/README.md` 與 `backend-go-cd.yml` 的註解同步改寫。`actionlint` 與 `infra/contract` 的 `go test -race ./...` 通過。
- 完整 `/spectra-review`（`--base 897de7a`，範圍為 Spectra 記錄的檔案、狀態 `resolved`）：沒有必須修正的問題，三項建議都採納。(1) 使用者決定 Backend Go CD 略過時的 notice 也檢查 Go 程式：`skip_notice_paths` 加入 `apps/backend-go`，共用部署 workflow 改為逐一列出每個路徑是否變更（`skip_notice_paths` 為空時行為不變，Backend CD 不受影響）；規格需求改為說明 Go 程式、模板或正式參數檔是否變更，新增情境「Report unreleased Go source changes」，由新的 `TestBackendGoCDReportsEachNoticePath` 與 `TestBackendGoCDSkipsPublishedVersion` 標註；design 同步更新，審查譯本重新產生。(2) `infra/README.md` 與 `apps/backend-go/README.md` 刪除「之後有模板變更也會套用模板的值」的錯誤說法：CloudFormation 只更新屬性有變的資源，備案 1b 一律以 `update-stage` 恢復並以 `get-stage` 與漂移偵測確認。(3) 兩份 README 的緊急關閉寫入 5.4 的結果：1a 已演練成功，1b 尚未實測。根目錄 `README.md` 的 CI/CD 表與 `backend_go_ci_test.go` 的註解同步改寫。`actionlint` 與 `infra/contract` 的 `go test -race ./...` 通過，`spectra coverage` 為 46 個有測試、6 個排除。

### PR #43 審查的處理（2026-12-03）

- CI 全部通過；Copilot 因額度不足沒有審查。LKAIKit 審查為 🟡（6 則行內、數則 🟢），處理如下。
- 規格的 RENAMED：以暫存 repo 實際封存試跑，查到原本的 `- FROM:`／`- TO:` 寫法沒有被 Spectra 認出（`total_renamed: 0`，主規格保留舊名稱）。改為不加列表符號的 `FROM:`／`TO:`，MODIFIED 標題改用新名稱；再次試跑 `total_renamed: 2`，兩個需求都改成新名稱。審查譯本同步更新。
- 測試訊息：`backend_cd_test.go` 中「使用 AWS 的步驟必須在 configure-aws-credentials 之後」在 3.1 被誤改成「之前」，已改回。
- 發布順序：正式環境在合併前已部署完成（5.1～5.4），合併時 AI 路由與 `prod-ai-parser` 已存在，網站露出開關時後端已可使用，不需要拆 PR；`infra/README.md` 的發版檢查清單加入「首次上線前已在本機建立 `prod-ai-parser` 並部署帳戶基礎 stack」。
- 權限邊界：使用者決定接受現況。正式執行角色可以改寫 Python 角色的受管政策、建立 `prod-ai-parser-*` 角色並寫入任意內嵌政策，正式 Go 角色沒有權限邊界；README 的差異清單與帳戶基礎 stack 的信任假設寫明影響與信任來源，design 的 Risks 加入這一項與帳戶模板大小。正式 Go 角色的權限邊界、正式 Go ECR repository policy 的 `aws:sourceArn` 收窄（使用者決定不在本 PR 處理）與帳戶模板改經 S3 上傳或拆分，留給後續的基礎設施 change。
- 🟢 採納：新增 `TestBackendCDCallersPassSameRegion`（兩個呼叫端傳入相同區域）；`TestBackendCDDeploySedReadsPyprojectVersion` 與 `TestDeploySedVersions`（以 workflow 中的 sed 樣式讀取 `apps/backend/pyproject.toml`，版號必須以雙引號書寫）；`deploy-backend-component.yml` 註明 release job 從被部署的 commit 載入本地 composite action 的例外；`apps/backend-go/infra_contract_test.go` 檢查舊開關名稱時忽略行尾註解（`stripTrailingComment`、`TestRemovedSwitchesIgnoreTrailingComments`）；design 的帳戶模板大小改為 50,938；proposal 的略過 notice 範圍加入 Go 程式；`infrastructure-environments` delta 刪除檔尾的分隔線；範例標題改為 `Switch the form from Traditional Chinese to English`（測試註解同步）；3.2 與 1.2 的過時說明加註已被取代。
- 既有的 500 問題開 issue #44 追蹤（使用者同意）。
- 驗證：`actionlint`、`infra/contract` 與 `apps/backend-go` 的 `go test -race ./...` 通過，`gofmt` 與 `go vet` 乾淨；`spectra validate` 通過；`spectra coverage` 為 46 個有測試、6 個排除。
- LKAIKit 第二輪（698f3b9）：確認上一輪 4 則已修正並自行解決；另 2 則由主對話回覆並解決（發布順序：正式環境已在合併前部署完成，不改程式；測試訊息：已在 698f3b9 改回「之後」，討論串因過時沒有被重新審查）。🟢 採納：上一個 tag 的排除改為 `grep -vxF "${TAG}"`（版號中的 `.` 不再是萬用字元）；`stripTrailingComment` 也接受 tab 加 `#` 並補測試案例；design 修正三處過時描述（送給 Anthropic 的內容依 1.2 的查證、第一階段旗標的去向、回滾時網站的狀態）。未處理：隱私政策對歐盟／歐洲經濟區使用者的傳輸依據屬法律文案，待使用者決定；`web-cd.yml` 中相同的 `grep -v` 寫法屬 01 的既有程式，不在本變更範圍；帳戶模板大小與 ECR policy 收窄已留給後續 change。驗證：`actionlint`、`infra/contract` 與 `apps/backend-go` 的 `go test -race ./...` 通過。
- LKAIKit 第三輪（5ece62b）：CI 全部通過，2 則 🟡。上線順序：正式 API 的 AI 路由與 `prod-ai-parser` 已在合併前上線並通過 5.4，後端 CD 失敗時 CloudFormation 會回滾到已有 AI 路由的狀態，所以網站露出開關時後端一定可用；出事時無法不發版就隱藏開關，是 design「拿掉網站的 AI 建置旗標」記錄並由使用者接受的代價，不改程式。傳輸依據：使用者維持 5.5 的決定，記錄在 6.1，開 issue #45 追蹤。🟢 採納：`deployTestValidatedStackVariables` 另要求驗證步驟真的以 `STACK_PATTERN` 比對並在不符時 `exit 1`；`infra/README.md` 釐清保留並行數只有大於 0 才受帳戶上限限制；`apps/backend-go/README.md` 的緊急關閉改為條列。未採納：正式 Go ECR policy 收窄與執行角色的保留並行數動作需要重新部署帳戶 stack，依使用者決定留給後續 change；release 步驟加上 `set -eo pipefail` 只能在合併後實測，不在此時修改；「沒有任何 AI 建置設定」的 Web 測試是 4.3 的完成條件，保留；root access key 的替代由後續基礎設施 change 處理。

### PR #43 合併後的 CD 失敗（2026-12-03）

- PR #43 以 squash 合併為 `0e2542b`。Web CI、Web CD（`web-v1.8.0`）、Deploy Pages、Backend CI、Backend Go CI、Infra CI 成功；Backend CD 與 Backend Go CD 的 build job 成功，deploy job 都在「Check account ID secret」失敗（`AWS_ACCOUNT_ID` 為空），release job 略過，沒有建立 `backend-v1.7.0` 與 `backend-go-v1.0.0`。失敗在取得 AWS 憑證之前，沒有推送映像，也沒有改動任何 stack；正式 API 與 `prod-ai-parser` 維持 5.3 部署的狀態（Go 程式與 `main` 相同，Python 只差版號），網站的 AI 開關可正常使用。
- 原因：GitHub 文件寫明呼叫端仍須傳入 environment secret（可以指名傳入只存在 environment 的 secret），沒傳時解析為空字串而不報錯；3.1 驗證時誤讀成「environment secret 不能由呼叫端傳入」。新增 6.2 改回 1.2 查證時的做法，6.1 改接在 6.2 之後；使用者決定兩個元件都 patch bump（後端 `1.7.1`、Go `1.0.1`）。
- `spectra analyze` 自 PR #43 的 RENAMED 修正後回報 GAP-1、GAP-2（MODIFIED 的新名稱在主規格找不到）：analyze 沒有先套用 RENAMED 再比對，屬於誤報；以暫存 repo 實際封存試跑時，兩個需求都先改名再套用修改（`total_renamed: 2`），`spectra validate` 也通過。
- 6.2 實作（`sonnet-xhigh-implementer`，分支 `fix/backend-cd-account-id-secret`）：`deploy-backend-component.yml` 的 `AWS_ACCOUNT_ID` 改為 `required: true`，「Check account ID secret」的錯誤訊息同時提到「呼叫端沒有傳入」與「production environment 沒有設定」；`backend-cd.yml` 與 `backend-go-cd.yml` 都以 `AWS_ACCOUNT_ID: ${{ secrets.AWS_ACCOUNT_ID }}` 指名傳入（三個 `LKAI_*` 不變，不用 `inherit`）。測試新增 `requireCallerPassesSecrets`（secrets 必須是 mapping、鍵剛好四個、值為同名運算式），`TestBackendCDAccountIDComesFromProductionEnvironment` 改為新不變量（required、兩個呼叫端都傳、只有宣告 `environment: production` 的 job 引用、呼叫 job 不宣告 environment）。三份 README 改寫帳號 ID 的來源；版號 `apps/backend/pyproject.toml` 為 `1.7.1`、`apps/backend-go/VERSION` 為 `1.0.1`，README 中「首版 `1.0.0`」改為第一個發布的版本是 `1.0.1`。驗證：`actionlint`、`infra/contract` 與 `apps/backend-go` 的 `go test -race ./...` 通過。合併後確認兩個 CD 成功才勾選 6.2。

### 6.2 修正後端 CD 讀不到 AWS_ACCOUNT_ID（2026-12-03）

- PR #46（`fix/backend-cd-account-id-secret`）：CI 全部通過，LKAIKit 審查為 🟢；使用者同意後 squash 合併為 `e749073`。
- 合併後 Backend CI、Backend Go CI、Infra CI 成功；Backend CD 與 Backend Go CD 的 build、deploy、release 三個 job 都成功，證明被呼叫的 deploy job 讀得到 production environment 的 `AWS_ACCOUNT_ID`，environment 的部署分支規則與 OIDC `sub` 也套用在被呼叫的 job。
- Backend CD：推送 `1.7.1-e749073770c7`，`prod-photo-resources` 更新（Python 換成 1.7.1 的映像），`prod-api-gateway` 沒有變更；建立 `backend-v1.7.1` 與 Release。
- Backend Go CD：推送 `1.0.1-e749073770c7`，`prod-ai-parser` 更新（Go 換成 `main` 建置的映像）；建立 `backend-go-v1.0.1` 與 Release。

### 6.1 合併與正式網站驗收（2026-12-03～04）

- PR #43 合併後 Web CD 發布 `web-v1.8.0`、Deploy Pages 成功；兩個後端 CD 的失敗與修正見 6.2，最終的 tag 與 Release 為 `backend-v1.7.1`、`backend-go-v1.0.1`、`web-v1.8.0`。
- Claude in Chrome 開啟正式網站 `/app`（頁首版號 `v1.8.0`）：關閉首次使用的引導後，「使用 AI 解析」開關顯示在網址輸入框下方、位於表單內、`aria-checked="false"`。
- 開關關閉時送出 01 的桌面版測試文章：預檢打 `/api/photos`（204），相簿頁顯示 23 張照片。
- 開關開啟時送出同一篇文章（以頁面內的 fetch 攔截記錄）：`POST /api/photos/agent` 帶 `Idempotency-Key` 回 202，接著以 `POST /api/photos`（`action: status`）查詢回 200，相簿頁顯示 23 張照片。
- 使用者同意後按「下載全部」：`package` 回 202、`package_status` 回 200，畫面顯示「打包好了！」，瀏覽器下載 `images.zip`（82,847,249 位元組、23 個檔案）。
