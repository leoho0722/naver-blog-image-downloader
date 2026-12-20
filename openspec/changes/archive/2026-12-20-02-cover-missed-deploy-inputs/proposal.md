## Problem

部署前與略過時的比對只看「部署內容」（每個 stack 的模板與正式參數檔，加上映像來源），但有兩種會改變部署結果的輸入沒有算進去，改了也不會被發現（issue #134，PR #131 第六輪與第九輪 LKAIKit 審查）：

1. **Python 映像的 `Dockerfile.dockerignore`**：Docker 允許在 Dockerfile 旁放 `<Dockerfile 名稱>.dockerignore`，兩者都存在時它優先於建置目錄的 `.dockerignore`（Docker 文件「Build context」的 `.dockerignore files` 一節）。若有人在同一個版號只新增 `apps/backend/Dockerfile.dockerignore` 排除部分 `src`，映像內容就會改變，但 build、deploy、release 三次比對都看不到差異，略過時的 warning 也不會列出它。Go 線的映像來源是整個 `apps/backend-go`，已涵蓋這個檔案。
2. **呼叫端改選另一個既有的參數檔**：比對的是呼叫端 `stacks` 選定的檔案路徑本身，不是「哪個 stack 用哪個參數檔」。A 開始部署後，同版號的 B 把呼叫端 workflow 的 `stacks` 參數檔從 P 改成早已存在、內容不同的 Q（P、Q 本身都沒變）：A 建立 tag 前對 P 的比對通過；B 的 CD 若有執行，會因 tag 已存在而略過，對 Q 與 tag 的比對也通過；正式環境仍用 P，卻沒有任何未部署的警告。

#80 之前完全沒有內容比對，所以這兩項都不是 #80 造成的退步，是新比對的缺口。

## Root Cause

1. 部署內容的映像來源由呼叫端以 `image_source_paths` 列出，Python 線只列了 `apps/backend/Dockerfile`、`apps/backend/.dockerignore`、`apps/backend/pyproject.toml`、`apps/backend/uv.lock`、`apps/backend/src`，漏了 Docker 另一個會讀的 ignore 檔。它沒有被列入，是因為合約測試的 `requireImageSourcePaths` 要求「沒有萬用字元的行指到的路徑必須存在」，而 repo 目前沒有這個檔案。
2. `stacks` 每一行的模板與參數檔是呼叫端自由填寫的路徑，只要符合 `STACK_PATTERN`（stack 是 `prod-` 開頭、模板在 `infra/` 或 `infra/platform/`、參數檔是 `infra/params/prod-*.json`）並且存在就通過。部署內容只收這些路徑本身，所以「改指到另一個既有檔案」在部署內容裡看起來和沒改一樣。有映像的線的 `dockerfile_path` 也一樣：只要是存在的檔案就通過，改指到建置目錄裡另一個既有的 Dockerfile 時，映像內容改變，部署內容卻沒有差異。

## Proposed Solution

1. **把 `apps/backend/Dockerfile.dockerignore` 列進 Python 線的 `image_source_paths`**（issue 的第一種做法）：git 的比對對不存在的路徑不會失敗，新增這個檔案就會變成部署內容的差異。合約測試改成：沒有萬用字元的映像來源必須存在，唯一的例外是 `<dockerfile_path>.dockerignore`（Docker 自己定義的檔名，不能隨意指定）。補「同一個版號只新增這個檔案」的行為測試。
2. **讓每個 stack 的參數檔與模板由 stack 名稱決定，Dockerfile 固定是建置目錄底下的 `Dockerfile`**（issue 第二種做法「把部署對應固定下來」的最小形式：以命名規則取代另建清單）：共用部署 workflow 的 `Validate inputs` 要求參數檔是 `infra/params/<stack 名稱>.json`、模板檔名是 stack 名稱去掉 `prod-` 再加 `.yaml`，而且同名模板不能同時存在於 `infra/` 與 `infra/platform/`；有映像的線，`dockerfile_path` 必須是 `<build_context>/Dockerfile`（呼叫端改選另一個既有的 Dockerfile 是同一類缺口）。現有四個正式 stack 與兩條有映像的線都已符合。這樣每個 stack 只有一個合法的參數檔與模板、每條線只有一個合法的 Dockerfile，「改選另一個既有檔案」在建置之前就會失敗，部署結果的任何變更都只能透過改那些檔案的內容，也就一定是部署內容的差異。補「只切換到既有參數檔」與「改選既有 Dockerfile」的行為測試。

兩項都從根本移除「會改變部署結果卻不在比對範圍內」的輸入，不是只加警告。

## Success Criteria

- 行為測試：同一個版號只新增 `apps/backend/Dockerfile.dockerignore` 時，build 的內容步驟失敗並列出它；版號已有 tag 而略過時，warning 列出它。
- 行為測試：`stacks` 的參數檔改指到另一個既有的 `infra/params/prod-*.json`、模板改指到名稱不同的既有模板、兩個模板目錄都有同名模板，或 `dockerfile_path` 改指到建置目錄裡另一個既有的 Dockerfile 時，`Validate inputs` 在建置之前失敗，錯誤寫出規則要求的路徑。
- 合約測試：三條 AWS 線呼叫端傳入的 `stacks` 都符合命名規則（測試解析 `stacks` 的共用函式 `parseStackLinesWithImage` 回報違反規則的行）；`TestBackendCDCallerPassesImageSourcePaths` 要求 Python 線依序剛好是六個映像來源，只有 `apps/backend/Dockerfile.dockerignore` 可以不存在。
- 在容器內執行 `(cd infra/contract && gofmt -l . && go vet ./... && go test -race -count=1 ./...)`：`gofmt` 沒有輸出，測試全部通過。

## Impact

- Affected specs: delivery-pipelines
- Affected code:
  - Modified:
    - .github/workflows/backend-cd.yml
    - .github/workflows/deploy-component.yml
    - infra/contract/workflows/backend_cd_test.go
    - infra/contract/workflows/content_check_behavior_test.go
    - infra/contract/workflows/image_inputs_behavior_test.go
    - infra/contract/workflows/deploy_component_test.go
    - infra/contract/workflows/helpers_test.go
    - infra/README.md
  - Unchanged（維持丟棄 problems，格式由各發版線自己的測試看守）:
    - infra/contract/workflows/release_lines_test.go
  - New: none
  - Removed: none
- 版號：只改 workflow、合約測試與文件，三個 AWS 元件的原始碼不變，依 `CLAUDE.md` 的版號規則不升版。
