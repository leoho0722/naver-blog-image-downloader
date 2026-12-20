## Context

`release-component.yml` 的 release job 在建立 tag 之前執行 `Verify deployed content still matches main before release`（`block-stale-same-version-release` / release job 建立 tag 前再比對一次）。它以 `RUN_ATTEMPT`（這次 release 的執行次數）和 `DEPLOY_RUN_ATTEMPT`（部署那次的執行次數）分辨「和部署同一次執行」與「只重跑了 release」：

- 同一次執行：同一條線的 run 在 concurrency group 裡依序執行，這次就是這個版號最後一次部署。`main` 改用新版號就建立 tag；版號相同就比對部署內容和 `main`。
- 只重跑 release 而 `main` 已改用新版號：以 `git rev-list --reverse HEAD..origin/main` 讀每個 commit 的版號，找出仍宣告同一個版號的最後一個 commit，部署內容和這次相同才建立 tag。

issue #133 與它的四則留言列出這種推斷判斷錯誤的情境（見 proposal 的四個情境），以及兩個相關的缺口：tag 已推送而 Release 建立失敗時重跑補不回（共用的 `./.github/actions/create-release` 直接執行 `git tag`、`git push` 與 `gh release create`，tag 已存在就失敗），與 `Get commits since last release tag` 可能選到 `HEAD` 之後較新的 tag。

這個 change 原本的草稿以部署前寫入的 GitHub Deployments 紀錄確認最後部署的 commit。擁有者在 2026-12-20 依 Fable 架構審查（1-2 節）改走較簡單的方向：四條發版線都不寫紀錄，只重跑 release 一律拒絕。草稿的決定與待辦在下面「改方向而取消的決定」逐一列出。

本次查證的現況（2026-12-20 讀過原始碼，唯讀查詢的結果取自 Fable 架構審查）：

- release job 的步驟依序是 `Validate release inputs`、`Checkout code`、`Verify commit is on main`、`Get commits since last release tag`、`Generate release notes`、`Verify deployed content still matches main before release`、`Create release`。`TestReleaseComponentWorkflowStepOrder` 固定順序；`TestBackendCDReleasesOnlyAfterDeploy` 要求 `Create release` 是最後一步；`TestDeployComponentWorkflowReleaseContentCheckPlacement` 要求比對步驟緊接在 `Generate release notes` 之後、`Create release` 緊接在比對步驟之後，並固定比對步驟的 env（含 `RUN_ATTEMPT` 與 `DEPLOY_RUN_ATTEMPT`）。
- `Validate release inputs` 要求 `deploy_run_attempt` 是正整數。release job 只有 `contents: write`，在 GitHub 託管的 macOS 映像 xcode-27（xcode-27-arm64，20261216.0451 內建 bash 3.2.57、gh 2.107.0、jq 1.8.2，映像會定期更新）執行，腳本只能用 bash 3.2 的語法；映像目前內建 `jq`，但新步驟只讀第一行的狀態碼、不解析 JSON，所以不用 `jq`，少一個依賴；`gh` 已在用（`create-release` 以它建立 Release）。
- 比對步驟裡「排除原因後重跑」的錯誤訊息（取不到 `main`、讀不到版號、比對指令失敗）都要求在 run 頁面選「Re-run failed jobs」。
- 呼叫端傳入的 `deploy_run_attempt`：`deploy-component.yml` 取自 deploy job 的輸出 `run_attempt`，`web-cd.yml` 取自 `pages` job 的輸出。GitHub 文件寫明「Jobs that aren't included keep their outputs from the previous attempt」，`github.run_id` 重跑時不變，重跑只限初次執行後 30 天內。
- deploy job 的映像推送遇到 ECR 已有同一個標籤就沿用它的 digest，`Update production stacks` 帶 `--no-fail-on-empty-changeset`：對同一個 commit「Re-run all jobs」時，正式環境的更新是空的。
- 歷史紀錄（Fable 以唯讀查詢統計）：四條 CD 共 163 次 run，release job 只失敗過一次（Platform CD，2026-12-18，`Generate release notes`），以「Re-run all jobs」解決；沒有任何一次只重跑 release。
- `infra/README.md` 已在其他情況接受「`main` 已改用新版號時，舊版號不會有 tag 與 Release」（版號不是 `main` 宣告的版號時失敗、步驟拒絕建立 tag 時、Web 的「沒有 tag」）。
- 唯讀實測（Fable 審查，本機 gh 2.108.0）：`gh api --include` 查不存在的 Release 時結束碼是 1，標準輸出第一行是 `HTTP/2.0 404 Not Found`、最後是 JSON，標準錯誤是 `gh: Not Found (HTTP 404)`；目前 80 個 release tag 都不是 annotated tag（`git ls-remote` 沒有 `^{}` 行）。
- `infra/README.md`「Web CD」的「已有 tag、缺 Release」一項（`02-align-web-delivery-pipeline` 寫入）說明這時重跑會因 tag 已存在而略過，改以人工 `gh release create --verify-tag` 補建。

