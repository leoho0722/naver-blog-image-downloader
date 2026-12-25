## RENAMED Requirements

FROM: `### Requirement: Web CD deploys GitHub Pages only for a new web version`
TO: `### Requirement: Web CD deploys the website only for a new web version`

## MODIFIED Requirements

### Requirement: Web CD deploys the website only for a new web version

正式網站 SHALL 只由 Web CD 部署，而且和每個 release workflow 一樣，只在 Web CI 對推送到 `main` 的 `push` 成功之後才部署。推送到 `main` 本身 SHALL NOT 部署正式網站，手動啟動的 workflow 也 SHALL NOT 部署正式網站。

Web CD SHALL 讀取驗證的 commit 裡 `apps/web/package.json` 頂層的 `version`。這個版號沒有 `web-v<version>` tag 時，才 SHALL 從驗證的 commit 建置並發布正式網站；部署成功之後，才 SHALL 在驗證的 commit 建立 `web-v<version>` tag 與標題是 `Web v<version>` 的 Release。版號已有 tag 時，Web CD SHALL 成功結束，不建置或部署網站，也不建立 tag 或 Release，網站 SHALL 繼續提供上次部署的內容。部署失敗時，Web CD SHALL NOT 建立 tag 或 Release。

下列任一情況，Web CD SHALL 在建置網站之前失敗：

- `apps/web/package.json` 頂層的 `version` 讀不出單一一個三段版號。
- 檔案不是合法的 JSON，或頂層的 `version` 不是剛好一個；鍵名以 JSON 的跳脫寫法表示時也 SHALL 算同一個鍵。
- 以 Node.js 再讀一次同一個檔案，得到的值不同；比對時 SHALL 保留值結尾的換行。

每次會建置或部署正式網站的嘗試，SHALL 使用同一次嘗試裡做的版號檢查：重跑時沿用較早嘗試的版號檢查，Web CD SHALL 在建置或部署網站之前失敗，網站與 `web-v` tag SHALL 維持不變。

每次部署 SHALL 先上傳 `index.html` 以外的檔案，全部成功之後才上傳 `index.html`；SHALL NOT 刪除網站 bucket 裡既有的檔案，讓已經開啟舊版網頁的分頁仍能載入它的檔案。`index.html` SHALL 帶 `Cache-Control: no-cache`，`/assets/` 底下檔名含雜湊的檔案 SHALL 帶一年期的 `immutable` 快取，其他檔案的快取時間 SHALL 不超過 5 分鐘。

取得 AWS 憑證的 job SHALL 只使用發布角色 `naver-publish-prod-web`，SHALL NOT 取出 repository 的內容、安裝套件或執行 repository 的程式，只能上傳同一次執行建置好的檔案。

#### Scenario: Release a new web version

- **GIVEN** 驗證的 commit 宣告的 web 版號沒有 `web-v` tag
- **WHEN** Web CI 對那個 commit 推送到 `main` 的檢查成功之後，Web CD 執行
- **THEN** Web CD 從那個 commit 建置並部署正式網站，接著在那個 commit 建立 release tag 與 Release

##### Example: Web 1.8.2 after web-v1.8.1

- **GIVEN** tag `web-v1.8.1` 已存在，驗證的 commit 在 `apps/web/package.json` 宣告 `"version": "1.8.2"`
- **WHEN** Web CD 對那個 commit 執行
- **THEN** 正式網站提供從那個 commit 建置的網站，tag `web-v1.8.2` 與 Release `Web v1.8.2` 指到那個 commit

#### Scenario: Keep the released site when the web version is unchanged

- **GIVEN** 驗證的 commit 改了網站，但維持已有 `web-v` tag 的 web 版號
- **WHEN** Web CD 對那個 commit 執行
- **THEN** run 成功結束，不建置也不部署任何東西，不建立 tag 或 Release，正式網站繼續提供上次部署的內容

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** tag `web-v1.8.2` 已存在，驗證的 commit 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** Web CD 對那個 commit 執行
- **THEN** run 成功結束，正式網站仍提供 `web-v1.8.2` 的內容，不建立 `web-v` tag

