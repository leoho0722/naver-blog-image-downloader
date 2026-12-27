<!-- SPECTRA:START v1.6.0 -->

# Spectra Instructions

This project uses Spectra for Spec-Driven Development(SDD). Specs live in `openspec/specs/`, change proposals in `openspec/changes/`.

## Use `$spectra-*` skills when:

- An explicitly requested Spectra decision needs structure → `$spectra-discuss`
- An explicitly requested Spectra decision needs more than one session → `$spectra-map`
- User explicitly requests a Spectra change proposal → `$spectra-propose`
- Continue tasks for an identified change → `$spectra-apply`
- Update requirements or plans for an identified change → `$spectra-ingest`
- Check implementation matches artifacts → `$spectra-verify`
- An identified change has implementation ready for code-quality review → `$spectra-review`
- Analyze artifact consistency before coding → `$spectra-analyze`
- A security audit of changed code is explicitly requested → `$spectra-audit`
- Check stale changes before resuming → `$spectra-drift`
- Systematic debugging is explicitly requested, or a failure persists after two focused attempts → `$spectra-debug`
- An identified change has every task done and verified → `$spectra-archive`
- Commit only files related to a specific change → `$spectra-commit`

Explicit skill invocation takes precedence. Apply existing authorization within its unchanged scope.

## Workflow

discuss? → propose → apply ⇄ ingest → verify / review → archive

- `discuss` is optional — skip if requirements are clear
- `map` takes the place of `discuss` when the open decisions need more than one session
- Requirements change mid-work? `ingest` → resume `apply`. When the user drafted the change in plan mode (`/plan`), that plan is the `ingest` source.

## Parked Changes

Changes can be parked（暫存）— temporarily moved out of `openspec/changes/`. Parked changes won't appear in `spectra list` but can be found with `spectra list --parked`. To restore: `spectra unpark <name>`. The `$spectra-apply` and `$spectra-ingest` skills disclose parking and restore when the named operation is already explicitly requested; respect a known refusal, otherwise ask for missing authorization.

<!-- SPECTRA:END -->

# Naver Blog Image Downloader — Monorepo Guidelines

此 monorepo 包含四個元件，各有自己的發版線（見「版號管理與發布流程」）：

- `apps/backend/` — Python AWS Lambda（詳見 [apps/backend/CLAUDE.md](apps/backend/CLAUDE.md)）
- `apps/backend-go/` — Go AWS Lambda（AI 解析器，詳見 [apps/backend-go/CLAUDE.md](apps/backend-go/CLAUDE.md)）
- `apps/web/` — Vite + React 19 + TypeScript Web app（詳見 [apps/web/CLAUDE.md](apps/web/CLAUDE.md)）
- `infra/platform/` — 照片 bucket、API Gateway 與網站主機（CloudFront）的 CloudFormation 模板（platform）；其他元件的模板也在 `infra/`，部署與回復程序見 [infra/README.md](infra/README.md)

行動版 App（Flutter iOS/Android）已停止維護並自 repo 移除，最後一版保存在 `mobile-v1.6.1` tag。

## 規則寫在哪裡

- **整個 repo 的規則**寫在這份 `AGENTS.md`，Claude Code、Antigravity 與 Codex 共用。根目錄的 `CLAUDE.md` 只匯入這份檔案，不要把專案規則寫進去。
- **單一元件的規則**寫在該元件的 `CLAUDE.md`。修改某個元件之前，先讀它的 `CLAUDE.md`：`apps/backend/`、`apps/backend-go/`、`apps/web/` 各有一份，有些工具不會自動載入子資料夾的規則。
- 開頭的 Spectra 區塊由 `spectra update` 產生，不要手動修改。

## 產品、設計與安全原則

提案、實作或審查需要取捨時，以這裡為準；細節以連結的文件與規格為準。

