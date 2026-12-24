## MODIFIED Requirements

### Requirement: Download progress dialog

打包請求進行時，DownloadProgress 元件 SHALL 顯示原生的 modal 對話框。

**打包中**：對話框 SHALL 顯示當地語言的打包文字與提示，以及不確定進度的原生 `<progress>` 元素，它的無障礙名稱是打包文字；在 `prefers-reduced-motion: reduce` 之下，不確定進度的動畫 SHALL 放慢而不是停止。Escape 與其他關閉要求 SHALL NOT 關閉對話框。瀏覽器不讓網頁取消關閉要求、直接關閉對話框時（例如 Chrome 126 到 133 連按 Escape），對話框 SHALL 立刻重新打開，打包 SHALL 繼續，下載狀態 SHALL NOT 被重設。

**結束之後**：打包完成時，SHALL 自動開始瀏覽器下載，對話框 SHALL 顯示包含照片張數的成功摘要與確定按鈕。打包失敗時，對話框 SHALL 顯示錯誤訊息與關閉按鈕。成功與失敗的訊息 SHALL 放在 `role="status"` 的區域裡，讓輔助技術讀出來。在完成與失敗的狀態，按下確定或關閉按鈕，或按 Escape，SHALL 關閉對話框並把下載狀態重設成 idle。

#### Scenario: Show packaging progress

- **WHEN** 打包進行中
- **THEN** modal 對話框顯示打包文字，以及以那段文字命名的不確定進度 `<progress>` 元素

#### Scenario: Escape is ignored while packaging

- **WHEN** 打包進行中，使用者按下 Escape
- **THEN** 對話框保持開啟，打包繼續

#### Scenario: 打包中連按 Escape 不會中斷打包

- **GIVEN** 打包進行中，而瀏覽器會在連按 Escape 時直接關閉對話框，網頁無法取消
- **WHEN** 使用者連按 Escape，對話框被瀏覽器關閉
- **THEN** 對話框立刻重新打開，打包繼續，下載狀態沒有被重設
- **AND** 打包結束之後再按 Escape，對話框關閉，下載狀態回到 idle

#### Scenario: Completion triggers the download and shows a summary

- **WHEN** 12 張照片的打包取得下載網址
- **THEN** 瀏覽器前往下載網址，對話框在 status 區域裡顯示 12 張照片的成功摘要與確定按鈕

#### Scenario: Show error with close button

- **WHEN** 打包失敗
- **THEN** 對話框在 status 區域裡顯示錯誤訊息，並有關閉按鈕

#### Scenario: Escape closes after completion or failure

- **WHEN** 對話框顯示成功摘要或錯誤訊息，使用者按下 Escape
- **THEN** 對話框關閉，下載階段回到 idle
