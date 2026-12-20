## Context

`block-stale-same-version-release`（#80，PR #131）讓部署前除了比對版號，也比對「部署內容」（模板、正式參數檔與映像來源；Web 是 `apps/web` 底下會進到網站的檔案）。現在的關卡（gate，部署前要通過的檢查）分布在三個地方：

| 關卡 | 版號步驟 | 內容步驟 | 取得 `main` 的次數 |
| --- | --- | --- | --- |
| `deploy-component.yml` 的 build job | `Extract version and check release tag` | `Verify deployed content matches main` | 三次：`Verify commit is on main`、版號步驟的 `git fetch --tags --force`（checkout 以 `git remote add` 設定了預設 refspec，所以這個指令也會更新 `origin/main`，已在本機以同樣的設定驗證）、內容步驟 |
| `deploy-component.yml` 的 deploy job | `Verify version is still declared on main` | `Verify deployed content still matches main` | 三次：`Verify commit is on main`、版號步驟、內容步驟 |
| `web-cd.yml` 的 version job | 和 build job 逐字相同 | 和 build job 逐字相同 | 同 build job |
| `release-component.yml` 的 release job | `Verify deployed content still matches main before release` 一個步驟內先讀版號再比內容 | 同左 | 一次，已經對同一個快照判斷 |

`block-stale-same-version-release` 的 design 在 Risks 寫明：build、deploy 的版號步驟與內容步驟各自 fetch，兩者看到的 `main` 可能不同；改成每個關卡只 fetch 一次要調整既有版號步驟的看守，移到後續 issue（#132）。`01-share-release-workflow` 的 Non-Goals 也把 #132 排在共用發版流程之後。Web 的 version job 依 `02-align-web-delivery-pipeline` 的決定「Web 的版號關卡逐字沿用 build job 的步驟」，和 build job 的版號、內容步驟逐字相同，由 `web_cd_test.go` 的 `TestWebCDVersionStepsAreIdentical` 看守，所以要一起改。

看守測試的現況（2026-12-20 讀過原始碼）：

- `backend_cd_test.go` 的常數 `backendMainVersionRef`（`origin/main:${VERSION_FILE}`）同時被兩種看守使用：`mainVersionGuard` 與 `requireVersionMismatchFails` 用它找出 build、deploy 兩個 job 的版號步驟；`deploy_component_test.go` 的 `TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased` 用它看守略過時的 `Warn if main's version is unreleased`，同一個測試的 `mainVersionHeader` 也寫死了 `origin/main`。
- `TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode`、`TestBackendCDReservesSkipForExistingTag`（`deploy_component_test.go`）、`TestBackendGoCDComparesVersionWithMain`、`TestPlatformCDComparesVersionWithMain` 以 `commandIndex(version.Run, "git", "rev-parse", "--verify")` 找「檢查 tag 的那一行」判斷先後，也就是取版號步驟裡第一個 `git rev-parse --verify`；其中三個另以 `commandIndex(version.Run, "git", "fetch", "--tags")` 找 fetch。
- 行為測試的 `repoFixture.run`（`skip_steps_behavior_test.go`）要求給定的 env 鍵和步驟宣告的剛好相同，執行環境裡沒有 `GITHUB_OUTPUT`；讀步驟輸出的寫法目前只在 `image_inputs_behavior_test.go` 的 `runValidateInputsWithOutput` 與 `parseGitHubOutput`、`web_cd_test.go` 的 `webCDRunDeclareScript`，它們不在臨時 repo 裡執行。
- 略過時的 `Warn if deployed content changed since the release tag` 在 `deploy-component.yml` 與 `web-cd.yml` 逐字相同，`run` 的註解寫著「tag 已經由版號步驟的 git fetch --tags --force 取得」。

基準：2026-12-20 在 devcontainer 映像（Go 1.27.5、git 2.56.1）內執行 `go vet ./...` 與 `go test -race -count=1 ./...`，`infra/contract` 六個套件全部通過，`workflows` 子套件 388 個頂層測試、0 個略過。

## Goals / Non-Goals

**Goals:**