#### Scenario: Do not deploy the website directly from a push

- **WHEN** 改了 `apps/web` 的 commit 推送到 `main`
- **THEN** 在 Web CI 對那個 commit 成功，而且 Web CD 確認它的 web 版號沒有 tag 之前，沒有任何 workflow run 部署正式網站

#### Scenario: Do not release after a failed website deployment

- **GIVEN** 驗證的 commit 的 web 版號沒有 tag
- **WHEN** Web CD 的正式網站部署失敗
- **THEN** Web CD 不建立 `web-v` tag 或 Release

#### Scenario: Refuse a web version that cannot be read consistently

- **WHEN** 驗證的 commit 裡 `apps/web/package.json` 頂層的 `version` 讀不出單一一個三段版號、頂層有兩個以上的 `version`，或 Node.js 從同一個檔案讀到不同的值
- **THEN** Web CD 在建置網站之前失敗，不建立 tag 或 Release

##### Example: Reading the web version

| `apps/web/package.json` | 結果 | 說明 |
| --- | --- | --- |
| 頂層有 `"version": "1.8.2",` | 讀到 `1.8.2` | 正常情況 |
| 頂層有 `"version": "1.8",` | 建置前失敗 | 不是三段版號 |
| 只有巢狀物件裡有 `version` | 建置前失敗 | 沒有頂層的版號 |
| 沒有 `version` 鍵 | 建置前失敗 | 缺少版號 |
| 頂層先有 `"version":"9.9.9"`，再有 `"version": "1.8.2"` | 建置前失敗 | 頂層有兩個 `version` |
| 頂層先有 `"\u0076ersion": "9.9.9"`，再有 `"version": "1.8.2"` | 建置前失敗 | 跳脫寫法是同一個鍵，頂層有兩個 `version` |
| 頂層的 `version` 是 `1.8.2` 加結尾的換行，另一行的文字讀到 `1.8.2` | 建置前失敗 | 兩次讀到的值不同 |

#### Scenario: Refuse to deploy the website with a version check from an earlier attempt

- **GIVEN** 一個 Web CD run 的版號檢查成功，但正式網站部署失敗
- **WHEN** 只重跑那個 run 失敗的 job，沿用較早嘗試的版號檢查
- **THEN** Web CD 在建置或部署網站之前失敗，並要求重跑所有 job，網站與 `web-v` tag 維持不變

##### Example: Re-running only the failed publish job after web-v1.8.3 was released

- **GIVEN** web `1.8.2` 的 run A 在正式網站部署失敗，之後 run B 部署了 web `1.8.3` 並建立 `web-v1.8.3`
- **WHEN** 有人只重跑 run A 失敗的 job
- **THEN** run A 在建置網站之前失敗，正式網站仍提供 `1.8.3`，不建立 `web-v1.8.2` tag

#### Scenario: 檔案上傳到一半失敗時保留原本的網站

- **GIVEN** 正式網站提供 `web-v1.13.0` 的內容
- **WHEN** Web CD 部署 `1.13.1`，上傳 `/assets/` 底下的檔案時失敗
- **THEN** `index.html` 沒有被更換，正式網站仍提供 `1.13.0` 的內容，不建立 `web-v1.13.1` tag

#### Scenario: 上傳檔案的快取設定

- **WHEN** 檢查 Web CD 上傳檔案的步驟
- **THEN** 上傳順序與每類檔案的 `Cache-Control` 如表列，而且沒有刪除檔案的動作

##### Example: 檔案類別

| 順序 | 檔案 | `Cache-Control` |
| --- | --- | --- |
| 1 | `assets/` 底下的檔案 | `public, max-age=31536000, immutable` |
| 2 | `index.html` 以外的其他檔案 | `public, max-age=300` |
| 3 | `index.html` | `no-cache` |