- **產品**：讓使用者不必安裝，就能取得一篇公開 Naver Blog 文章的照片。只處理看得到的公開文章，不繞過登入或權限。
- **隱私**：
  - 只保留完成任務需要的資料，任務與打包檔以 S3 到期規則清除。隱私政策要如實描述實際做法，改變蒐集、保存或第三方服務時同一個 PR 一起更新（規則見 `openspec/specs/web-privacy-policy/spec.md`）。
  - 只有使用者開啟「使用 AI 解析」時才把資料送到 Anthropic，而且只送隱私政策列出的候選圖片文字特徵，不送文章網址、整篇正文與圖片檔案。
- **設計**：四種語言與亮暗主題要一起完成；優先用瀏覽器原生元件；錯誤訊息用使用者看得懂的白話，技術原因只寫進紀錄。
- **安全**：下面是不能直接信任的來源，以及對應的保護，新增或修改功能時不可繞過或放寬：
  - 使用者送來的網址，以及 Naver 回傳的內容與重新導向：程式下載文章或照片時只連核准的主機，重新導向的目的地也要檢查。
  - AI 模型的輸出：當成資料檢查後才使用。
  - PR 的程式碼：執行它的 job 拿不到 AWS 權限；有寫入權限的 GitHub token 只交給需要它的步驟，預設不留在 checkout 裡，例外是要把格式修正推回 PR 的自動修正 job；正式部署只接受 `main` 上的 commit。能合併到 `main` 就等同擁有帳戶管理權限（見 [infra/README.md](infra/README.md) 的「信任假設與已接受的殘餘風險」），所以 IAM 與 workflow 的變更要以這個前提審查。
  - repo 與紀錄都當成公開的：不寫帳號 ID、測試 API 的 ID 與網址、secret 或使用者送來的內容。

## 共用開發規範

### 程式碼註解與 log 語言

所有程式碼註解、docstring、log 訊息、錯誤訊息一律以**正體中文**撰寫，使用連 PM 或新手也能理解的白話說明，避免過度技術術語。

每個宣告的識別字（函式內的區域變數除外）都要有自己的說明，不能用一段話同時說明兩個以上的識別字；群組上方只寫整體用途。所有程式都適用（不分是否匯出），包括測試裡的替身：

- Go：每個常數、變數、函式、型別與方法，以及 struct 的每個欄位、interface 的每個 method，上方各一則註解。
- Python：每個模組層級的常數、函式、類別，以及類別的每個方法，各自有註解或 docstring（函式裡定義的函式和區域變數一樣不必另外說明）；類別的成員（enum 成員、dataclass 欄位、類別屬性）各自在上方寫 `#` 註解，不能只列在類別 docstring 的 `Attributes:` 裡。
- TypeScript：每個常數、變數、函式（含 React 元件與 hook）、型別、class，以及 class 的每個方法與屬性、enum 的每個成員、interface 與 type 的每個欄位，上方各一則 `/** */` 註解。

只有 `//go:embed`、`# spectra-scenario:` 這類給工具看的標記不算說明。看守測試會列出缺漏：Go 是 `apps/backend-go` 與 `infra/contract` 的 `identifier_comments_test.go`，Python 是 `apps/backend/tests/test_identifier_comments.py`，Web 是 `apps/web/src/__tests__/identifier-comments.test.ts`。一則註解同時說明兩個名稱的寫法測試抓不到，要靠審查。

### Commit 與 PR 標題

使用正體中文撰寫 Conventional Commits：`<type>(<scope>): <描述>`，body 使用列點格式。

### 和使用者的溝通與等待

- **一律用正體中文**：回覆、進度回報、詢問、PR 與審查留言都是，技術名詞、識別字、指令與檔名保留原文。對話內容被摘要後接續工作的第一則回覆，以及轉述英文的工具輸出時，送出前再確認一次語言。
- **不要自行加上等待**：不設「連續幾天」這類觀察期，CI 的 PR AI Review（LKAIKit）還沒跑完時可以繼續下一步，包括合併；但合併前已經出來的意見，仍要照「程式碼審查」一節處理；合併後才出來的，要修的另開 PR 修正，並回報使用者。步驟本身的依賴仍要等，例如必要的 CI 檢查，或部署完成後才能做的確認。確實需要觀察時，寫清楚理由與代價，先問使用者。

### 程式碼審查