這個 change 排在 `01-share-main-snapshot-in-deploy-gates` 與 `02-cover-missed-deploy-inputs` 之後實作。01 是檔案順序上的依賴：01 不改 `release-component.yml`，但兩者都改 `skip_steps_behavior_test.go` 的 `repoFixture`。02 是 spec 層級的依賴，見 Risks。

## Goals / Non-Goals

**Goals:**

- 只重跑 release 時，release 不再自行推斷這個版號最後部署的是哪個 commit：沒有 tag 就一律拒絕，要求「Re-run all jobs」重新通過所有關卡。
- tag 已在這次的 commit 而 Release 缺少時，只重跑 release 會自動補上 Release，不移動 tag，也不被上一條拒絕擋下。
- Release Notes 的起點只從 `HEAD` 追溯得到的 tag 之中選。

**Non-Goals:**

- 不改變部署前的版號關卡、部署內容比對與略過時的報告。
- 不留任何部署紀錄，也不讀 AWS 或 GitHub Pages 的實際狀態。
- 不讓 `main` 已改用新版號時的舊版號補上 tag。
- 不改 Web 的重跑方式與 `deploy-component.yml`、`deploy-pages.yml`、`web-cd.yml` 的介面。
- 不把建立新 tag 的共用 action `create-release` 改寫或搬進 workflow：它仍從被部署的 commit 載入（既有的例外），只有「替既有 tag 補 Release」另寫一個步驟。
- 不升版：只改 workflow、合約測試與文件。

## Decisions

### 只重跑 release 一律拒絕

**Supersedes**: block-stale-same-version-release / release job 建立 tag 前再比對一次

被取代的決定在 `main` 改用新版號而只重跑了 release 時，掃描 `HEAD..origin/main` 推斷這個版號最後部署的 commit，並在其他可重跑的失敗要求「Re-run failed jobs」。這次改的部分：

- release 不是和部署同一次執行時（`RUN_ATTEMPT` 不等於 `DEPLOY_RUN_ATTEMPT`），不論 `main` 有沒有換版號都直接失敗，不建立 tag 與 Release。判斷移到獨立的新步驟（見「拒絕只重跑的判斷放在獨立步驟，排在撰寫 Release Notes 之前」）。
- 比對步驟整段移除 `git rev-list` 的歷史掃描，也移除只為它存在的 `RUN_ATTEMPT` 與 `DEPLOY_RUN_ATTEMPT`：比對步驟只會在通過拒絕判斷之後執行，那時一定是同一次執行，`main` 改用新版號就照常建立 tag。
- 比對步驟裡可重跑的錯誤（取不到 `main`、讀不到版號、比對指令失敗）改成要求「Re-run all jobs」：只重跑 release 會被拒絕。

理由：歷史掃描是 issue #133 四個情境裡兩個判斷錯誤的來源，又只在 163 次 run 都沒有走過的路徑上執行。拒絕之後由「Re-run all jobs」重新跑版號與部署內容的關卡，關卡已經處理同一個版號被取代、`main` 改用新版號這些情況（見情境表）。issue 第四輪的兩個建議（沿 `main` 的第一父系走、讀不到版號時回報無法確認）都是針對這段掃描，掃描移除之後不再需要。

被取代的決定其餘的部分不變，在這裡重述：比對步驟排在 `Create release` 的前一步；先重新取得 `origin/main`，再以和 build、deploy 逐字相同的 `read_version` 讀版號；版號不同而在同一次執行時照常建立 tag；版號相同時比對部署內容，不同就失敗、要求不要重跑，相同就建立 tag；只用 bash 3.2 的語法；錯誤訊息不要求和 build、deploy 的比對步驟逐字相同。