### Requirement: Skipped releases warn when the version declared on main has no tag

When Backend CD, Backend Go CD, Platform CD, or Web CD skips a run because the version of the verified commit already has a release tag, the run SHALL read the version declared in the same version file on the latest `main`. When that version has no tag with the same release-line prefix, the run SHALL report a warning that names that version and its missing tag, tells the operator to wait first for any CI run of the latest `main` commit and any CD run that is still in progress or waiting, and otherwise to re-run the cancelled or failed CD run for that version. When the version file on the latest `main` cannot be read as a three-part version, the run SHALL instead report a warning that names the version file and states that whether the version declared on `main` is released cannot be confirmed. The skipped run SHALL still succeed without building an image or a production website artifact, updating a stack, deploying the production website, or creating a tag or Release, whether or not the warning is reported. When the version declared on `main` already has a tag, the skipped run SHALL NOT report that warning.

#### Scenario: Warn after a skipped run replaces a waiting deployment

- **GIVEN** a Backend CD run for a newly bumped version was waiting and was replaced by a later-queued run for an older commit whose version is already released
- **WHEN** the replacing run skips
- **THEN** it succeeds and reports a warning that the version declared on `main` has no tag

##### Example: Main declares 2.0.3 after backend-v2.0.2

- **GIVEN** the tag `backend-v2.0.2` exists, `apps/backend/pyproject.toml` on the latest `main` declares `2.0.3`, and no `backend-v2.0.3` tag exists
- **WHEN** a Backend CD run for a commit that declares `2.0.2` skips
- **THEN** the run succeeds, builds no image, and reports a warning that names `2.0.3` and `backend-v2.0.3`

##### Example: Main declares 1.8.3 after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` exists, `apps/web/package.json` on the latest `main` declares `1.8.3`, and no `web-v1.8.3` tag exists
- **WHEN** a Web CD run for a commit that declares `1.8.2` skips
- **THEN** the run succeeds, deploys nothing to the production website, and reports a warning that names `1.8.3` and `web-v1.8.3`

#### Scenario: Stay quiet when the version on main is released

- **GIVEN** the version declared on the latest `main` already has its release tag, and the deployed content of the skipped commit equals that of the commit its own release tag points to
- **WHEN** a run skips because its own version is already released
- **THEN** the run reports the skip notices and no warning about an undeployed version

#### Scenario: Warn when the version on main cannot be read

- **GIVEN** the version file on the latest `main` is missing or does not declare a three-part version
- **WHEN** a run skips because its own version is already released
- **THEN** the run succeeds and reports a warning that names the version file and states that the release state of the version on `main` cannot be confirmed

### Requirement: Release workflows deploy only the latest content of a version

**比對的對象**：Backend CD、Backend Go CD 與 Platform CD（透過共用的部署 workflow）以及 Web CD，SHALL 比對驗證的 commit 的部署內容，不是只比對版號。各發版線的部署內容如下：

- 會更新 stack 的發版線，SHALL 包含它更新的每個 stack 的模板與正式參數檔；會建置映像的發版線，另外 SHALL 包含它宣告的映像原始碼。
  - Backend CD：`apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/Dockerfile.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock` 與 `apps/backend/src`。
  - Backend Go CD：`apps/backend-go` 底下的所有檔案，但不含結尾是 `_test.go` 的檔案、`testdata` 資料夾與結尾是 `.md` 的檔案。
- 兩個 commit 都沒有的映像原始碼 SHALL 算沒有變更；新增它 SHALL 算部署內容有變更。
- Web CD 不更新 stack，部署內容 SHALL 是 `apps/web` 底下的所有檔案，但不含 `apps/web/src/__tests__` 資料夾、`apps/web/CLAUDE.md` 與 `apps/web/.env.example`。

**部署之前**：驗證的 commit 的版號沒有 release tag，而且和最新 `main` 宣告的版號相同時：

