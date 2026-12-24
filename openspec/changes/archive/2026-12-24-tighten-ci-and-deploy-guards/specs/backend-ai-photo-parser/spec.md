## MODIFIED Requirements

### Requirement: Go releases deploy production through their own workflow

Go 後端的語意化版號 SHALL 寫在 `apps/backend-go/VERSION`。

**部署新版本**：推送到 `main` 的 commit 通過 Backend Go CI，而且那個版號沒有 `backend-go-v<version>` tag 時，Backend Go CD SHALL 在沒有部署憑證的 job 裡建置 Go 映像，以包含版號與 commit 的標籤推送到正式 Go ECR repository，再經由正式執行角色更新正式 AI 解析器 stack，帶入它的參數檔與新的 Go 映像；stack 更新成功之後，才 SHALL 在部署的 commit 上建立 `backend-go-v<version>` tag 與 Release。Backend Go CD 的 run SHALL 以整個 run 為單位依序執行。

**版號已經發布過**：tag 已存在時，workflow SHALL 略過部署，並以 notice 說明 `apps/backend-go` 底下的 Go 原始碼、AI 解析器模板與它的正式參數檔在上次 Go 發布之後有沒有變更。release tag 所在的 commit 是這次驗證的 commit 的祖先，而且兩者的部署內容不同時，SHALL 輸出 warning，判定規則見 `delivery-pipelines` 的需求「Release workflows deploy only the latest content of a version」。

**內容不是最新**：那個版號沒有 tag，但驗證的 commit 的部署內容和最新 `main` 不同，而且兩者宣告相同的版號時，workflow SHALL 依同一條需求失敗，不推送映像，也不更新 stack。

**兩個後端各自發布**：Python 的發布 SHALL NOT 重新部署 Go 函式；Go 的發布 SHALL NOT 更新正式的 photo resources stack 或 API Gateway stack。

#### Scenario: Release a new Go version

- **WHEN** 把 `apps/backend-go/VERSION` 改成沒有 tag 的版號的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** 正式 Go 函式執行從那個 commit 建置的映像，`backend-go-v<version>` tag 與 Release 指到那個 commit

#### Scenario: Skip an unchanged Go version

- **GIVEN** Go 的版號已有 `backend-go-v` tag
- **WHEN** 改了 AI 解析器模板但沒有 bump `apps/backend-go/VERSION` 的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** Backend Go CD 以 notice 說明 AI 解析器模板在上次 Go 發布之後有變更，並以 warning 列出 `infra/ai-parser.yaml` 是 release tag 之後有變更的部署內容；不推送映像，也不更新 stack

#### Scenario: Report unreleased Go source changes

- **GIVEN** Go 的版號已有 `backend-go-v` tag
- **WHEN** 改了 `apps/backend-go` 底下的 Go 原始碼但沒有 bump `apps/backend-go/VERSION` 的 commit 推送到 `main`，並通過 Backend Go CI
- **THEN** Backend Go CD 以 notice 說明 Go 原始碼在上次 Go 發布之後有變更，不推送映像，也不更新 stack

#### Scenario: Keep Python and Go releases independent

- **WHEN** 只 bump Python 後端版號的 commit 推送到 `main`
- **THEN** Backend CD 更新正式的 photo resources stack，正式的 AI 解析器 stack 與 API Gateway stack 都不更新

#### Scenario: Do not release Go after a failed stack update

- **WHEN** 正式 AI 解析器 stack 更新失敗，CloudFormation 復原
- **THEN** Backend Go CD 失敗，不建立 `backend-go-v` tag 或 Release