### 拒絕只重跑的判斷放在獨立步驟，排在撰寫 Release Notes 之前

新增步驟 `Refuse a re-run of only the release`，排在 `Check existing release tag` 之後、`Get commits since last release tag` 之前：

- env：`RUN_ATTEMPT`（`github.run_attempt`）、`DEPLOY_RUN_ATTEMPT`（`inputs.deploy_run_attempt`）、`HEAD_SHA`（`github.event.workflow_run.head_sha`）、`TAG`（`inputs.tag`）。run 的網址由 runner 提供的 `GITHUB_SERVER_URL`、`GITHUB_REPOSITORY` 與 `GITHUB_RUN_ID` 組成，不放進步驟 env。
- 兩個執行次數相同：輸出一行一般文字（和部署在同一次執行），以 0 結束。
- 不同：輸出一行 `::error::`，以 1 結束（訊息內容見「拒絕時寫出部署的 commit 與 run，不新增手動補 tag 的路徑」）。
- 不呼叫 `gh`、不需要 `GH_TOKEN`，只用 bash 3.2 的語法。

理由：注定被拒絕的重跑不用先花數分鐘跑 LKAI 撰寫 Release Notes；既有的比對步驟只刪掉掃描，比現在簡單，既有的行為測試只要拿掉兩個執行次數的環境變數；「同一次執行不做額外判斷」從結構上就成立。同一條線的 run 由 concurrency group 序列化，判斷只比較兩個在 job 開始時就確定的數字，不受等待時間影響。

考慮過的做法：把判斷留在比對步驟裡（原本的位置）。不採用：比對步驟排在 `Generate release notes` 之後，注定被拒絕的重跑仍會先跑完 LKAI，而且判斷和 `main` 的狀態無關，卻和內容比對綁在同一段腳本。

### 拒絕時寫出部署的 commit 與 run，不新增手動補 tag 的路徑

拒絕的錯誤訊息是一行，依序寫出：

- 這次只重跑了 release（release 是第幾次執行、部署是第幾次執行），release 不自行判斷這個版號最後部署的是哪個 commit，所以不建立 tag 與 Release。
- 部署的 commit（`HEAD_SHA`）與部署的 run 的網址（`${GITHUB_SERVER_URL}/${GITHUB_REPOSITORY}/actions/runs/${GITHUB_RUN_ID}`）、部署是第幾次執行：run 頁面標示的 commit 可能是 `main` 較新的 commit，維運者從 SHA 找不到 run（`infra/README.md`「Backend CD」的核對步驟已寫明這一點）。
- 請在這個 run 頁面選「Re-run all jobs」：版號與部署內容的關卡會重新判斷，通過時那次執行會重新部署相同的內容並建立 tag。
- `main` 已改用新的版號時關卡會失敗，舊版號不會有 tag 與 Release，這是預期的結果，不要自行補 tag。

`infra/README.md` 維持「不要自行補 tag」的規則。tag 已存在時只補 Release 的功能，理論上讓「手動在部署的 commit 推 tag，再只重跑 release」也能補上 LKAI 撰寫的 Release；文件不新增這條路徑：手動推 tag 會繞過版號與部署內容的關卡，判斷 tag 該建在哪個 commit 正是這個 change 交給關卡的事。

### tag 已存在時只補 Release

release job 在 `Verify commit is on main` 之後新增步驟 `Check existing release tag`（`id: existing`），輸出 `state`：