- 部署內容和最新 `main` 不同時，建置 SHALL 在建置或推送映像之前，或在建置正式網站的檔案之前失敗。
- 會更新 stack 的發版線，部署 SHALL 在取得 AWS 憑證之前重新取得 `main` 再檢查一次，內容不同時失敗，不推送映像，也不更新 stack。
- Web CD 在部署正式網站之前 SHALL NOT 再檢查一次，因為它的部署 job 沒有取出 repository 的內容。
- 失敗的 run SHALL NOT 建立 tag 或 Release；錯誤訊息 SHALL 列出不同的檔案，並告訴操作者這個版號會由最新 `main` commit 的 CD run 部署。

**建立 release tag 之前**：stack 更新完成或正式網站部署完成之後，release SHALL 再取得一次最新的 `main`：

- `main` 宣告的版號不同，而且 release 和部署在同一次嘗試執行時，SHALL 建立這次部署的版號的 release tag 與 Release。
- `main` 宣告的版號相同時，SHALL 比對部署內容；不同時 SHALL 失敗，不建立 release tag 或 Release。錯誤訊息 SHALL 說明正式環境已經在執行驗證的 commit 的內容、這個版號會由 `main` 上較新 commit 的 CD run 部署並建立 release tag，並列出不同的檔案。
- 取不到 `main`、讀不到它的版號，或無法比對內容時，SHALL 失敗，不建立 release tag 或 Release；錯誤訊息 SHALL 告訴操作者排除原因之後重跑整個 run 的所有 job。
- release 開始時 release tag 已經存在，SHALL 改依需求「Releases complete an existing release tag without moving it」處理，這個判斷在拒絕只重跑 release 之前，也取代上面的比對。
- release tag 不存在而且只重跑 release 時，SHALL 改依需求「Releases refuse a re-run of only the release」處理，取代上面的比對。

最後這次取得 `main` 之後才合併、版號相同而部署內容不同的 commit 不在比對範圍內；它的 CD run 會略過，並輸出下面的 warning。

**版號已有 release tag**：驗證的 commit 的版號已有 release tag 時，run SHALL 照舊略過並成功結束。

- release tag 所在的 commit 是驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出一則 warning，指出 release tag、說明列出的檔案和已發布的內容不同而且要再 bump 版號才會部署，並列出那些檔案。
- 部署內容相同時 SHALL NOT 輸出這則 warning。
- 驗證的 commit 是 release tag 所在 commit 的祖先時 SHALL NOT 輸出這則 warning，並 SHALL 說明 release tag 已經包含驗證的 commit 的內容。

**輸入錯誤**：發版線宣告的映像原始碼在建置資料夾以外、沒有建置映像卻宣告映像原始碼，或建置映像卻沒有宣告映像原始碼時，SHALL 在建置之前失敗。

#### Scenario: Do not deploy content that main has replaced under the same version

- **GIVEN** commit A 宣告沒有 release tag 的版號，A 之後合併到 `main` 的 commit B 宣告相同的版號並改了部署內容
- **WHEN** commit A 的 CD run 在 commit B 已經在 `main` 之後才開始
- **THEN** A 的 run 失敗，不建置或推送映像、不更新 stack、不建置或部署正式網站，也不建立 tag；錯誤訊息列出 B 改的檔案，由 B 的 run 部署並在 B 建立 release tag

##### Example: A parameter fix merged before the platform release

- **GIVEN** commit A 把 `infra/platform/VERSION` 改成 `1.0.1`，commit B 維持 `1.0.1` 並改了 `infra/params/prod-api-gateway.json`，兩者都在 `main`，而且沒有 `platform-v1.0.1` tag
- **WHEN** Platform CD 對 commit A 執行
- **THEN** 它失敗，不更新 stack，不建立 `platform-v1.0.1` tag，錯誤訊息列出 `infra/params/prod-api-gateway.json`

