## 1. 前置與查證

交辦時使用單一任務。主對話提供該項的完整需求、參考檔與可修改的 repo 相對路徑；共同參考為根目錄 `CLAUDE.md`、本變更的設計與規格。實作者依清單修改原始碼、模板、參數檔、workflow 或測試檔，並回報修改摘要、實際自檢與阻礙；各任務中的「Luna」指當次交辦的實作者：2026-12-02 起改由 Claude 實作 subagent 擔任，依難易度選 `haiku-max-implementer` 或 `sonnet-xhigh-implementer`。主對話執行建置、測試、`cfn-lint`、`actionlint`、AWS 與 GitHub 操作、部署及 Spectra 狀態更新；凡會修改 AWS 資源、GitHub 設定或刪除資料的步驟，執行前先向使用者說明並取得同意。Anthropic 金鑰只由使用者輸入，主對話與實作者都不經手。repo 為公開，任何紀錄（含本檔的驗收紀錄）都不得寫入帳號 ID、含帳號 ID 的 ARN 或 URI。workflow 沿用 01 的慣例：workflow 層級權限 `{}`，執行第三方安裝或建置的 job 不帶寫入或 OIDC 權限，checkout 設 `persist-credentials: false`；一致性檢查寫成解析後的結構斷言。

依 design「與 01 並行開發」分兩階段：第一階段（1.1、1.2、4.1、4.2、5.1、5.5）與 01 並行，只改 01 不改的檔案；第二階段從 1.3 開始，要等 01 合併並封存。所有工作都在 worktree `.spectra/worktrees/02-launch-ai-parser-in-production` 進行。`spectra` 以主工作目錄為專案根目錄（在 worktree 中執行也一樣，2026-12-02 實測）：本變更的目錄平常放在 worktree 並 commit 在本變更的分支；需要 Spectra 指令（`task start`、`task done`、`analyze`、`validate`、`/spectra-ingest`）時，才把 `openspec/changes/02-launch-ai-parser-in-production` 暫時移到主工作目錄，執行完立刻移回 worktree 再 commit；主工作目錄的 commit 不得包含它。

- [x] 1.1 主對話依「與 01 並行開發」開分支與 worktree。先 `git fetch origin main`，以 `git worktree add -b features/launch-ai-parser-in-production .spectra/worktrees/02-launch-ai-parser-in-production origin/main` 從最新的 `main` 建立 worktree；在主工作目錄以 `spectra unpark 02-launch-ai-parser-in-production` 解除暫存，再把 `openspec/changes/02-launch-ai-parser-in-production` 移進 worktree，commit 為該分支的第一個 commit。完成後：`git worktree list` 列出該 worktree 與分支；分支的第一個 commit 只含本變更的文件；主工作目錄沒有本變更的檔案。
- [x] 1.2 [after: 1.1] 主對話查證兩件事並寫回 design：(b) 讀 `apps/backend-go/parser.go` 列出送給模型的內容，記錄在「隱私政策揭露 Anthropic 的處理」作為 4.2 的依據；(c) 依 GitHub 文件確認 `workflow_run` 觸發時 `uses: ./.github/workflows/…` 的解析來源，以及被呼叫 workflow 內宣告 `environment` 的 job 能讀取該 environment 的 secret，寫回「先抽出 CD 的共用部分」。結論與現有做法不同時，先以 `/spectra-ingest` 改寫再繼續。完成後：design 的兩節各記錄查證結論與出處。
- [ ] 1.3 [after: 1.1] 主對話在 01 合併並封存後，依「與 01 並行開發」開始第二階段。`git fetch --tags origin`，確認 `openspec/changes/archive/` 下有 01、`openspec/specs/infrastructure-environments/spec.md` 存在、`infra/ai-parser.yaml` 與 `infra/contract` 在 `main`、`backend-v1.6.1` 與 `web-v1.7.1` 的 tag 與 Release 存在；在 worktree 中 `git rebase origin/main`，`apps/web/package.json` 的版號衝突取 `1.8.0`，其他衝突時停下回報。完成後：分支位於最新的 `main` 之上；Web CI 的單元測試與建置在 worktree 中通過；上述檢查結果寫進驗收紀錄。

## 2. 模板與參數檔