- 以 `git ls-remote --exit-code origin "refs/tags/${TAG}" "refs/tags/${TAG}^{}"` 查遠端的 tag。結束碼 2 是沒有這個 tag；其他非零值是讀取失敗。annotated tag 會多一行 `^{}`，取 tag 指向的 commit 時優先取那一行，沒有才取 tag 本身那一行（人工補建的 tag 可能是 annotated；目前的 tag 都不是）。
- 遠端沒有這個 tag：`new`，照常走拒絕判斷、Release Notes、比對與 `Create release`。
- tag 指向 `HEAD`：以 `gh api --include "repos/${GITHUB_REPOSITORY}/releases/tags/${TAG}"` 查 Release，以標準輸出第一行的 HTTP 狀態碼分辨（依審查的實測，404 時結束碼是 1、第一行是 `HTTP/2.0 404 Not Found`；任務 0.2 在 runner 的 gh 版本上再確認）：
  - 404：Release 不存在，`backfill`。拒絕判斷與比對都略過（tag 已經把這個版號固定在這次的 commit，同版號較新的 run 都會因 tag 存在而略過並以 warning 列出差異），照常產生 Release Notes，再由新步驟 `Create release for existing tag` 以 `gh release create "$TAG" --verify-tag --title "<元件名稱> v<版號>" --notes-file <Release Notes>` 補建；`--verify-tag` 讓 tag 不存在時直接失敗，不會另外建立 tag。
  - 200：Release 已存在，`done`，輸出一行一般文字說明已發布，其餘步驟都略過，job 成功。
  - 其他（網路、權限、伺服器錯誤）或讀不到狀態列：一行 `::error::`，說明排除原因後選「Re-run failed jobs」重新檢查（此時已確認 tag 指向這次部署的 commit），以 1 結束。
- tag 指向其他 commit：`::error::` 寫出 tag 指向的 commit，說明不移動 tag、不建立 Release，以 1 結束。
- 讀不到遠端 tag：一行 `::error::`，說明排除原因後先確認 tag 是否存在，已存在時選「Re-run failed jobs」、不存在時改選「Re-run all jobs」，以 1 結束。
- 步驟的 env：`TAG`、`HEAD_SHA`、`GH_TOKEN: ${{ github.token }}`。`contents: write` 已足夠讀取與建立 Release，不新增權限。

後面步驟的 `if` 以 `steps.existing.outputs.state` 判斷，空值或未知值一律走嚴格的那一邊（完整路徑）：

| 步驟 | 執行條件 |
| --- | --- |
| `Refuse a re-run of only the release` | 不是 `backfill` 也不是 `done` |
| `Get commits since last release tag`、`Generate release notes` | 不是 `done` |
| `Create release for existing tag` | 是 `backfill` |
| `Verify deployed content still matches main before release`、`Create release` | 不是 `backfill` 也不是 `done` |

`Create release for existing tag` 排在 `Generate release notes` 之後、比對步驟之前，`Create release` 仍緊接在比對步驟之後、是最後一步：比對到建立 tag 之間不多任何步驟（`TestDeployComponentWorkflowReleaseContentCheckPlacement` 守的時間窗不變），`TestBackendCDReleasesOnlyAfterDeploy` 的「最後一步」規定也不變。`Create release for existing tag` 寫在 workflow 裡，從 `main` 載入，不經過被部署 commit 的 action。

考慮過的做法：讓 `create-release` 自己處理 tag 已存在。不採用：它從被部署的 commit 載入，修正只對這個 change 之後部署的 commit 生效；而且判斷 tag 指向哪個 commit 屬於發版的安全檢查，應該和其他檢查一樣來自 `main`。

### tag 已存在的處理先於只重跑的拒絕

`Check existing release tag` 排在 `Refuse a re-run of only the release` 之前，拒絕判斷只在 `state` 不是 `backfill` 也不是 `done` 時執行。tag 已經指向這次的 commit、只缺 Release 時，只重跑 release 也會補上 Release，不被拒絕擋下。

理由：這種情況「Re-run all jobs」永遠補不回 Release。重跑全部時，部署關卡（`deploy-component.yml` 的 build job、`web-cd.yml` 的 version job）看到 tag 已存在就略過，deploy 與 release 跟著不執行，所以補 Release 只能靠只重跑 release。tag 已存在時拒絕的理由也不成立：拒絕是為了不讓 release 自行判斷 tag 該建在哪個 commit，而 tag 已經在這次的 commit 上，`Create release for existing tag` 以 `--verify-tag` 補建，不建立、不移動 tag。

行為測試涵蓋這個順序：依 job 的步驟順序，以 `Check existing release tag` 實際輸出的 `state` 判斷後面每個步驟的 `if`，確認只重跑 release（`RUN_ATTEMPT` 是 2、`DEPLOY_RUN_ATTEMPT` 是 1）而 tag 指向 `HEAD`、Release 不存在時，拒絕的步驟被略過，`Create release for existing tag` 以 `--verify-tag` 補建（見「行為測試依內容分檔」）。

### Release Notes 的起點只從 HEAD 追溯得到的 tag 選

