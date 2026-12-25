## MODIFIED Requirements

### Requirement: Required privacy content topics

`privacy.sections` SHALL 至少包含下列 `id` 的章節。順序由維護者決定，但四個語系 SHALL 一致：

- `dataCollection`：蒐集哪些類別的資料
- `dataUsage`：使用資料的目的。說明第三方服務自身怎麼處理資料時，Anthropic 的部分 SHALL 指到 `thirdParty` 章節
- `thirdParty`：處理資料的第三方服務，逐一寫出名稱。AWS 的部分 SHALL 寫明網站與 API 經由 Amazon CloudFront 提供。Anthropic 的部分 SHALL 寫明它依商業服務條款（Commercial Terms of Service）與資料處理附約（Data Processing Addendum）處理收到的資料，SHALL NOT 請使用者參閱它的隱私政策，因為那份政策不適用於代客戶處理的內容
- `dataTransfer`：說明資料的跨境傳輸（GDPR 第 13 條第 1 項 (f)、PIPA 第 17 條），並 SHALL 分別寫出 AWS 與 Anthropic 的傳輸保障措施。Anthropic 的部分 SHALL 寫明只在使用者開啟「使用 AI 解析」時傳送、內容可能在 EU/EEA 以外的地區處理、保障措施是 Anthropic 資料處理附約（Data Processing Addendum）納入的 Standard Contractual Clauses（SCC），以及附約全文的網址。SHALL 寫明使用者的請求會經過離使用者較近的 CloudFront 節點，節點可能不在後端所在的 AWS 區域，擷取與打包仍在維運者選定的 AWS 區域執行
- `retention`：資料保存多久、怎麼刪除，包括專案停止時會刪除雲端上所有紀錄的承諾
- `security`：基本的安全措施（傳輸加密，以及依平台預設的靜態加密）
- `userRights`：使用者可以自己做的事，並明確說明專案沒有蒐集可識別身分的資料，所以無法逐一依使用者履行 GDPR 第 15 至 20 條的權利
- `children`：對兒童資料的立場，並提到 COPPA、PIPA 與 GDPR 的年齡門檻不同
- `legalBasis`：對 EU/EEA 使用者依據的 GDPR 第 6 條法律基礎，以及其他司法管轄區的適用說明
- `changes`：政策變更怎麼公告，以及公告後繼續使用的效果

每個章節的內容 SHALL 如實描述專案實際的資料處理方式，SHALL NOT 寫出營運上做不到的未來或絕對承諾，例如無條件逐一刪除匿名紀錄。

專案只有 Web app 與 AWS Lambda 後端，所以政策內容 SHALL NOT 宣稱蒐集或處理只存在於行動版 App 的資料類別。具體來說，任何章節都 SHALL NOT 提到匿名裝置識別碼、Firebase Authentication、Cloud Firestore 操作紀錄、Firebase Crashlytics 當機報告、從 App 設定畫面清除的裝置快取，或以解除安裝 App 停止蒐集資料。原本讓使用者在 App 與 Web 之間選擇的說法（例如「由 App 或 Web 送出」）SHALL 只寫 Web。

#### Scenario: All required section ids present

- **WHEN** 從 `zh-TW.json` 讀取 `privacy.sections`
- **THEN** 陣列裡各物件的 `id` 涵蓋上面清單的每一項

#### Scenario: No mobile-only data practice is claimed

- **WHEN** 檢查四個語系檔案中任一個的所有章節 `body` 文字
- **THEN** 沒有宣稱蒐集匿名裝置識別碼、Firebase Authentication 資料、Cloud Firestore 操作紀錄或 Firebase Crashlytics 當機報告，也沒有要使用者解除安裝 App 或從 App 設定畫面清除快取的說明

#### Scenario: Third-party list matches the surviving stack

- **WHEN** 在任一語系讀取 `thirdParty` 章節
- **THEN** 內容寫出後端使用的 AWS 服務、對 Naver 的聲明，以及只在開啟「使用 AI 解析」時使用的 Anthropic，並且沒有提到 Google LLC 的 Firebase 服務
- **AND** Anthropic 的部分寫出 Commercial Terms of Service 與 Data Processing Addendum

#### Scenario: 資料用途把 Anthropic 的資料處理指到第三方服務章節

- **WHEN** 在任一語系讀取 `dataUsage` 章節
- **THEN** 剛好有一段提到 Anthropic，並寫出該語系 `thirdParty` 章節的標題

#### Scenario: 寫出傳送到 Anthropic 的保障措施

- **WHEN** 在任一語系讀取 `dataTransfer` 章節
- **THEN** 剛好有一段寫出 `https://www.anthropic.com/legal/data-processing-addendum`，同一段也寫出 Anthropic、Data Processing Addendum、Standard Contractual Clauses 與它的縮寫 SCC
- **AND** 那一段寫明開啟「使用 AI 解析」時傳送的內容，可能在 EU/EEA 以外的地區處理
- **AND** 同一個章節寫明沒有開啟「使用 AI 解析」時不會傳送
- **AND** 剛好有另一段寫出 Amazon Web Services 與它的 SCC，那一段沒有提到 Anthropic

#### Scenario: 說明 CloudFront 的處理地區

- **WHEN** 在任一語系讀取 `thirdParty` 與 `dataTransfer` 章節
- **THEN** `thirdParty` 寫出 Amazon CloudFront；`dataTransfer` 寫明使用者的請求會經過離使用者較近的 CloudFront 節點，節點可能不在後端所在的 AWS 區域，擷取與打包仍在維運者選定的 AWS 區域執行