- [ ] 2.2 [after: 1.3] 落實「正式 AI 資源沿用 AI 解析器模板」「正式 API 啟用 AI 路由並只對 AI 路由節流」與「正式 API 的 CORS 加上 Idempotency-Key」，涵蓋 Production AI extraction runs on dedicated production resources 與 The AI route answers cross-origin requests in production 的模板與參數檔部分，以及 Test API submits AI photo extraction asynchronously（本變更更名為 API submits AI photo extraction asynchronously）的正式路由部分。Luna 可新增 `infra/params/prod-ai-parser.json`，可修改 `infra/api-gateway.yaml`、`infra/params/prod-photo-resources.json`、`infra/params/prod-api-gateway.json`、`apps/backend/pyproject.toml` 與 `infra/contract` 的 `shared`、`aiparser` 子套件。完成後：`prod-ai-parser.json` 只含 `Environment: prod` 等公開參數；兩個正式共用參數檔的 `EnableAiParser` 為 `true`；`infra/api-gateway.yaml` 的正式 CORS 允許標頭為 `content-type` 與 `idempotency-key`，允許來源與方法不變；只在正式且啟用 AI 解析器時，以 stage 的 `RouteSettings` 對 `POST /api/photos/agent` 設定每秒 2 個請求、突發 5 個（值寫在模板，stage 以 `DependsOn` 等候該路由）；stage 預設節流與其他路由不變；模板沒有 `OPTIONS` 路由；後端版號 `1.7.0`。`infra/contract` 檢查：正式 CORS 的允許標頭含 `idempotency-key` 且來源與方法不變、沒有 `OPTIONS` 路由、AI 路由的 `RouteSettings` 只在正式且啟用時存在、stage 其他節流不變、正式 Python 在啟用時有 `AI_IMAGE_HOSTS`、參數檔不含帳號 ID。測試涵蓋規格情境「Throttle only the AI route」「Answer the AI preflight in production」與「Keep the Python routes' CORS origin and methods」的模板部分、「Keep the API key out of the production function configuration」。主對話執行 `cfn-lint`、`infra/contract` 的 `go test -race ./...` 與 Backend CI 的模板檢查。
- [ ] 2.3 [after: 1.3] 落實「帳戶基礎 stack 的正式 Go 範圍」。Luna 可修改 `infra/account-bootstrap.yaml`、`infra/params/naver-account-bootstrap.json` 與 `infra/contract/account` 的測試。完成後：新增正式 Go 的 ECR repository（新建、`RetainExceptOnCreate`、標籤不可變、生命週期保留最近 10 個發版映像、名稱寫在參數檔、輸出 URI）；正式執行角色可管理 `prod-ai-parser-*` 開頭的 Lambda 函式、IAM 角色與 `/aws/lambda/prod-ai-parser-*` 日誌群組，並可把這些角色交給 Lambda；正式部署角色可推送該 repository；既有 Python 資源仍逐一列名。`infra/contract/account` 檢查上述範圍與刪除政策。主對話執行 `cfn-lint` 與 `infra/contract` 的 `go test -race ./...`。

## 3. 發布流程