`Get commits since last release tag` 的候選 tag 改成 `git tag --list "${TAG_PREFIX}*" --merged HEAD --sort=-version:refname`，再排除這次的 tag。較新版號的 tag 在 `HEAD` 之後，不會被選到；`backfill` 時這次的 tag 本身在 `HEAD` 上，由排除規則去掉。

### Web 維持現狀

`deploy-pages.yml` 與 `web-cd.yml` 的介面、job 結構與權限都不變；`02-align-web-delivery-pipeline` 的決定都仍然有效，這個 change 不取代它們。Web 的 release 也走 `release-component.yml`，所以：

- 只有 release 失敗而沒有 tag 時，只重跑 release 會被拒絕；文件照舊要求「Re-run all jobs」。拿不到 `pages` 的輸出時，`Validate release inputs` 照舊在拒絕判斷之前失敗，結果相同（不建立 tag）。
- tag 已存在、只缺 Release 時，只重跑 release 會補上 Release。`02-align-web-delivery-pipeline` / 部署 Pages 前確認版號關卡來自同一次執行的「一律建議 Re-run all jobs」說的是 release 失敗而沒有 tag 的情況，tag 已存在的情況原本就另外寫成人工補建；這裡只把那一項的做法改成「先選 Re-run failed jobs，`Validate release inputs` 因拿不到執行次數而失敗時才人工補建」，不改「一律」的範圍。

### 不新增權限

release job 仍只有 `contents: write`，`deploy-component.yml` 與 `web-cd.yml` 呼叫 release 的 job 也不變。`gh api` 讀 Release 與 `gh release create` 補建都在 `contents: write` 的範圍內（`create-release` 已這樣用）。`deploy_run_attempt` 仍是必填的正整數，`Validate release inputs` 不改。`01-share-release-workflow` / release-component.yml 的介面（九個輸入、四個 secret、權限、來源條件、輸入檢查）都不變，所以不取代它。

`GH_TOKEN` 只給需要的兩個步驟（`Check existing release tag`、`Create release for existing tag`）。

### 行為測試依內容分檔

- `infra/contract/workflows/release_existing_tag_behavior_test.go`（`TestReleaseExistingTag*`）：在暫存目錄放一個 `gh` 替身並放在 `PATH` 最前面，依案例回傳 `--include` 格式的輸出（狀態列、標頭、JSON）、結束碼與標準錯誤，並把收到的參數記到檔案；以臨時 repo（`repoFixture`，執行輔助函式要能接受額外的 `PATH` 前綴）實際執行 `Check existing release tag` 與 `Create release for existing tag`。也包含步驟順序的模擬：依 job 的步驟順序，以 `Check existing release tag` 實際輸出的 `state` 判斷後面每個步驟的 `if`（只支援這些步驟用到的 `steps.existing.outputs.state` 比較與 `&&`，遇到其他寫法就讓測試失敗），實際執行判斷為要執行的 shell 步驟。
- `infra/contract/workflows/release_rerun_behavior_test.go`（`TestReleaseRerun*`）：實際執行 `Refuse a re-run of only the release`，不需要 `gh` 替身。
- `infra/contract/workflows/release_notes_start_behavior_test.go`（`TestReleaseNotesStart*`）：以臨時 repo 實際執行 `Get commits since last release tag`。
- `content_check_behavior_test.go`：只刪掉歷史掃描的測試，並從比對步驟的環境拿掉兩個執行次數。

步驟宣告的 env 與測試給的 env 鍵必須相同（沿用現有規則）；`GITHUB_REPOSITORY`、`GITHUB_SERVER_URL`、`GITHUB_RUN_ID`、`RUNNER_TEMP` 這類 runner 提供的變數放在基本環境，不放進步驟 env。新腳本都在 macOS 的 `/bin/bash`（3.2）上實跑一次，因為合約測試在 Linux 的 bash 5 執行，看不出 3.2 的差異。

## Implementation Contract

**行為**