- build job、deploy job、Web CD 的 version job 裡，版號步驟是版號檢查與內容檢查共同依據的唯一一次取得 `main`，兩者都對同一個 commit SHA 判斷（`Verify commit is on main` 另外取得一次 `main`，只用來確認 commit 位於 `main`）。
- 內容步驟不再取得 `main`；`main` 在兩步之間前進時，判斷依據和錯誤訊息都和版號步驟一致。
- 逐字相同的約定不變：build 與 deploy 的內容步驟、build 與 Web 的版號步驟和內容步驟。

**Non-Goals:**

- 不改發版流程 `release-component.yml`：它建立 tag 前的比對本來就在單一步驟裡，遠端分支只讀一次。
- 不改 `Verify commit is on main`：它確認被部署的 commit 是 `main` 的祖先；`main` 要求線性歷史，較早取得的 `main` 包含這個 commit，較晚的也一定包含，所以它用哪個快照不影響結果。這個步驟在多個 job 逐字相同，改它的範圍和這次的目的不成比例。
- 不改略過時的兩個提醒步驟（`Warn if main's version is unreleased`、`Warn if deployed content changed since the release tag`）與 `Report skipped release` 的判斷：版號步驟之後的步驟都不再 fetch，`origin/main` 就停在版號步驟取得的快照，提醒步驟讀到的就是同一個 commit。`Warn if main's version is unreleased` 繼續讀 `origin/main:${VERSION_FILE}`，它的看守也維持讀 `origin/main`。唯一的例外是 `Warn if deployed content changed since the release tag` 的一行註解：它說 tag 由 `git fetch --tags --force` 取得，fetch 改寫後不再正確，兩份一起改成指新的 fetch，邏輯不動。
- 不處理 #133（只重跑 release 一律拒絕，tag 已存在時只補 Release）與 #134（部署內容漏算的輸入），它們是 `03-refuse-release-only-reruns` 與 `02-cover-missed-deploy-inputs`。
- 不升任何元件的版號。

## Decisions

### 每個關卡只取得一次 main，版號與部署內容對同一個 SHA 判斷

**Supersedes**: block-stale-same-version-release / 要部署時，部署內容必須等於 origin/main

被取代的決定裡，內容步驟的第一步是「重新取得 `origin/main`」。這次改成：

- 版號步驟取得 `main`，以 `git rev-parse --verify 'refs/remotes/origin/main^{commit}'` 記下 SHA（`MAIN_SHA`），從 `${MAIN_SHA}:<版號檔>` 讀 `main` 的版號，並以步驟輸出 `main_sha` 交給內容步驟。
- 內容步驟不 fetch，以 `git diff --quiet "$MAIN_SHA" HEAD -- <部署內容>` 比對。

被取代的決定其餘的部分不變，在這裡重述，讓它仍有效：

- build job 在建置映像之前、deploy job 在取得 AWS 憑證之前各比對一次，兩份內容步驟的 `run` 逐字相同；Web CD 的 version job 也有逐字相同的一份。
- 比對結果：相同時輸出一行一般文字、以 0 結束；不同時輸出一行 `::error::`（同一個版號已有較新的部署內容、這次不推送映像也不更新 stack、`main` 上較新的 commit 的 CD run 會部署這個版號），接著逐行列出不同的檔案，以 1 結束；比對指令本身失敗時輸出「無法比對」的 `::error::`，以 1 結束。
- 不同時讓 run 失敗，不是略過：失敗就不會建立 tag，較新 commit 的 run 才會部署這個版號。

理由：兩步各自取得 `main` 時，兩步之間 `main` 改用新版號會讓兩步看到不同的 `main`（見 proposal 的 Problem）。只取得一次，兩步的判斷就一定基於同一個快照。兩步之間只隔幾秒，內容步驟不再 fetch，不會讓「這個 run 開始之後才合併的 commit」漏網：deploy job 在取得 AWS 憑證前會再取得一次 `main`，release job 在建立 tag 前也會再取得一次。

考慮過的做法：

