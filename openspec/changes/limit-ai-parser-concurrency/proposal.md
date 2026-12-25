## Why

帳戶的 Lambda 並行上限在 2026-12-25 從 10 提高到 1000。以前整個帳戶只有 10 個名額，間接限制了 AI 解析同時執行的數量；現在只剩 AI 路由的節流（每秒 2 個請求、突發 5 個），單次解析變慢時，同時執行的數量可以遠超過 10。

上限提高後也才能替個別函式設定保留並行數，所以把這層限制補回來，並更新仍寫著「上限只有 10」的文件。

## What Changes

- 測試與正式的 Go AI 解析函式都設定保留並行數 10，同一時間最多執行 10 個（提交與背景解析合計）。
- 「AI 費用的緊急關閉」的恢復步驟改成把保留並行數設回 10，不再移除設定；移除會讓上限一起消失。
- 文件、模板註解與測試說明改成帳戶上限 1000，並重寫 `infra/README.md` 的「不設定保留並行數」。
- Backend Go 升到 1.1.2，由 Backend Go CD 部署。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `backend-ai-photo-parser`：新增「AI 解析函式限制同時執行的數量」，包含緊急關閉之後怎麼恢復。

## Impact

- Affected specs: `backend-ai-photo-parser`
- Affected code:
  - New:（無）
  - Modified:
    - infra/ai-parser.yaml
    - infra/contract/aiparser/ai_parser_test.go
    - infra/README.md
    - apps/backend-go/README.md
    - apps/backend-go/VERSION
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
  - Removed:（無）
- AWS：更新 `prod-ai-parser` 與 `test-ai-parser` 兩個 stack，各只改 Go 函式的一個屬性。兩個執行角色已有 `lambda:PutFunctionConcurrency` 與退回時要用的 `lambda:DeleteFunctionConcurrency`，不必改權限。
- 其他函式可以共用的名額從 1000 變成 980。