##### Example: A .dockerignore fix merged before the backend release

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 而且只改 `apps/backend/.dockerignore`，兩者都在 `main`，而且沒有 `backend-v2.1.8` tag
- **WHEN** Backend CD 對 commit A 執行
- **THEN** 它在建置映像之前失敗，不建立 `backend-v2.1.8` tag，錯誤訊息列出 `apps/backend/.dockerignore`

##### Example: A Dockerfile.dockerignore added before the backend release

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 而且只新增 `apps/backend/Dockerfile.dockerignore`，兩者都在 `main`，而且沒有 `backend-v2.1.8` tag
- **WHEN** Backend CD 對 commit A 執行
- **THEN** 它在建置映像之前失敗，不建立 `backend-v2.1.8` tag，錯誤訊息列出 `apps/backend/Dockerfile.dockerignore`

##### Example: A page fix merged before the web release

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`，兩者都在 `main`，而且沒有 `web-v1.8.2` tag
- **WHEN** Web CD 對 commit A 執行
- **THEN** 它在建置正式網站的檔案之前失敗，不部署任何東西，不建立 `web-v1.8.2` tag，錯誤訊息列出 `apps/web/src/App.tsx`

#### Scenario: Check the content again before deploying

- **GIVEN** commit A 的建置檢查時，部署內容和當時最新的 `main` 相同，而且 A 屬於會更新 stack 的發版線
- **WHEN** A 的部署在取得 AWS 憑證之前重新取得 `main`，而這個 `main` 已包含 commit B，B 的版號相同、部署內容不同
- **THEN** A 的部署失敗，不推送映像、不更新 stack，也不建立 tag

#### Scenario: Do not create the release when main changed during the deployment

- **GIVEN** commit A 的部署通過內容檢查，也已經更新 stack 或部署正式網站，而且它的版號沒有 release tag
- **WHEN** A 的 release 在建立 release tag 之前取得的 `main` 包含版號相同、部署內容不同的 commit B
- **THEN** A 的 release 失敗，不建立 release tag 或 Release，錯誤訊息列出 B 改的檔案；由 B 的 run 部署並在 B 建立 release tag

##### Example: A Go fix merged during the stack update

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.7`，A 的部署已經更新 `prod-ai-parser`，commit B 維持 `1.0.7` 並改了 `apps/backend-go/article.go`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它失敗，不建立 `backend-go-v1.0.7` tag 或 Release，錯誤訊息列出 `apps/backend-go/article.go`

##### Example: A page fix merged during the website deployment

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，Web CD 已把 A 部署到正式網站，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它失敗，不建立 `web-v1.8.2` tag 或 Release，錯誤訊息列出 `apps/web/src/App.tsx`；B 的 Web CD run 部署 B，並在 B 建立 `web-v1.8.2`

#### Scenario: Release the deployed version when main moved to a newer version

- **GIVEN** commit A 的部署已經更新一個沒有 release tag 的版號的 stack
- **WHEN** 和部署在同一次嘗試執行的 A 的 release，取得的 `main` 包含宣告不同版號的 commit B
- **THEN** A 的 release 在 A 建立它的版號的 release tag 與 Release