- 保留內容步驟的 fetch，再比對兩次取得的 SHA，不同就失敗。不採用：只要 `main` 在幾秒內前進就失敗，多出沒有保護作用的紅色 run。
- 把版號與內容合併成一個步驟（比照 release job）。不採用：版號步驟的寫法與它的看守由 `04-add-platform-release-line` 固定，兩套規則混在同一段腳本，修改的人要同時顧兩套規則（`block-stale-same-version-release` 的「要部署時，部署內容必須等於 origin/main」已以同樣的理由拒絕）；而且版號步驟在略過時也要輸出，內容步驟只在部署時執行。

### 版號步驟以一次 fetch 同時取得 main 與 tag

build job 與 Web CD 的版號步驟把 `git fetch --tags --force` 換成：

```bash
git fetch --force origin '+refs/heads/main:refs/remotes/origin/main' '+refs/tags/*:refs/tags/*'
```

一次 fetch 只看一次遠端的 ref 清單，`main` 與 tag 來自同一個時間點。原本的 `git fetch --tags --force` 不帶 refspec，靠 checkout 設定的預設 refspec 才順便更新 `origin/main`，讀的人看不出來；寫明 refspec，取得什麼一目瞭然。`MAIN_SHA` 緊接在 fetch 之後記下（在檢查 tag 之前），之後的步驟都不再 fetch。

略過時（tag 已存在）版號步驟仍然輸出 `main_sha`，不比對 `main` 的版號（既有的順序：先檢查 tag，tag 不存在才比對版號，不變）。

### deploy job 的版號步驟加上 id version 並輸出 main_sha

deploy job 的 `Verify version is still declared on main` 加上 `id: version`，只取得 `main`（不需要 tag），記下 `MAIN_SHA`，從它讀版號，比對通過後寫出 `main_sha`。這樣 build 與 deploy 兩份內容步驟的 env 都寫成 `MAIN_SHA: ${{ steps.version.outputs.main_sha }}`，連 env 的值都逐字相同；Web CD 的 version job 也一樣。

### 內容步驟收不到 SHA 時失敗

內容步驟先確認 `MAIN_SHA` 是 40 個小寫十六進位字元，不是時輸出一行 `::error::`（沒有收到版號步驟記下的 `main` commit，無法比對部署內容；這次不推送映像、不更新 stack），以 1 結束。這取代了原本「取不到 `origin/main` 時失敗」的情況。不改用 `origin/main` 當備援：那會悄悄回到兩個快照的問題。

### 看守的版號位置拆成兩個常數，版號步驟三處一起改

`backend_cd_test.go` 的 `backendMainVersionRef` 拆成兩個常數：

- 新增 `backendMainSnapshotVersionRef`，值是 `${MAIN_SHA}:${VERSION_FILE}`：`mainVersionGuard` 與 `requireVersionMismatchFails` 改用它找 build、deploy 兩個 job 的版號步驟，以及確認「先讀 `main` 的版號再比對」。
- 保留 `backendMainVersionRef`（`origin/main:${VERSION_FILE}`），只給 `TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased` 看守 `Warn if main's version is unreleased`；它的 `mainVersionHeader` 不改。兩個常數的註解各自寫明用途，避免之後又被合併。

`mainVersionGuard` 同時找 build 與 deploy 的版號步驟，`TestBackendCDRejectsVersionNotDeclaredOnMain` 的 build 子測試也拿 deploy 的步驟比對 `sed` 的寫法，所以 build、Web、deploy 三處版號步驟與看守在同一個任務改完，任務結束時這些測試才會全部通過；拆成兩個任務時，前一個任務的驗證一定失敗。

檢查 tag 的先後改成找「引數含 `refs/tags/` 的 `git rev-parse --verify`」：新的 `git rev-parse --verify 'refs/remotes/origin/main^{commit}'` 排在檢查 tag 之前，取第一個 `git rev-parse --verify` 會抓到它。受影響的是上面 Context 列出的四個測試；三個找 `git fetch --tags` 的測試改成找同時帶 `main` 與 tag 的 refspec 的那一個 `git fetch`。

考慮過的做法：只改常數的值。不採用：`Warn if main's version is unreleased` 依 Non-Goals 繼續讀 `origin/main`，改了值它的看守就失敗；要它也改讀快照，又得把 `MAIN_SHA` 傳給略過時的步驟，超出這次的範圍。