- release 開始時先查遠端的 release tag：指向 `HEAD` 而 Release 不存在（404）時只補建 Release；Release 已存在時不做變更並成功；指向其他 commit 時失敗並寫出那個 commit；讀不到遠端 tag 時失敗並要求排除原因後先確認 tag 是否存在（已存在選「Re-run failed jobs」、不存在改選「Re-run all jobs」）；讀不到 Release 時（已確認 tag 指向 `HEAD`）失敗並要求排除原因後選「Re-run failed jobs」。tag 存在時不執行拒絕判斷、內容比對與 `Create release`。
- tag 不存在而 `RUN_ATTEMPT` 不等於 `DEPLOY_RUN_ATTEMPT`：在撰寫 Release Notes 之前失敗，不建立 tag 與 Release，一行 `::error::` 寫出部署的 commit、run 的網址、部署是第幾次執行，要求「Re-run all jobs」，並說明 `main` 已改用新版號時舊版號不會有 tag 是預期的結果。
- 同一次執行：拒絕步驟輸出一行一般文字；比對步驟不掃描歷史，`main` 版號不同就建立 tag，相同就比對部署內容；可重跑的錯誤要求「Re-run all jobs」。
- Release Notes 的範圍是 `HEAD` 追溯得到、同前綴、版號最大的 tag（排除這次的 tag）到 `HEAD`。

**介面**

- 新步驟：`Check existing release tag`（`id: existing`，輸出 `state` 為 `new`、`backfill` 或 `done`）；`Refuse a re-run of only the release`；`Create release for existing tag`。
- release job 的步驟依序是 `Validate release inputs`、`Checkout code`、`Verify commit is on main`、`Check existing release tag`、`Refuse a re-run of only the release`、`Get commits since last release tag`、`Generate release notes`、`Create release for existing tag`、`Verify deployed content still matches main before release`、`Create release`。
- 各步驟的 `if` 如「tag 已存在時只補 Release」的表格。
- 比對步驟的 env 少了 `RUN_ATTEMPT` 與 `DEPLOY_RUN_ATTEMPT`。
- 輸入、secret、權限、呼叫端的 `with` 都不變。

**驗收**

- 行為測試（`release_existing_tag_behavior_test.go`、`release_rerun_behavior_test.go`、`release_notes_start_behavior_test.go`、`content_check_behavior_test.go`）以 `// spectra-scenario:` 標註，涵蓋 delta spec 的每個情境；`spectra coverage <change>` 沒有缺測試的情境。
- 看守測試確認：步驟順序與各步驟的 `if`；`GH_TOKEN` 只出現在兩個新步驟；拒絕步驟與 `Check existing release tag` 只用 bash 3.2 的語法；release job 的權限仍只有 `contents: write`、沒有 `id-token`、沒有 AWS 步驟。
- 容器內 `(cd infra/contract && gofmt -l . && go vet ./... && go test -race -count=1 ./...)` 通過；兩個新的 shell 步驟在 macOS 的 `/bin/bash` 實跑一次。
- 合併之後，第一次正常發版成功（tag 與 Release 都建立），`main` 的 workflow 沒有退步。只重跑 release 的拒絕訊息由行為測試涵蓋，不在正式環境演練。

**範圍**

- 在範圍內：`release-component.yml`、它的看守與行為測試、`infra/README.md`「Backend CD」「Web CD」的重跑與補發說明、`release-component.yml` 的檔頭。
- 不在範圍內：部署前的關卡、略過時的報告、`deploy-component.yml`、`deploy-pages.yml`、`web-cd.yml`（註解也不改；PR #214 依審查意見另外改了 `web-cd.yml` 檔頭的重跑說明註解，步驟與邏輯不變，因為原本「一律選 Re-run all jobs」與更新後的 `infra/README.md` 相反）、`create-release` 與 `generate-release-notes` 兩個共用 action、CI 的觸發路徑、AWS 資源、權限。

## 替代方案

**部署前寫 GitHub Deployments 紀錄：不採用。**

這是本 change 原本的草稿：版號與部署內容的關卡通過之後、開始更新 stack 或部署 GitHub Pages 之前，在專用的 `deployment-records` environment 建立一筆紀錄；只重跑 release 時讀最新的一筆，是這次的 commit 才建立 tag。Fable 架構審查確認它沒有會把 tag 建錯的漏洞，但擁有者選擇不採用，理由（審查 1-2 節）：

- 紀錄要保護的路徑從未發生：四條 CD 共 163 次 run，沒有一次只重跑 release；唯一一次 release 失敗以「Re-run all jobs」解決。
- 寫紀錄失敗會擋下四條線的部署：寫入端在合併後的第一次正式部署才會驗證，而 environment 會不會自動建立、建立者是誰都沒有文件可查。
- 維護成本橫跨四條線：三種新權限、兩份逐字相同的寫紀錄步驟、Pages 多一個 job 與輸入、讀取端的分頁與核對、測試用的 `gh` 替身，以及對 `02-align-web-delivery-pipeline` 三個決定的取代。
- 只換來一件事：`main` 已改用新版號時，舊版號仍能有 tag。這個結果 `infra/README.md` 已在其他情況接受。