- [ ] 3.1 [after: 1.2, 1.3] 落實「先抽出 CD 的共用部分」。Luna 可新增 `.github/workflows/` 下的 reusable workflow，可修改 `.github/workflows/backend-cd.yml` 與 `infra/contract/workflows` 的測試。完成後：Backend CD 的 `build`、`deploy`、`release` 移到以 `workflow_call` 呼叫的 reusable workflow，輸入涵蓋 design 列出的項目；`backend-cd.yml` 只剩觸發條件、來源條件與呼叫，部署行為與 01 相同（版號已發布時失敗、參數檔、映像標籤、`retention-days: 1`、workflow 層級 concurrency）；`infra/contract/workflows` 改為檢查被呼叫的 workflow 與呼叫端的輸入，01 的 Backend CD 檢查全部仍成立。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`。
- [ ] 3.2 [after: 2.3, 3.1] 落實「Go 的獨立版號與 Backend Go CD」與「AI 費用的緊急關閉」的文件部分，涵蓋 Go releases deploy production through their own workflow。Luna 可新增 `apps/backend-go/VERSION`（`1.0.0`）與 `.github/workflows/backend-go-cd.yml`，可修改 `CLAUDE.md`（版號表加入 backend-go：`apps/backend-go/VERSION`、`backend-go-v<version>`、Skip（notice））、`apps/backend-go/README.md`、`infra/README.md` 與 `infra/contract/workflows` 的測試。完成後：Backend Go CD 以 `workflow_run` 接在 Backend Go CI 之後，帶 01 的來源條件，workflow 層級權限 `{}` 與獨立的 workflow 層級 concurrency，呼叫 3.1 的 reusable workflow：版號已發布時略過並輸出註明 AI 解析器模板或其正式參數檔是否變更的 notice；映像標籤 `<version>-<commit 前 12 碼>`；傳入 `infra/params/prod-ai-parser.json` 與 `GoImageUri` 並以 `--role-arn` 更新 `prod-ai-parser`；Release notes 路徑為 `apps/backend-go`、`infra/ai-parser.yaml` 與其正式參數檔。README 說明正式部署、Backend Go CD、正式 secret 的命名規則（不寫 ARN）、緊急止血（保留並行數設為 0，以 `delete-function-concurrency` 恢復並以 `get-function-concurrency` 確認）與長期關閉、兩條發版線的順序規則。`infra/contract/workflows` 檢查上述各項，涵蓋規格情境「Release a new Go version」「Skip an unchanged Go version」「Keep Python and Go releases independent」「Do not release Go after a failed stack update」的 workflow 部分。主對話執行 `actionlint` 與 `infra/contract` 的 `go test -race ./...`，並審閱文件不含帳號 ID。

## 4. 網站

- [x] 4.1 [after: 1.1] 落實「正式網站開放 AI 開關」，涵蓋 Test web users can choose AI photo extraction（本變更更名為 Web users can choose AI photo extraction）。第一階段任務。Luna 可修改 `.github/workflows/deploy-pages.yml`、`apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx`、`apps/web/src/__tests__/lib/api/client.test.ts`、`apps/web/package.json`。完成後：Deploy Pages 的建置步驟設定 `VITE_ENABLE_AI_PHOTO_PARSER: 'true'`；原本以旗標關閉代表正式的測試改為旗標開啟、開關預設未勾選、送 `POST /api/photos`；新增開啟開關後送 `POST /api/photos/agent` 與新 `Idempotency-Key` 的正式情境測試；旗標關閉時沒有開關的測試保留在「Use LeoKit controls in every deployment」；Web 版號 `1.8.0`。測試的情境註解對應「Use production photo extraction」（含 Example「Production submission uses the Python route」）與「Use AI extraction in production」。主對話執行 Web CI 的 lint、格式檢查、單元測試與建置。
- [x] 4.2 [after: 1.2] 落實「隱私政策揭露 Anthropic 的處理」。第一階段任務。Luna 可修改 `apps/web/src/lib/i18n/messages/zh-TW.json`、`en.json`、`ja.json`、`ko.json` 與 `apps/web/src/lib/config/privacy-policy.ts`。完成後：四個語系的 `dataCollection`、`thirdParty`、`dataTransfer` 依 1.2 (b) 的結論說明開啟 AI 解析時送到 Anthropic 的內容，未開啟時的說明與現況相同，不寫未經查證的保存期限或用途；`PRIVACY_POLICY_LAST_UPDATED` 為實作當天。驗證：主對話審閱四語系內容一致，`privacy-parity.test.ts` 通過；使用者審閱記錄於 5.5。

## 5. 正式上線（合併前）

- [ ] 5.1 [after: 1.1] 使用者在 Secrets Manager 建立正式 secret（名稱在 `prod/` 之下，欄位 `ANTHROPIC_API_KEY`）並寫入金鑰，建議同時在 Anthropic Console 設定用量上限。第一階段任務。完成後：使用者回報 secret 名稱；主對話以 `naver-prod-deployer` 執行 `describe-secret` 確認存在，不讀取值。
- [ ] 5.2 [after: 2.3, 5.1] 主對話依「上線順序」步驟 2，取得使用者同意後以 `naver-prod-deployer` 更新 `naver-account-bootstrap`，執行前向使用者展示 change set。完成後：change set 只含正式 Go ECR、執行角色的 `prod-ai-parser-*` 範圍與部署角色的推送權限；更新後 stack 輸出正式 Go ECR 的 URI。
- [ ] 5.3 [after: 2.2, 5.2] 主對話依「上線順序」步驟 3、4：以本分支的 Go 程式建置 `linux/amd64` 映像並推送到正式 Go ECR，取得使用者同意後經正式執行角色以 `infra/params/prod-ai-parser.json` 與 secret ARN（只在本機給定）建立 `prod-ai-parser` 並開啟 termination protection；再以本分支的模板與正式參數檔、現有的 `PythonImageUri` digest 更新 `prod-photo-resources` 與 `prod-api-gateway`；每次執行前展示 change set。完成後：第二步的 change set 只含 `AI_IMAGE_HOSTS`、AI 路由、整合、呼叫權限、AI 路由的節流與 CORS 允許標頭；正式 API 有 `POST /api/photos/agent` 路由、沒有 `OPTIONS` 路由，AI 路由的節流為每秒 2 個、突發 5 個。
- [ ] 5.4 [after: 5.3] 主對話以 curl 驗收正式 API 並把結果記錄在本檔：AI 路由的預檢回應符合 Example「Preflight response headers」；`POST /api/photos` 的預檢仍允許來源 `*` 與方法 `OPTIONS,POST`；以 01 驗收使用的桌面版測試文章提交 AI 解析得到 23 張照片並完成打包下載；以無效 body 在一秒內送出 10 次 AI 請求，超出的請求回 429，同時 `POST /api/photos` 正常；取得使用者同意後演練緊急止血：以 `put-function-concurrency` 把正式 Go 函式的保留並行數設為 0，確認 AI 提交失敗、`POST /api/photos` 正常，再以 `delete-function-concurrency` 恢復並以 `get-function-concurrency` 確認沒有殘留設定；帳戶不允許設為 0 時記錄錯誤訊息，改演練以 `EnableAiParser=false` 經本機部署關閉 AI 路由並恢復，並以 `/spectra-ingest` 改寫 design「AI 費用的緊急關閉」。涵蓋規格情境「Accept AI submission in production」「Package an AI job in production」「Throttle only the AI route」「Answer the AI preflight in production」「Keep the Python routes' CORS origin and methods」「Stop AI extraction in an emergency」「Production extraction and packaging stay in the production environment」的正式驗證。
- [x] 5.5 [after: 4.2] 使用者審閱隱私政策四個語系的修改。第一階段任務。完成後：使用者同意上線，或提出的修改已完成並再次審閱。

## 6. 合併與驗收

- [ ] 6.1 [after: 3.2, 4.1, 5.4, 5.5] 主對話推送分支並開 PR，CI 通過後依使用者指示合併。合併後確認 Backend CD 發布 `backend-v1.7.0`、Backend Go CD 發布 `backend-go-v1.0.0`、Web CD 發布 `web-v1.8.0`、Deploy Pages 成功；以 Claude in Chrome 在正式網站確認開關預設關閉、關閉時走 Python 路徑、開啟後完成一次解析與 ZIP 下載。完成後：三個 tag 與 Release 存在，瀏覽器驗收結果記錄在本檔；以 `git worktree remove` 移除本變更的 worktree。涵蓋規格情境「Release a new Go version」「Use production photo extraction」「Use AI extraction in production」的正式驗證。

## 變更紀錄

### 改為與 01 並行開發、CORS 與費用上限（2026-12-02）

- 原任務 2.1「落實『Go 在正式環境自行處理 AI 路由的 CORS』」取消，沒有完成：01 的 1.2 盤點與實測發現正式 API 由 API Gateway 處理 CORS，會覆寫 Go 回傳的標頭；改由 design「正式 API 的 CORS 加上 Idempotency-Key」，在 2.2 修改模板的 CORS 允許標頭。原 1.2 (a)「確認正式 API 的 `OPTIONS` 處理」已由 01 的盤點回答，一併刪除。
- 拿掉正式 Go 函式的保留並行數（帳戶並行上限 10），改依 design「費用上限只靠 AI 路由節流」；5.4 移除「兩個解析同時進行時第三個提交」的驗收，緊急止血的恢復改為 `delete-function-concurrency`。
- 依 design「與 01 並行開發」：1.1 改為立即從 `main` 開 worktree；新增 1.3（01 合併後 rebase）；2.2、2.3 改接在 1.3 之後，3.1 改接在 1.2 與 1.3 之後，5.3 改接在 2.2 與 5.2 之後。

## 驗收紀錄
- 1.1 與開頭說明依使用者 2026-12-02 的指示改寫：`spectra` 只認主工作目錄，本變更平常放在 worktree，只在需要 Spectra 指令時暫時移到主工作目錄；原本「在 worktree 中 `spectra list` 列出本變更」的完成條件做不到，改為檢查分支的第一個 commit 與主工作目錄沒有本變更的檔案。

### 1.1 開分支與 worktree（2026-12-02）

- 以 `git worktree add` 從 `origin/main`（`cccf85a`）建立 `.spectra/worktrees/02-launch-ai-parser-in-production` 與分支；`git worktree list` 列出該 worktree。
- 在主工作目錄解除暫存後把本變更的目錄移進 worktree，分支的第一個 commit（建立時為 `bacbdd7`，勾選 1.1 後以 amend 併入本紀錄）只含本變更的 6 個文件檔；commit 前確認不含帳號 ID、ARN 或 API 網址。主工作目錄沒有本變更的檔案。

### 1.2 查證（2026-12-02）

- (b) 送給模型的內容：讀 `apps/backend-go/parser.go` 的 `selectionRequest` 與 `candidates.go` 的 `formatCandidatesForModel`，結論寫入 design「隱私政策揭露 Anthropic 的處理」：只有固定的系統提示與候選圖片清單（編號、位置、模組與 class、寬高、主機與檔名、alt、照片說明、前後各最多 80 字的鄰近文字），不送文章網址、整篇正文或圖片檔案。
- (c) reusable workflow：依 GitHub 文件（Reuse workflows、Events that trigger workflows、OpenID Connect）寫入 design「先抽出 CD 的共用部分」：被呼叫的 workflow 來自呼叫端的 commit（`workflow_run` 時為 `main` 的最新 commit）；被呼叫的 job 可宣告 `environment` 並讀取其 secret，但呼叫端須傳入 secret（以 `required: true` 防止變成空字串）；權限只能沿呼叫鏈縮小；`sub` 與一般 job 相同。文件沒有說明 environment 變數是否傳入被呼叫的 job，3.1 改以輸入傳入或實測確認。結論與既有做法一致，不需要 ingest。

### 4.1 正式網站開放 AI 開關（2026-12-02）

- 由 `sonnet-xhigh-implementer` 實作：`deploy-pages.yml` 的建置加入 `VITE_ENABLE_AI_PHOTO_PARSER: 'true'`；`BlogInputForm.test.tsx` 與 `client.test.ts` 新增正式情境（旗標開啟、開關預設未勾選走 `POST /api/photos`；開啟後送 `POST /api/photos/agent` 並帶新的 `Idempotency-Key`、以回傳的任務編號走 Python 狀態路由）；旗標關閉時沒有開關的測試改對應「Use LeoKit controls in every deployment」；Web 版號 `1.8.0`。
- 本機沒有 GitHub Packages 的 token，以既有開發容器映像與複製自 `naver-web-preview-nm` 的 volume `naver-web-02-nm` 執行：`pnpm exec tsc -b` 沒有錯誤；`pnpm test` 27 個測試檔、248 個測試全部通過；`pnpm format:check` 通過；`pnpm build` 成功。`actionlint .github/workflows/deploy-pages.yml` 沒有訊息。
- 實作者指出不在本任務檔案清單內、內容已過時的註解：`apps/web/src/components/blog-input/BlogInputForm.tsx` 與 `apps/web/src/lib/config/api.ts` 仍把旗標描述為「測試部署」專用，留待後續任務一併更新。

### 4.2 隱私政策揭露 Anthropic 的處理（2026-12-02）

- 由 `sonnet-xhigh-implementer` 修改四個語系的 `dataCollection`（新增 AI 解析一條）、`thirdParty`（新增 Anthropic 一條）、`dataTransfer`（說明唯一例外，並把 AWS 的 SCC 限縮為只涵蓋 AWS），沒有新增或刪除鍵與章節；`PRIVACY_POLICY_LAST_UPDATED` 為 `2026-12-02`。內容依 1.2 (b)：只在使用者開啟「使用 AI 解析」時可能送出圖片的文字特徵（前後文字各最多 80 字），不送文章網址、整篇正文與圖片檔案；Anthropic 自身的資料處理只寫「請另行參閱其隱私政策」，不寫未經查證的保存期限或用途。
- 主對話審閱英文版與繁中版逐條意思一致；在開發容器中 `pnpm exec tsc -b` 沒有錯誤、`pnpm test` 27 個測試檔 248 個測試通過（含 `privacy-parity.test.ts` 4 個測試）、`pnpm format:check` 與 `pnpm build` 通過。使用者審閱待 5.5。

### 5.5 使用者審閱隱私政策（2026-12-02）

- 主對話向使用者展示繁中版三個章節的新增與改寫，以及實作者提出的三點（資料用途章節未提 AI 解析、Anthropic 部分沒有寫出 GDPR 保障措施、文案使用「可能會」）。使用者選擇「同意上線」，四語系文案維持 4.2 的版本（commit `ee6c544`）。