根目錄的 `REVIEW.md` 是 Claude Code `/code-review` 的審查指示，讀的是 `origin/main` 上的版本，所以修改要合併並 `git fetch` 之後才生效。CI 的 PR AI Review（LKAIKit）不讀這個檔案，它的提示詞在 `.github/scripts/ai-review/prompts.mjs`。

- **每次開 PR 都要審查**：開完 PR 就執行一次 `/code-review <等級>`，只改文件的 PR 也一樣。合併前必須跑完，並依下方「要修的意見」處理。等級依 PR 內容決定，符合多項時取最高的，並在回報時寫明選了哪一級與理由：
  - `low`：只改措辭、排版或註解，不改變規則、指令與數值。
  - `medium`：改到規則或操作步驟的文件、測試、開發工具，或單一元件內影響範圍小的修正。
  - `high`：新功能、行為或 API 變更、執行時依賴升級，或跨元件的改動。
  - `xhigh`：部署與發版流程、CloudFormation 與權限、secret、資料刪除或覆蓋、並行與重試。
  - `max` 與 `ultra` 只在使用者指定時使用。
- **AI 審查失敗**：LKAIKit 可能因為 API Key 額度用完而失敗，不能當成唯一的審查；log 寫「已達到用量上限」時不必重跑。
- **兩邊的 🟡 意思不同**：`/code-review` 的 🟡 是 Nit，不必在合併前修正；LKAIKit 的 🟡 是「建議修正」，合併前已經出來的會擋住合併。
- **要修的意見**：`/code-review` 的 Important、LKAIKit 的 🔴 與 🟡，以及兩邊指出文件寫錯事實的意見。
- **可選的意見由你判斷**：其他意見（例如 `/code-review` 的 Nit、LKAIKit 的 🟢）值得改的，和要修的意見放在同一次推送；不改的，在最後回報時各用一句話說明理由。不為它們停下來問，也不為它們另外推送；這一輪沒有要修的意見時，只在回報中說明。
- **需要再審一輪時只審新的差異**：例如 `/code-review <等級> <上次審查的 commit>..HEAD`，等級依新的差異決定。修正改到規則、指令、數值或程式行為時要再審一輪，只改措辭或排版時不必。同一個 PR 審滿三輪還有要修的意見時，停下來向使用者回報，先檢討做法再繼續。

### 合併 PR

- **合併前的條件**（不論有沒有事先授權）：`/code-review` 跑完，已經出來的要修意見都處理好，最新 commit 觸發的 CI 全部跑完並通過。CI 要自己查，不能只看 GitHub 准不准合併。PR AI Review（LKAIKit）除外：不必等它跑完，因為額度用完而失敗也不影響合併，但它已經出來的 🔴 與 🟡 仍要處理。
- **事先授權只涵蓋下列內容**：使用者交代任務時說「審查沒問題就直接合併」這類話，而且整個 PR 只有下列內容時，條件成立就直接合併，再回報結果。只對這個任務有效，不沿用到下一個任務。
  - 給人看的文件（例如各層的 `README.md`）與 `openspec/`。規範 agent 行為的檔案不算：`AGENTS.md`、`CLAUDE.md`、`REVIEW.md`、`.claude/`、`.agents/` 與 `openspec/config.yaml`。
  - 新增或修改測試檔；刪除或略過測試、放寬檢查，以及改測試設定或 CI workflow 都不算。
- **其他 PR 都要使用者同意才合併**，除非使用者授權時明講包含它，例如「合併並部署」。PR 可以合併了才問，而且只問一次；問過之後又推送修正時不必重問，但使用者同意後，要先確認最新的 commit 仍符合條件；做法和問的時候說的不同時，要重新問。

### 驗證在 Dev Container 內執行

backend 與 backend-go 的測試、lint 與格式檢查都在 repo 的 Dev Container（`.devcontainer/`）裡執行，不在 macOS 本機直接跑，指令見各元件的 CLAUDE.md。例外是 `cfn-lint` 與 Docker 指令：Dev Container 不保證提供，在主機執行（見 `infra/README.md`）。Python 在容器內使用 `containerEnv` 的 `UV_PROJECT_ENVIRONMENT` 指定的環境，不能用到 `apps/backend/.venv`：那是本機 macOS 建立、經掛載共用的，容器內的 uv 用到它會換成 Linux 版，本機就不能再用。