其他紀錄來源（沿用 `environment:` 自動建立的部署、Actions artifact、git ref、讀 AWS 的實際狀態）在審查 1-1 節比較過，都比不留紀錄複雜，理由相同而不採用。

## 情境與結果

proposal 的四個情境在新做法下的結果（「重跑全部」是在那個 run 頁面選「Re-run all jobs」）：

| 情境 | 只重跑 release | 重跑全部 | spec 情境 |
| --- | --- | --- | --- |
| 1. A、B 同版號都已部署完成，兩次 release 都失敗；C 沿用版號、把部署內容還原成 A，C 的 run 還沒部署 | A 或 B 都被拒絕，不建立 tag | 重跑 A：`main`（C）版號相同、內容等於 A，關卡通過，重新部署 A 的內容（和 C 相同）並在 A 建立 tag，C 的 run 之後因 tag 存在而略過，正式環境是 A 也就是 C 的內容，結果正確。重跑 B：內容和 `main` 不同，在建置前失敗 | Refuse a re-run of only the release；Release normally in the same attempt as the deployment |
| 2. A 已部署而 release 失敗；B 同版號改了內容，在更新 stack 前被取消；C 升版 | A 被拒絕，不建立 tag | 重跑 A：版號不是 `main` 宣告的版號，在版號關卡失敗，舊版號沒有 tag 與 Release（預期的結果） | Refuse a re-run of only the release after main moved to a newer version |
| 3. tag 已推送、Release 建立失敗（不論同版號的 B 有沒有改內容） | `Check existing release tag` 判斷為 `backfill`，略過拒絕判斷與比對，補建 Release | 部署關卡看到 tag 已存在而略過，補不回 Release | Create the missing Release for a tag on the deployed commit（含 Example: A Release that failed after its tag was pushed） |
| 4. 較新版已發布之後才補發舊版，Release Notes 起點選到較新的 tag | 不受重跑方式影響：起點只從 `HEAD` 追溯得到的 tag 選 | 同左 | Start the release notes from an older tag when a newer version is already released |

另外兩種常見的情況：

| 情境 | 結果 | spec 情境 |
| --- | --- | --- |
| A 已部署、release 在撰寫 Release Notes 時失敗，`main` 沒有變 | 只重跑 release 被拒絕；重跑全部時重新部署（變更集為空、沿用映像），release 在同一次執行建立 A 的 tag | Refuse a re-run of only the release（含兩個 Example）；Release normally in the same attempt as the deployment |
| release 的可重跑錯誤（取不到 `main`、讀不到版號、比對指令失敗） | 錯誤要求「Re-run all jobs」，重新判斷後在同一次執行建立 tag | Release workflows deploy only the latest content of a version 的需求本文 |

## Risks / Trade-offs

- [`main` 已改用新版號時，舊版號沒有 tag 與 Release] → 和 `infra/README.md` 已接受的結果相同；錯誤訊息與文件寫明這是預期的結果、不要自行補 tag。
- [重跑全部會再跑一次建置與部署] → 對同一個 commit，映像沿用 ECR 既有的 digest、變更集為空，Web 會再部署一次相同的網站；多花的是建置與等待審核的時間。
- [重跑只限初次執行後 30 天內] → 超過時無法重跑；沒有 tag 的版號 bump 新版號發布，tag 已存在只缺 Release 時照 `infra/README.md` 以人工 `gh release create --verify-tag` 補建。
- [Web 只重跑 release 時拿不到 `pages` 的輸出] → GitHub 文件寫明沒有重跑的 job 保留上一次的輸出，所以預期拿得到；拿不到時 `Validate release inputs` 失敗、不建立任何東西。tag 已存在只缺 Release 時，改照人工流程補建。
- [`gh api --include` 的輸出格式隨 gh 版本不同] → 判斷只讀第一行的狀態碼；審查以 gh 2.108.0 實測，任務 0.2 在 runner 的 gh 版本上再確認，和設計不同時先以 `/spectra-ingest` 更新 artifact。讀不到狀態列時當成讀取失敗，不會誤判成 404。
- [舊的 run 重跑仍用歷史掃描] → 重跑沿用原本那次執行的 workflow 檔，這個 change 合併之前觸發的 run 仍是舊的行為；文件保留核對方式。
- [與 `02-cover-missed-deploy-inputs` 修改同一個需求] → 兩者都以 MODIFIED 改寫「Release workflows deploy only the latest content of a version」，封存時整段取代主 spec 的需求。本 change 只在那個需求裡改兩句（只重跑的交互參照、可重跑錯誤的做法）、加一句 tag 已存在的交互參照、刪掉一個情境，只重跑的規則放在新的 ADDED 需求，衝突面小。任務 0.1 要求 02 先封存、delta 已同步進主 spec，再以主 spec 的全文重新套用這幾處。