### 行為測試實際執行版號步驟與內容步驟

新增 `infra/contract/workflows/main_snapshot_behavior_test.go`，在臨時 repo 依序執行真正的版號步驟與內容步驟（腳本取自 workflow，不另寫一份），兩步之間讓遠端的 `main` 前進：

- 版號步驟需要 `GITHUB_OUTPUT`，而 `repoFixture.run` 的執行環境沒有它。`repoFixture` 新增一個執行方式：比照 `webCDRunDeclareScript`，在步驟開始前建立一個空檔案，把 `GITHUB_OUTPUT` 加進基本環境（不是步驟的 env，所以「env 鍵和步驟宣告的相同」的檢查不變），執行後以 `parseGitHubOutput` 讀出 `main_sha`，再當成內容步驟的 `MAIN_SHA`。`repoFixture.run` 原本的行為不變。
- 只看結束碼與輸出，不比對中文措辭（比照既有行為測試的做法）。
- 每個測試以 `// spectra-scenario:` 註記對應的 spec 情境。

`content_check_behavior_test.go` 的 `TestContentVerifyFetchesMainItself` 原本確認內容步驟自己重新取得 `main`，和這次的決定相反，改寫成確認內容步驟以 `MAIN_SHA` 比對、遠端 `main` 前進也不影響結果；其他內容步驟的行為測試改傳 `MAIN_SHA`。

## Implementation Contract

**行為**

- build job、deploy job、Web CD 的 version job 裡，版號步驟是版號檢查與內容檢查共同依據的唯一一次取得 `main`（`Verify commit is on main` 另外取得一次 `main`，只用來確認 commit 位於 `main`）；內容步驟沒有任何 `git fetch`。
- 版號步驟讀 `main` 的版號一律讀 `${MAIN_SHA}:<版號檔>`；內容步驟一律和 `$MAIN_SHA` 比對。
- `main` 在版號步驟與內容步驟之間前進時：
  - 只改版號檔：內容步驟和快照比對，結果和快照一致；deploy job 若在取得 AWS 憑證前看到新版號，以既有的「版號不是 `main` 目前宣告的版號」失敗。
  - 改用新版號又改了部署內容：內容步驟不再以「同一個版號已有較新的部署內容」失敗；AWS 線的新版號由 deploy job 以版號的錯誤擋下，Web 由 release job 照「`main` 改用其他版號時替部署的版號發版」處理。
- 其餘訊息、結束碼與略過時的行為不變。

**介面**

- build job 與 Web CD 的 `Extract version and check release tag`（`id: version`）多一個輸出 `main_sha`（40 個小寫十六進位字元），不論略過與否都輸出。build job 的 job 輸出不需要轉交它（deploy job 自己取得）。
- deploy job 的 `Verify version is still declared on main` 加上 `id: version`，比對通過時輸出 `main_sha`。
- 三份內容步驟的 env 多一個 `MAIN_SHA: ${{ steps.version.outputs.main_sha }}`。

**失敗模式**

- 版號步驟取不到 `main` 或 tag：`set -e` 讓步驟失敗（不變）。
- 內容步驟的 `MAIN_SHA` 是空的或格式不符：`::error::` 說明無法比對，以 1 結束。

**驗收**

- 看守測試：
  - 版號步驟：`TestDeployComponentWorkflowFailsWhenReleaseTagExistsInFailMode`、`TestBackendGoCDComparesVersionWithMain`、`TestPlatformCDComparesVersionWithMain` 原本要求「`git fetch --tags` 在 `git rev-parse --verify` 之前」，改成要求單一的 fetch（同時帶 `main` 與 tag 的 refspec）在檢查 tag 之前，`git rev-parse` 記下 `MAIN_SHA` 在讀 `main` 版號之前；這三個測試與 `TestBackendCDReservesSkipForExistingTag` 判斷「檢查 tag」的位置一律取引數含 `refs/tags/` 的 `git rev-parse --verify`。
  - `mainVersionGuard` 與 `requireVersionMismatchFails` 改用新常數 `backendMainSnapshotVersionRef`（`${MAIN_SHA}:${VERSION_FILE}`）；`TestDeployComponentWorkflowWarnsWhenMainVersionUnreleased` 繼續用 `backendMainVersionRef`（`origin/main:${VERSION_FILE}`）。
  - `TestBackendCDRejectsVersionNotDeclaredOnMain` 的 deploy 子測試仍要求同一個步驟先 fetch 再讀版號，並要求步驟有 `id: version`、寫出 `main_sha`。
  - 新的看守：三份內容步驟沒有 `git fetch`，`MAIN_SHA` 取自同一個 job 的 `steps.version.outputs.main_sha`；`TestDeployComponentWorkflowContentChecksAreIdentical` 與 `TestWebCDVersionStepsAreIdentical` 照舊通過。