雲端 session（例如 Claude Code on the web）本身就是隔離的 Linux 環境，不必另外啟動這個 Dev Container，直接在裡面執行各元件 CLAUDE.md 的指令，包括寫明要在主機執行的 `cfn-lint` 與 Docker 指令。元件文件寫「在 Dev Container 內」或「在主機」時，雲端以這一段為準：

- **uv**：版本必須等於 `apps/backend/pyproject.toml` 的 `required-version`。不符時，在 `apps/backend` 以外的目錄執行 `UV_TOOL_BIN_DIR=<暫存目錄> uv tool install uv==<版本>`，再把那個目錄放到 `PATH` 最前面。
- **Python 虛擬環境**：雲端的檔案沒有和 macOS 共用，可以直接使用預設的 `apps/backend/.venv`，不必設定 `UV_PROJECT_ENVIRONMENT`。
- **Go**：滿足 `go.mod` 的 `go` 那一行要求的最低版本即可，不必和 `toolchain` 那一行完全相同。本機版本低於 `toolchain` 時，`go` 預設會自動下載並改用那個版本，讓它下載即可；下載失敗、但本機版本已滿足 `go` 那一行時，在指令前加上 `GOTOOLCHAIN=local`，直接用本機版本執行，並在回報中寫明實際使用的 Go 版本和 `toolchain` 不同，CI 的結果可能不一樣。
- **其他工具**：版本要符合 `.devcontainer/` 與各元件的設定。
- **Docker**：可能已安裝但服務沒有啟動，要先啟動才能使用。
- **做不到時**：工具裝不起來、版本不符或指令無法執行時，照實回報哪些沒有驗證，不改用不符合要求的版本，也不修改版本設定。

### 版號管理與發布流程

改了某個元件的**部署內容**（範圍見下文與各元件的 CLAUDE.md）就要 bump 該元件的 version 檔案，沒改到就不 bump；屬於部署內容的檔案即使只改註解也算改到，要 bump patch（測試檔不在部署內容裡，只改測試的註解不必）。只改 `.github/` 底下的 workflow、action、script 或 `.github/lkai.json`、看守它們的測試，或只改不屬於部署內容的文件（例如根目錄的 `AGENTS.md`、各元件的 `CLAUDE.md`、`apps/backend/README.md`、`infra/README.md`）時，各元件都不 bump：CD 不會執行，或執行後以 notice 略過。

bump 幾號遵循 semver：

- **Minor**（`1.5.0 → 1.6.0`）：對使用者可見的新功能或行為變更，例如新畫面、新 API、行為調整。
- **Patch**（`1.5.0 → 1.5.1`）：Bug 修正，以及沒有改變使用者可見功能的改動，例如開發者工具、自動化腳本、lint/format 規則、建置設定與依賴升級。版號層級和要不要走 Spectra 是兩回事：執行時依賴與基底映像的升級即使只 bump patch，仍要走 Spectra（見下文）。
- **Major**：API 破壞性變更。

版號的基準是 `main` 上的版號（先 `git fetch origin`，再看 `git show origin/main:<version 檔案>`）：同一個 PR 不論累積幾次改動，最多只比 `main` 多跳一次。`main` 的版號還沒有 tag 時，這次需要的層級不高於當初那次 bump 就沿用同一個版號（見下方「同一個版號的修正」）；需要更高一級時，從最新的 tag 往上跳到那一級（例如 `main` 上還沒 tag 的 1.5.1 是 bug 修正，這次是新功能，就改成 1.6.0）。

| 元件       | version 檔案                  | Tag 格式                | 未 bump 時的 CD 行為       |
|------------|-------------------------------|-------------------------|----------------------------|
| backend    | `apps/backend/pyproject.toml` | `backend-v<version>`    | Skip（notice）             |
| backend-go | `apps/backend-go/VERSION`     | `backend-go-v<version>` | Skip（notice）             |
| platform   | `infra/platform/VERSION`      | `platform-v<version>`   | Skip（notice）             |
| web        | `apps/web/package.json`       | `web-v<version>`        | Skip（notice），不部署網站 |