## Migration Plan

1. 合併之前確認 01 已合併、02 已合併並封存，四條線 `main` 目前宣告的版號都已有 tag（沒有等待補發的版號，切換時不必處理新舊兩種重跑行為）。
2. 合併之後，第一次正常發版確認 tag 與 Release 都建立。
3. 回復：revert 這個 change。revert 只影響之後觸發的 run；被新行為擋下的 run 重跑時仍沿用它原本的 workflow 檔，要重新觸發一個新的 CD run（例如重跑 CI，或 bump 版號）才會用到 revert 後的檔案。

## 改方向而取消的決定

以下是本 change 草稿的決定與擁有者先前的決定，都因 2026-12-20 改成「不寫部署紀錄，只重跑 release 一律拒絕」而取消，沒有實作過，不是已完成：

| 取消的決定 | 取消的原因與對應的新決定 |
| --- | --- |
| 部署紀錄放在 GitHub Deployments | 不寫紀錄；見「替代方案」 |
| 部署紀錄在開始更新之前寫入 | 同上 |
| 只寫一筆紀錄，不加部署狀態 | 同上 |
| Web 的紀錄由 deploy-pages.yml 另一個 job 寫入（原本取代 `02-align-web-delivery-pipeline` / Deploy Pages 改成只由 Web CD 呼叫的 reusable workflow） | Web 維持現狀，取代一併撤回；見「Web 維持現狀」 |
| Web CD 的 pages 與 release 多傳 tag 與權限（原本取代 `02-align-web-delivery-pipeline` / Web CD 的 job 結構：version → pages → release） | 同上 |
| 只重跑 Web 的 release 不再要求 Re-run all jobs（原本取代 `02-align-web-delivery-pipeline` / 部署 Pages 前確認版號關卡來自同一次執行） | 同上 |
| 只重跑 release 時以部署紀錄確認 | 改成「只重跑 release 一律拒絕」 |
| 拿不到部署那次的執行次數時改查紀錄（`deploy_run_attempt` 可以是空字串） | 維持必填的正整數；見「不新增權限」 |
| 紀錄的 run 必須屬於同一條 CD workflow（`actions: read`） | 沒有紀錄可核對 |
| Web 也寫部署紀錄 | 四條線都不寫紀錄 |
| 權限只給寫紀錄與讀紀錄的 job（原本取代 `01-share-release-workflow` / release-component.yml 的介面） | 不新增權限，取代一併撤回；見「不新增權限」 |
| 行為測試以 gh 替身執行步驟 | 改成「行為測試依內容分檔」，`gh` 替身只用在 tag 已存在的測試 |
| 擁有者決定：兩個寫紀錄的 deploy 端與呼叫它們的 job 給 `deployments: write`，release 給 `deployments: read` | 不寫紀錄，不再適用 |
| 擁有者決定：紀錄的 environment 用專用的 `deployment-records` | 同上 |
| 擁有者決定：Web 也寫部署紀錄 | 同上 |
| 待確認 (a)：release 與呼叫端加 `actions: read` | 同上 |
| 待確認 (b)：`deployments: write` 給 Pages 的 record job | 同上 |
| 待確認 (c)：寫了紀錄卻沒改到 stack 時舊版號拿不到自動 tag | 同上；新做法的對應代價見 Risks 第一項 |

擁有者先前的另一個決定不受影響：#134 的第二項（stack 改選既有參數檔）採用命名規則，由 `02-cover-missed-deploy-inputs` 實作。
