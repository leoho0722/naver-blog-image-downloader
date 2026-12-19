<!-- SPECTRA:START v1.6.0 -->

# Spectra Instructions

This project uses Spectra for Spec-Driven Development(SDD). Specs live in `openspec/specs/`, change proposals in `openspec/changes/`.

## Skills

Each `/spectra-*` skill carries its own trigger description; these are the groups:

- Shape and plan → `/spectra-discuss`, `/spectra-map`, `/spectra-propose`
- Continue tasks for an identified change → `/spectra-apply`
- Update requirements or plans for an identified change → `/spectra-ingest`
- Quality gate → `/spectra-verify`, `/spectra-review`, `/spectra-analyze`, `/spectra-audit`, `/spectra-drift`, `/spectra-debug`
- Finish → `/spectra-archive`, `/spectra-commit`

Explicit skill invocation takes precedence. Apply existing authorization within its unchanged scope.

## Workflow

discuss? → propose → apply ⇄ ingest → verify / review → archive

- `discuss` is optional — skip if requirements are clear
- `map` takes the place of `discuss` when the open decisions need more than one session
- Requirements change mid-work? `ingest` → resume `apply`. When the user drafted the change in plan mode, that plan is the `ingest` source.

## Parked Changes

Changes can be parked（暫存）— temporarily moved out of `openspec/changes/`. Parked changes won't appear in `spectra list` but can be found with `spectra list --parked`. To restore: `spectra unpark <name>`. The `/spectra-apply` and `/spectra-ingest` skills disclose parking and restore when the named operation is already explicitly requested; respect a known refusal, otherwise ask for missing authorization.

<!-- SPECTRA:END -->

# Naver Blog Image Downloader — Monorepo Guidelines

此 monorepo 包含三個元件：

- `apps/backend/` — Python AWS Lambda（詳見 [apps/backend/CLAUDE.md](apps/backend/CLAUDE.md)）
- `apps/backend-go/` — Go AWS Lambda（AI 解析器，詳見 [apps/backend-go/CLAUDE.md](apps/backend-go/CLAUDE.md)）
- `apps/web/` — Vite + React 19 + TypeScript Web app（詳見 [apps/web/CLAUDE.md](apps/web/CLAUDE.md)）

行動版 App（Flutter iOS/Android）已停止維護並自 repo 移除，最後一版保存在 `mobile-v1.6.1` tag。

## 共用開發規範

### 程式碼註解與 log 語言

所有程式碼註解、docstring、log 訊息、錯誤訊息一律以**正體中文**撰寫，使用連 PM 或新手也能理解的白話說明，避免過度技術術語。

### 版號管理與發布流程

新增功能、重大變更或修正 bug 前，須 bump 該元件的 version 檔案，遵循 semver：

- **Minor**（`1.5.0 → 1.6.0`）：對使用者可見的新功能或行為變更。
- **Patch**（`1.5.0 → 1.5.1`）：Bug 修正、開發者工具、自動化腳本、CI/CD 等不影響正式使用者的改動。
- **Major**：API 破壞性變更。

例如 Spectra 工具腳本、lint/format 規則調整皆屬 patch；新畫面、新 API、行為調整則屬 minor。

| 元件       | version 檔案                  | Tag 格式                | 未 bump 時的 CD 行為       |
|------------|-------------------------------|-------------------------|----------------------------|
| backend    | `apps/backend/pyproject.toml` | `backend-v<version>`    | Skip（notice）             |
| backend-go | `apps/backend-go/VERSION`     | `backend-go-v<version>` | Skip（notice）             |
| platform   | `infra/platform/VERSION`      | `platform-v<version>`   | Skip（notice）             |
| web        | `apps/web/package.json`       | `web-v<version>`        | Skip（notice），不部署網站 |

`<version>` 為 semver 三段。CD workflow 會依此產生對應 tag 與 GitHub Release。web 的 CD 先部署網站（GitHub Pages）才建立 tag，所以任何 Web 修改（`apps/web` 的部署內容，不含測試、`CLAUDE.md` 與 `.env.example`）都要 bump 才會上線，沒 bump 時網站不會更新。

同一個版號的修正（四條發版線都適用：backend、backend-go、platform 的建置前比對在 `.github/workflows/deploy-component.yml`；web 的建置前比對在 `.github/workflows/web-cd.yml` 的 `version` job，步驟和 `deploy-component.yml` 的 `build` job 逐字相同；四條線建立 tag 之前的比對都在 `.github/workflows/release-component.yml`。web 沒有 stack，所以下文的「部署內容」對 web 是網站的檔案，「部署」是部署網站）：版號已有 tag 時，部署內容（模板、正式參數檔與映像的原始碼；web 是 `apps/web` 底下會進到建置結果的檔案）的修正要再 bump 才會部署，略過的 CD run 會以 warning 列出還沒部署的檔案；版號還沒有 tag 時沿用同一個版號，會由改了部署內容的較新 commit 的 CD run 部署，較舊 commit 的 run 最晚在建立 tag 之前因部署內容和 `main` 不同而失敗；只有在較舊 commit 的 run 建立 tag 前的最後一次比對之後才合併的修正，會被略過並以 warning 列出，這時要再 bump（細節見 `infra/README.md` 的「Backend CD」與「Web CD」）。

backend 改版號請在 `apps/backend` 執行 `uv version --bump patch`（或 `minor`、`major`）：`uv.lock` 也記錄了專案本身的版號，只改 `pyproject.toml` 會讓 CI 的 `uv sync --locked` 失敗；手動改了就接著執行 `uv lock`。

### Commit 風格

使用正體中文撰寫 Conventional Commits：`<type>(<scope>): <描述>`

常用 type：`feat`（新功能）、`fix`（修正）、`refactor`（重構）、`docs`（文件）、`chore`（雜項）、`ci`（CI/CD）、`test`（測試）、`style`（排版）。

description（body）使用列點格式，例如：

```text
refactor(web): 路由扁平化，landing 頁移至根路徑

- 移除 /intro/* 中介層，/ 直接呈現產品介紹
- SPA 入口由 /app/web 簡化為 /app
```

### 鐵的紀律：Spectra SDD 工作流

所有功能變更皆須走 `propose → apply ⇄ ingest → archive` 流程。建立 change 時，若 `openspec/specs/` 已有相關 spec，須在 proposal 的 Modified Capabilities 中自動關聯，確保 archive 時 delta spec 能同步回主 spec。詳細工具用法請參考頂部 Spectra 區塊。
