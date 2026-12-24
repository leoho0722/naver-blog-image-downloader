## 1. 文案

- [x] 1.1 記錄使用者的確認，寫在這個任務下方：採用標準契約條款作為傳輸依據的日期，以及審閱文案的日期與範圍。範圍包括四個語系的新段落、刪掉的括號，以及「第三方服務」與「資料用途」修改的句子；日文與韓文有沒有逐段看過，照實記錄。
  - 驗證：合併之前這份紀錄已經填好；記錄之後文案再有修改，就重新審閱並補記。
  - 紀錄（2026-12-24）：PR 說明列出四語新文字，並寫明合併前需要確認文案、同意以標準契約條款作為傳輸依據。使用者在這之後指示「六個 PR 都合併」，沒有另外說明審閱的範圍，也沒有說明日文與韓文是否逐段看過。所以合併之前這份紀錄還沒有填完，合併之後才由使用者補充。
  - 紀錄（2026-12-24，合併並上線之後）：使用者同意採用標準契約條款作為傳輸依據，並確認正體中文、英文、日文、韓文四個語系的文案都逐段看過，範圍是「跨境資料傳輸」的新段落，以及「第三方服務」與「資料用途」修改的句子。詢問時漏列了「跨境資料傳輸」刪掉的括號（AWS 那一段的「不涵蓋 Anthropic」），所以這一項沒有使用者的明確確認，任務以這個狀態結案。上線的文字與 proposal 請使用者審閱的文字逐字相同，`web-v1.10.0` 之後沒有再修改。
- [x] 1.2 修改既有需求「Required privacy content topics」，依設計「傳輸依據採標準契約條款」，把 proposal 的四段新文字與八個修改的句子放進各語系：
  - 刪掉 AWS 那一段裡「不涵蓋 Anthropic」的括號說明。
  - 新測試逐語系、逐段檢查「寫出傳送到 Anthropic 的保障措施」：含附約網址的段落剛好一段，同一段有 `Anthropic`、`Data Processing Addendum`、`Standard Contractual Clauses`、`SCC`、該語系的 `blogInputAiPhotoParser` 文字與「可能在 EU/EEA 以外的地區處理」的片語，整個章節有「沒有開啟就不會傳送」的片語；含 `Amazon Web Services` 的段落剛好一段，有 `SCC`、沒有 `Anthropic`。
  - 另一個新測試檢查「Third-party list matches the surviving stack」：`thirdParty` 含有 `AWS Lambda`、`S3`、`Naver`、`Anthropic`、該語系的 `blogInputAiPhotoParser` 文字、`Commercial Terms of Service` 與 `Data Processing Addendum`，不含 `Google LLC` 與 `Firebase`。
  - 第三個新測試檢查「資料用途把 Anthropic 的資料處理指到第三方服務章節」：`dataUsage` 剛好一段提到 `Anthropic`，同一段有該語系 `thirdParty` 的標題。
  - 同一條需求另外兩個還沒有測試的情境一起補上：「All required section ids present」與「No mobile-only data practice is claimed」。後者檢查四個語系都沒有 `Firebase`、`Crashlytics` 與 `Firestore`，並逐語系列出裝置識別碼與解除安裝 App 的完整片語；韓文的「삭제하면」與英文的 `app` 在現有內容裡是正常用法，不能當成禁用字。
  - 驗證：前三個新測試在修改之前失敗、之後通過；其他兩個的內容現在就符合，前後都通過；四語系對齊的既有測試不修改就通過。

## 2. 畫面與上線

- [x] 2.1 [after: 1.2] 依設計「不算重大變更，照一般流程上線」完成頁面：
  - 內文的長網址自動換行；最後更新日期改成四個語系文案定稿（最後一次修改內容）當天，以台北時間為準。
  - `apps/web/package.json` 升一次 minor：先執行 `git fetch origin --tags`，從最新的 tag 往上跳（目前是 1.9.3 → 1.10.0），`origin/main` 已經有還沒 tag 的 minor 時沿用；和 change `harden-web-client-edge-cases` 同一個 PR 時只升這一次。
  - PR 描述寫明兩個前提：帳號適用商業服務條款、這次不算重大變更。
  - 驗證：在 Chrome 以 320px 寬與桌面寬度看四個語系，沒有水平捲動，並把結果記在這個任務下方；Web 測試、型別檢查與格式檢查通過；`spectra validate` 通過。本機缺少 LeoKit 時，在不提交的複本裡用假的 LeoKit 模組看畫面；型別檢查、`BlogInputForm` 的測試與完整建置以 PR 的 Web CI 結果為準。
  - 結果（2026-12-24）：`/privacy` 的四個語系在 320px 與 1280px 都沒有水平捲動。Chrome 159（以同網域的 iframe 設定寬度）與 Chromium 131（直接設定視窗寬度）量到的捲動寬度都等於可視寬度；320px 的截圖裡，附約的長網址會在行內換行。最後更新日期顯示 2026-12-24。修改「資料用途」的句子之後以 Chrome 159 重量一次，結果相同。

## 封存時的提醒（不是這次 apply 的任務）

- 封存會以這次的清單覆蓋被修改需求的 `@trace`：提交之前和 `main` 原本的清單取聯集，去掉已經不存在的路徑。
- 封存會拿掉主 spec 檔尾的換行：最後一次封存之後，替 `openspec/specs/*/spec.md` 缺檔尾換行的各補一個。
