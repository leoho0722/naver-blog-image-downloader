## ADDED Requirements

### Requirement: Release Notes 直接列出 commit 記錄

四條發版線（backend、backend-go、platform 與 web）的 Release Notes SHALL 以「## 變更記錄」為標題，接著逐行列出這次發版範圍內的 commit，每行是 commit 標題與短 SHA。內容 SHALL 只由 git 的 commit 記錄產生，SHALL NOT 呼叫 AI 服務。發版流程 SHALL NOT 接收任何自訂的 secret。發版完成後另外改寫 Release 的內容不屬於發版流程，SHALL NOT 是建立 tag 與 Release 的條件。

產生 Release Notes 的步驟 SHALL 使用 `main` 上的發版 workflow 所寫的版本，SHALL NOT 從被部署的 commit 載入。產生失敗時，發版 SHALL 失敗，且 SHALL NOT 建立 tag 與 Release。

#### Scenario: 以 commit 記錄產生 Release Notes

- **GIVEN** 這次發版的範圍內有動到 Release Notes 路徑的 commit
- **WHEN** 發版流程產生 Release Notes
- **THEN** 內容依序是「## 變更記錄」、空行與 commit 清單，清單的文字和 commit 標題完全相同

##### Example: 兩個 commit

- **GIVEN** commit 清單是 `- fix(web): 修正下載按鈕 (abc1234)` 與 `- feat(web): 新增預覽 (def5678)`
- **WHEN** 發版流程產生 Release Notes
- **THEN** 內容是「## 變更記錄」、一個空行，以及依原順序排列的這兩行

#### Scenario: 無法取得 commit 清單時不發版

- **GIVEN** commit 清單的檔案不存在
- **WHEN** 發版流程產生 Release Notes
- **THEN** 這個步驟失敗，不建立 tag 與 Release

#### Scenario: 發版流程不接收 secret

- **GIVEN** 四條發版線的 CD 與它們共用的發版 workflow
- **WHEN** 檢查發版 workflow 宣告與引用的 secret，以及呼叫端傳給它的 secret
- **THEN** 三者都是零個