##### Example: A Go version bump merged during the stack update

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.7`，A 的部署已經更新 `prod-ai-parser`，commit B 把 `apps/backend-go/VERSION` 改成 `1.0.8` 並改了 `apps/backend-go/article.go`
- **WHEN** A 的 release 在 commit B 已經在 `main` 之後執行
- **THEN** 它在 commit A 建立 `backend-go-v1.0.7`，由 B 的 run 部署 `1.0.8`

#### Scenario: Deploy when only content outside the deployed content changed

- **GIVEN** commit A 宣告沒有 release tag 的版號，A 之後合併、版號相同的 commit B 只改部署內容以外的檔案
- **WHEN** commit A 的 CD run 在 commit B 已經在 `main` 之後才開始
- **THEN** A 的 run 照常部署，並在 A 建立 release tag

##### Example: A Go test change after the Go version bump

- **GIVEN** commit A 把 `apps/backend-go/VERSION` 改成 `1.0.6`，commit B 維持 `1.0.6` 而且只改 `apps/backend-go/parser_test.go` 與 `apps/backend-go/README.md`
- **WHEN** Backend Go CD 在 commit B 已經在 `main` 之後對 commit A 執行
- **THEN** 它部署 commit A，並在 commit A 建立 `backend-go-v1.0.6`

##### Example: A web test change after the web version bump

- **GIVEN** commit A 把 `apps/web/package.json` 改成 `1.8.2`，commit B 維持 `1.8.2` 而且只改 `apps/web/src/__tests__/routes.test.tsx` 與 `apps/web/CLAUDE.md`
- **WHEN** Web CD 在 commit B 已經在 `main` 之後對 commit A 執行
- **THEN** 它把 commit A 部署到正式網站，並在 commit A 建立 `web-v1.8.2`

#### Scenario: Warn when a released version's deployed content changed

- **GIVEN** 這個版號的 release tag 指到 commit A，A 之後合併的 commit B 維持那個版號並改了部署內容
- **WHEN** commit B 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不建置映像或正式網站的檔案、不更新 stack、不部署正式網站，也不建立 tag；輸出一則 warning，指出 release tag 並列出 B 改的檔案

##### Example: A template fix after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，commit B 維持 `2.1.7` 並改了 `infra/photo-resources.yaml` 與 `apps/backend/src/app.py`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-v2.1.7` 並列出 `infra/photo-resources.yaml` 與 `apps/backend/src/app.py`

##### Example: A Dockerfile.dockerignore added after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，commit B 維持 `2.1.7` 而且只新增 `apps/backend/Dockerfile.dockerignore`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-v2.1.7` 並列出 `apps/backend/Dockerfile.dockerignore`

##### Example: A fix merged after the last check before the release tag

- **GIVEN** commit A 的 `1.0.7` 的 release 在 commit B 合併之前取得 `main`，commit B 維持 `1.0.7` 並改了 `apps/backend-go/article.go`，`backend-go-v1.0.7` 建立在 A
- **WHEN** Backend Go CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，輸出的 warning 指出 `backend-go-v1.0.7` 並列出 `apps/backend-go/article.go`

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** tag `web-v1.8.2` 指到 commit A，commit B 維持 `1.8.2` 並改了 `apps/web/src/App.tsx`
- **WHEN** Web CD 對 commit B 執行
- **THEN** run 成功結束，不部署任何東西到正式網站，輸出的 warning 指出 `web-v1.8.2` 並列出 `apps/web/src/App.tsx`

#### Scenario: Stay quiet when only content outside the deployed content changed after a release

- **GIVEN** 這個版號的 release tag 指到 commit A，commit B 的上一個 commit 的部署內容和 A 相同，commit B 維持那個版號而且只改部署內容以外的檔案
- **WHEN** commit B 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不輸出「部署內容有變更」的 warning

##### Example: A Python test change after backend-v2.1.7

- **GIVEN** tag `backend-v2.1.7` 指到 commit A，A 的下一個 commit B 維持 `2.1.7` 而且只改 `apps/backend/tests/test_workers.py`
- **WHEN** Backend CD 對 commit B 執行
- **THEN** run 成功結束，不建置映像，也不輸出「部署內容有變更」的 warning

#### Scenario: Stay quiet when the release tag is on a newer commit

- **GIVEN** commit A 與 A 之後合併的 commit B 宣告相同的版號，B 改了部署內容，那個版號的 release tag 指到 B
- **WHEN** commit A 的 CD run 因為 release tag 已存在而略過
- **THEN** run 成功結束，不建置映像、不更新 stack、不建立 tag，不輸出「部署內容有變更」的 warning，並說明 release tag 已經包含 A 的內容

