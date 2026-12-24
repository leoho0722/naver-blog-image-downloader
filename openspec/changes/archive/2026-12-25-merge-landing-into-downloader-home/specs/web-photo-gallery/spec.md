## MODIFIED Requirements

### Requirement: Empty gallery state

沒有照片可以顯示時，相簿 SHALL 在畫面中央顯示訊息。擷取成功但照片清單是空的時，SHALL 開啟相簿並顯示翻譯過的空白狀態，不提供下載操作。開啟相簿時沒有該文章的結果，SHALL 回到輸入網址的頁面。擷取失敗時，SHALL 在輸入網址的頁面顯示錯誤，SHALL NOT 開啟空白的相簿。

#### Scenario: No photos returned from fetch

- **WHEN** 相簿以已完成擷取的空照片清單開啟
- **THEN** 畫面中央顯示翻譯過的「沒有照片」訊息，而且沒有下載操作

#### Scenario: Open the gallery without a result

- **WHEN** 使用者開啟相簿網址，但沒有該文章的結果
- **THEN** 網站回到輸入網址的頁面

##### Example: Open a gallery URL in a fresh tab

- **GIVEN** 分頁裡沒有 `sample-post` 的結果
- **WHEN** 使用者開啟 `/gallery/sample-post`
- **THEN** 網站回到 `/`

#### Scenario: Show a failed read on the blog input

- **WHEN** 使用者送出文章，而擷取回報失敗
- **THEN** 網站停在輸入網址的頁面，並顯示擷取錯誤

##### Example: Display the failed task error

- **GIVEN** 使用者開啟 AI 開關並送出一篇公開文章
- **WHEN** 狀態回應有 `status: "failed"` 與 `result.errors: ["無法讀取文章"]`
- **THEN** 輸入網址的頁面顯示 `無法讀取文章`