`<version>` 為 semver 三段。CD workflow 會依此產生對應 tag 與 GitHub Release。web 的 CD 先部署網站（上傳到 S3，由 CloudFront 提供）才建立 tag，所以任何 Web 修改（`apps/web` 的部署內容，不含測試、`CLAUDE.md` 與 `.env.example`）都要 bump 才會上線，沒 bump 時網站不會更新。

同一個版號的修正（四條發版線都適用：backend、backend-go、platform 的建置前比對在 `.github/workflows/deploy-component.yml`；web 的建置前比對在 `.github/workflows/web-cd.yml` 的 `version` job，步驟和 `deploy-component.yml` 的 `build` job 逐字相同；四條線建立 tag 之前的比對都在 `.github/workflows/release-component.yml`。web 沒有 stack，所以下文的「部署內容」對 web 是網站的檔案，「部署」是部署網站）：版號已有 tag 時，部署內容（模板、正式參數檔與映像的原始碼；web 是 `apps/web` 底下會進到建置結果的檔案）的修正要再 bump 才會部署，略過的 CD run 會以 warning 列出還沒部署的檔案；版號還沒有 tag 時沿用同一個版號，會由改了部署內容的較新 commit 的 CD run 部署，較舊 commit 的 run 最晚在建立 tag 之前因部署內容和 `main` 不同而失敗；只有在較舊 commit 的 run 建立 tag 前的最後一次比對之後才合併的修正，會被略過並以 warning 列出，這時要再 bump（細節見 `infra/README.md` 的「Backend CD」與「Web CD」）。

backend 改版號請在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`）：`uv.lock` 也記錄了專案本身的版號，只改 `pyproject.toml` 會讓 CI 的 `uv sync --locked` 失敗；手動改了就接著執行 `uv lock`。

### 鐵的紀律：Spectra SDD 工作流

會改變行為的改動都要走 `propose → apply ⇄ ingest → archive` 流程：新功能、行為調整、bug 修正，API、CloudFormation 模板與參數檔的變更，CI 的觸發條件、部署或閘門行為的變更，以及正式環境執行時用到的依賴（例如 Playwright、boto3、React）與 Dockerfile 基底映像的升級。使用者要求這類改動時，即使沒提到 Spectra，也直接用 `spectra-propose` 這個 skill 起草 proposal，給使用者看過之後才 apply；使用者明確說不用走 Spectra 時照辦。開頭的 Spectra 區塊與 skill 說明寫的是「使用者明確要求時才用」，和本節不同時以本節為準。

以下改動可以不走 Spectra 直接改（改到部署內容時，仍要照上面的規則 bump）：

- 只改文件與註解（README、AGENTS.md、CLAUDE.md、程式註解）
- 只新增或修改測試
- 開發工具與建置工具（Dev Container、lint/format 規則本身、只在開發時用的依賴、uv 這類建置工具的版本）

proposal、design、spec 與 tasks 一律以正體中文撰寫。Spectra skill 寫的「specs are always English」不適用於這個專案，spec 的寫法見 `openspec/config.yaml` 的 `rules`。

建立 change 時，若 `openspec/specs/` 已有相關 spec，須在 proposal 的 Modified Capabilities 中自動關聯，確保 archive 時 delta spec 能同步回主 spec。詳細工具用法請參考頂部 Spectra 區塊。

**封存後要補回 `@trace`**：`spectra archive` 會把被修改的需求的 `@trace` 換成只有這次 change 的檔案。提交前，把每個被修改的需求的 `code:` 與 `tests:` 和 `git show origin/main:<spec 路徑>` 的同一個需求取聯集，去掉已經不存在的路徑；`source` 與 `updated` 保留新值。多個 change 一起封存時，工具會把期間所有改過的檔案寫進每個需求，這時不用工具的清單，改用封存前的清單加上該 change 的 proposal 在 Impact 列出的檔案。