##### Example: An older commit skipped after backend-v2.1.8 was created on a newer commit

- **GIVEN** commit A 把 `apps/backend/pyproject.toml` 改成 `2.1.8`，commit B 維持 `2.1.8` 並改了 `apps/backend/src/app.py`，tag `backend-v2.1.8` 指到 commit B
- **WHEN** Backend CD 對 commit A 執行
- **THEN** run 成功結束，不建置映像，也不輸出「部署內容有變更」的 warning

#### Scenario: Reject image sources outside the build context

- **WHEN** 從 `apps/backend` 建置映像的發版線把 `apps/web/src` 宣告成映像原始碼
- **THEN** 建置在建置映像之前失敗

### Requirement: Deployment gates decide on one snapshot of main

The build and the deployment of the shared deployment workflow used by Backend CD, Backend Go CD, and Platform CD, and the version job of Web CD, are deployment gates. In each deployment gate, the version check SHALL perform the single fetch of `main` shared by the version check and the content check, record the commit that `main` pointed to, and check the version of the verified commit against that recorded commit, while the content check SHALL compare the deployed content against the same recorded commit (`Verify commit is on main` fetches `main` separately solely to verify that the commit is contained in `main`). The content check of a gate SHALL NOT fetch `main` again. When the content check receives no recorded commit, or a value that is not a full commit SHA, it SHALL fail without building or pushing an image, updating a stack, or building or deploying the production website, and its error SHALL state that the content could not be compared. A commit that reaches `main` after a gate fetched it SHALL be checked by the next gate or by the release before the release tag is created, as defined by the requirement "Release workflows deploy only the latest content of a version". The release of `release-component.yml` already reads the version and the deployed content from one fetch of `main` and SHALL keep doing so.

#### Scenario: Keep the gate on its snapshot when main bumps only the version file

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that changes only the version file reaches `main` before the content check of that build runs
- **THEN** the content check compares A with the recorded commit, passes, and the deployment of A, which fetches `main` again before obtaining AWS credentials, fails with the error that the version of A is not the version declared on `main`

##### Example: A platform bump during the build of platform 1.0.1

- **GIVEN** commit A declares `infra/platform/VERSION` `1.0.1`, no `platform-v1.0.1` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C changes only `infra/platform/VERSION` to `1.0.2` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `1.0.1` is not the version declared on `main`

#### Scenario: Report the newer version instead of replaced content

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that build runs
- **THEN** the content check does not fail with the error that a newer commit of the same version replaced the deployed content, and the deployment of A fails before obtaining AWS credentials with the error that the version of A is not the version declared on `main`

##### Example: A backend bump to 2.1.9 during the build of 2.1.8

- **GIVEN** commit A declares `apps/backend/pyproject.toml` version `2.1.8`, no `backend-v2.1.8` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C bumps the version to `2.1.9` and changes `apps/backend/src/app.py` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `2.1.8` is not the version declared on `main`

#### Scenario: Keep the Web version job on its snapshot when main moves to a newer version

- **GIVEN** the version job of Web CD for commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that version job runs
- **THEN** the content check compares A with the recorded commit and passes, Web CD deploys A to the production website, and the release of A, running in the same attempt, creates the release tag and Release of the version of A on A

##### Example: A web bump to 1.8.3 during the version job of 1.8.2

- **GIVEN** commit A declares `apps/web/package.json` version `1.8.2`, no `web-v1.8.2` tag exists, and the version job of A recorded `main` at A
- **WHEN** commit C bumps the version to `1.8.3` and changes `apps/web/src/App.tsx` after the version check and before the content check of that version job
- **THEN** the content check passes against A, Web CD deploys A, the release of A creates `web-v1.8.2` on A, and the Web CD run for C deploys `1.8.3`

#### Scenario: Fail the content check without a recorded commit

