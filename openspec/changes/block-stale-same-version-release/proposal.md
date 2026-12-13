## Problem

三條發版線（Python、Go、平台）共用的部署 workflow `.github/workflows/deploy-component.yml`，以「版號是否已有 tag」決定要不要部署。兩個 commit 沿用同一個版號時，正式環境可能停在較舊的內容（#80）：

1. commit A 調升版號（例如平台 `1.0.1`）。
2. A 的 tag 建立之前，commit B 修正模板或正式參數檔，沿用同一個版號。
3. A 與 B 的版號都等於 `main` 宣告的版號，所以版號比對都會通過。A 先部署並建立 `platform-v1.0.1` 之後，B 的 CD 因為 tag 已存在而略過，B 的修正不會上線。
4. B 的 run 是綠色的，只輸出 notice，維運者不會發現。

PR #78 的 AI 審查提出這個問題，當時決定另開 change（`04-add-platform-release-line` 的「後續事項」）。

## Root Cause

部署前的關卡只比對版號字串，不比對內容：

- build job 的 `Extract version and check release tag` 與 deploy job 的 `Verify version is still declared on main` 只確認「這次的版號等於 `origin/main` 宣告的版號」。
- 同一個版號底下，A 的內容已經落後於 `main` 時，關卡仍然放行，A 照樣部署並把 tag 建在 A 上。
- 之後 B 的 run 只看到「tag 已存在」就略過，不知道 B 的部署內容和已發布的內容不同。

## Proposed Solution

在共用部署 workflow 加入「部署內容」的比對，三條線一起生效：

- **部署內容的定義**：
  - `stacks` 輸入中每個 stack 的模板與正式參數檔，由 workflow 從 `stacks` 取得。
  - 有映像的線另外傳入新輸入 `image_source_paths`，列出建置映像用到的來源，寫法是 git pathspec，可以用 `:(exclude)` 排除測試與文件：
    - Python：`apps/backend/Dockerfile`、`.dockerignore`、`pyproject.toml`、`uv.lock`、`src`（`.dockerignore` 放行的檔案，加上 `.dockerignore` 本身）。
    - Go：`apps/backend-go`，排除 `*_test.go`、`testdata` 與 `*.md`。
- **要部署時，內容必須等於 `main`**：
  - build job 在版號比對通過後，以新步驟比對這次 commit 與 `origin/main` 的部署內容。
  - 不同就失敗：不建置、不推送映像、不更新 stack、不建立 tag，並列出不同的檔案。
  - deploy job 在取得 AWS 憑證前再比對一次，比照既有的版號複查。
  - A 因此不會部署，B 的 run 會部署並把 tag 建在 B 上。這和既有「較舊版號的 commit 失敗」的做法一致。
  - release job 在建立 tag 之前再比對一次：A 更新 stack 或撰寫 Release Notes 時合併的 B，會讓 A 的 release 失敗、不建立 tag，由 B 的 run 部署並建立 tag（PR #131 審查補上）。
- **略過時，部署內容和已發布的不同就輸出 warning**：
  - 版號已有 tag 而略過時，新步驟比對這次 commit 與 tag 所在 commit 的部署內容。
  - tag 所在 commit 比這次的 commit 舊而內容不同，就輸出一行 `::warning::`，說明這些變更要再 bump 版號才會部署，並列出不同的檔案。
  - tag 建在比這次 commit 新的 commit 上（同版號的較新 commit 先部署）時，tag 已包含這次的內容，只輸出一般文字，不輸出 warning（PR #131 審查補上）。
  - run 仍然成功：沿用 `03-unify-version-rule`「略過不讓 main 變紅」與 `04-add-platform-release-line`「略過時的提醒不讓它失敗」的決策。
- 既有的版號關卡步驟不改，新的比對放在獨立的步驟，保留既有看守測試鎖住的寫法。

## Non-Goals

- 不改版號比對、`Report skipped release` 的 notice 與 `Warn if main's version is unreleased` 的行為。
- 不讓略過的 run 失敗：沒有 bump 的部署內容變更可能是刻意的，例如 `split-packaging-service` 的「模板加入打包服務但不升後端版號」，warning 只提醒。
- 不改 Deploy Test（`deploy-test.yml`），它不經過共用部署 workflow 的版號關卡。
- 不抽出三條線共用的發版流程（#63）。這個 change 會改 `deploy-component.yml`，#63 應在合併之後再開始。
- 不升任何元件的版號：只改 workflow、合約測試與文件，三個元件的原始碼不變。#80 原本寫 patch，但目前的規範是只改 workflow 時不升版。

## Success Criteria

- `infra/contract/workflows` 的行為測試在臨時 git repo 裡實際執行新步驟的腳本：
  - **A、B 同版號、B 改了部署內容**：A 的比對失敗並列出檔案，B 的比對通過。
  - **B 只改了測試或文件**：A 的比對通過。
  - **tag 已在 A、HEAD 是改了部署內容的 B**：略過步驟以 0 結束並輸出 warning。
  - **B 只改了不屬於部署內容的檔案**：略過步驟不輸出 warning。
  - **tag 在較新的 B、HEAD 是較舊的 A**：略過步驟不輸出 warning。
  - **A 的 stack 更新後 `main` 有了改部署內容的 B**：release job 的比對失敗並列出檔案。
- 靜態看守測試確認：
  - 三條線的 `image_source_paths`（平台沒有映像，不傳）。
  - build 與 deploy 兩份比對腳本逐字相同。
  - 新步驟的條件與位置。
- `go test -race -count=1 ./...`（`infra/contract`）與 actionlint、cfn-lint 等既有 CI 檢查通過。
- 合併後下一次三條線的 CD run 在新步驟留下比對結果，部署或略過的結論和合併前相同。

## Impact

- Affected specs: delivery-pipelines, backend-ai-photo-parser
- Affected code:
  - Modified:
    - .github/workflows/deploy-component.yml
    - .github/workflows/backend-cd.yml
    - .github/workflows/backend-go-cd.yml
    - infra/contract/workflows/skip_steps_behavior_test.go
    - infra/contract/workflows/image_inputs_behavior_test.go
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/backend_go_cd_test.go
    - infra/contract/workflows/platform_cd_test.go
    - infra/README.md
    - CLAUDE.md
  - New:
    - infra/contract/workflows/content_check_behavior_test.go
  - Removed: none