- 行為測試：`main_snapshot_behavior_test.go` 與改寫後的 `content_check_behavior_test.go`。
- 在容器內執行 `(cd infra/contract && gofmt -l . && go vet ./... && go test -race -count=1 ./...)`：`gofmt` 沒有輸出，測試全部通過。

**範圍**

- 範圍內：`deploy-component.yml` 的 build 與 deploy job 的版號步驟與內容步驟（含檔頭說明）、`web-cd.yml` 的 version job 的同名步驟、兩個檔案 `Warn if deployed content changed since the release tag` 裡說明 tag 從哪裡取得的那一行註解、`infra/contract/workflows` 的測試、`infra/README.md` 的「Backend CD」「Web CD」說明。
- 範圍外：`release-component.yml`、`deploy-pages.yml`、`Verify commit is on main`、略過時三個步驟的判斷與輸出、三個呼叫端 workflow 與元件原始碼。

## Risks / Trade-offs

- [內容步驟不再 fetch，版號步驟之後幾秒內合併的同版號修正，build 看不到] → deploy job 在取得 AWS 憑證前會重新取得 `main` 比對；Web CD 沒有 deploy 前的關卡，由 release job 建立 tag 前的比對擋下（spec 的「Do not create the release when main changed during the deployment」），網站可能短暫是舊內容，之後由較新 commit 的 run 部署。這段時間窗原本就存在（內容步驟之後到建置完成），只多了版號步驟到內容步驟的幾秒。
- [deploy job 的版號步驟取得快照之後、更新 stack 之前合併的同版號修正，deploy 看不到] → 和 build 一樣由 release job 建立 tag 前的比對擋下（同一個 spec 情境），正式環境會短暫是較舊的內容，直到較新 commit 的 run 部署。這段時間窗原本就存在（原本是內容步驟之後到更新 stack），只是起點從內容步驟提前到版號步驟，多了兩步之間的幾秒。
- [Web CD 在兩步之間 `main` 改用新版號又改了內容時，原本會在建置前失敗，現在會先部署舊版號] → release job 看到新版號且和部署同一次執行，照常替舊版號建立 tag；新版號的 run 接著部署並建立自己的 tag。網站短暫是舊版號的內容，和「只改版號檔」時原本就會發生的結果相同。spec 以 Web 的情境寫明這個結果。
- [看守測試很多處寫死了 `git fetch --tags`、第一個 `git rev-parse --verify` 與 `origin/main:${VERSION_FILE}`] → 任務 1.1 逐一列出要改的測試，`Warn if main's version is unreleased` 的看守刻意保留讀 `origin/main`；改完以整個模組的測試確認。
- [三份內容步驟、兩份版號步驟、兩份提醒步驟的註解要同步改] → 逐字相同的看守測試在任何一份沒改時失敗。

## Migration Plan

1. 合併前確認三條 AWS 線與 Web 在 `main` 宣告的版號都已有 tag（`backend-v`、`backend-go-v`、`platform-v`、`web-v`），避免合併當下剛好有未發布的版號在部署。
2. 合併後的下一次 CD run 使用新的步驟；已經在跑的 run 與之後重跑舊的 run，沿用它們觸發時的 workflow 檔，不受影響。
3. 回復：還原這個 change 的合併 commit，關卡回到各自取得 `main` 的寫法，不影響已部署的資源。