- **WHEN** the content check of a deployment gate runs without a recorded commit of `main`, or with a value that is not a full commit SHA
- **THEN** it fails without building or pushing an image, updating a stack, or building or deploying the production website, and its error states that the deployed content could not be compared

### Requirement: Releases refuse a re-run of only the release

When the release tag does not exist when the release starts and the release does not run in the same attempt as the deployment, as when only the release is re-run, the release SHALL fail before it writes the release notes, without creating the release tag or Release, whether or not the latest `main` declares a different version. The release SHALL tell the two cases apart only by comparing its own attempt with the attempt of the deployment that it receives, and SHALL NOT infer from the commits on `main` which commit deployed the version last. Its error SHALL name the deployed commit, the run that deployed it, and the attempt of that deployment, and SHALL tell the operator to choose Re-run all jobs for that run, so that the version and deployed content checks run again and the attempt that passes them deploys the same content again and creates the release tag. The error SHALL also state that when `main` no longer declares the deployed version, the version check fails and that version gets no release tag, which is the expected result. When the release tag already exists, the release SHALL follow the requirement "Releases complete an existing release tag without moving it" before this check, so that a re-run of only the release can still create a missing Release for a tag on the deployed commit.

#### Scenario: Refuse a re-run of only the release

- **GIVEN** the deployment of commit A for a version without a release tag succeeded and the release of that run failed
- **WHEN** only the release of that run is re-run
- **THEN** the release fails before writing the release notes, creates no release tag or Release, and its error names commit A, the run, and the attempt of the deployment and tells the operator to choose Re-run all jobs

##### Example: A backend release that failed while writing the release notes

- **GIVEN** Backend CD deployed commit A for `apps/backend/pyproject.toml` version `2.1.8` in attempt 1 of its run, the release of attempt 1 failed while writing the release notes, and no `backend-v2.1.8` tag exists
- **WHEN** only the release is re-run as attempt 2
- **THEN** it fails before writing the release notes again, creates no `backend-v2.1.8` tag, and its error names commit A, the run, and attempt 1 and tells the operator to choose Re-run all jobs

##### Example: Re-run only the web release

- **GIVEN** Web CD deployed commit A for `apps/web/package.json` version `1.8.2` in attempt 1, its release failed, and no `web-v1.8.2` tag exists
- **WHEN** only the release is re-run as attempt 2 and receives attempt 1 of the website deployment
- **THEN** it fails and creates no `web-v1.8.2` tag

#### Scenario: Refuse a re-run of only the release after main moved to a newer version

- **GIVEN** the deployments of commit A and of the later commit B both updated the stacks for the same version, neither release created the release tag, and commit C then declared a different version on `main`
- **WHEN** only the release of A or of B is re-run
- **THEN** it fails without creating the release tag or Release, and its error states that a version that `main` no longer declares gets no release tag as expected

##### Example: Re-run only an older Go release after the version moved on

- **GIVEN** commits A and B declare `apps/backend-go/VERSION` `1.0.7`, B changes `apps/backend-go/article.go`, the deployments of A and B both updated `prod-ai-parser`, no `backend-go-v1.0.7` tag exists, and commit C bumps `apps/backend-go/VERSION` to `1.0.8`
- **WHEN** only the release of A is re-run
- **THEN** it fails and creates no `backend-go-v1.0.7` tag

#### Scenario: Release normally in the same attempt as the deployment

- **GIVEN** the deployment and the release of a run run in the same attempt, as after Re-run all jobs
- **WHEN** the release runs
- **THEN** it is not refused and follows the requirement "Release workflows deploy only the latest content of a version"

##### Example: A platform release after re-running all jobs

- **GIVEN** the release of the Platform CD run that deployed commit A for `infra/platform/VERSION` `1.0.2` failed in attempt 1, and `main` still declares `1.0.2` with the deployed content of A
- **WHEN** all jobs of that run are re-run and the deployment and the release both run as attempt 2
- **THEN** the release creates `platform-v1.0.2` on commit A
