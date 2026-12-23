## Why

「使用 AI 解析」會把文章內容的文字特徵送到 Anthropic。隱私政策的跨境傳輸章節只寫了 AWS 的保障措施，還註明「不涵蓋傳送給 Anthropic 的內容」，沒有說明歐盟／EEA 使用者的資料傳到 Anthropic 時依據什麼（#45）。

查證 Anthropic 公開的條款後（2026-12-23），保障措施已經存在：Anthropic 的資料處理附約（DPA）納入了歐盟的標準契約條款（SCC），而附約是商業服務條款的一部分，用 API 金鑰呼叫就適用，不必另外簽署。所以只需要如實寫出來。

同一頁另有兩句指錯文件：「第三方服務」章節請使用者參閱 Anthropic 的隱私政策，「資料用途」章節也請使用者看各個第三方服務的隱私政策。但 Anthropic 那份政策（2026-12-10 生效）寫明不適用於代客戶處理的內容，那些內容依客戶合約處理。

## What Changes

- 四個語系的「跨境資料傳輸」章節各加一段，並刪掉 AWS 那一段裡「不涵蓋 Anthropic」的括號說明。
- 四個語系的「第三方服務」章節，Anthropic 那一段的最後一句改成依商業服務條款與資料處理附約處理，並指到「跨境資料傳輸」。
- 四個語系的「資料用途」章節，最後一句把 Anthropic 指到「第三方服務」章節，其他服務仍請使用者參閱它們的隱私政策。
- 頁面的「最後更新」日期改成四個語系文案定稿（最後一次修改內容）當天，以台北時間為準。
- 內文的長網址在窄螢幕自動換行。

**採用 SCC，不採用「使用者明確同意」**：明確同意要先告知傳輸的風險，現在的開關旁沒有這種說明；送出的又是部落格文章的文字，可能包含作者的資料，開啟開關的人不能代替作者同意。

### 新增的段落（請審閱）

插入在 AWS 那一段的前面。

**正體中文**

> 您開啟「使用 AI 解析」時，傳送給 Anthropic 的內容可能在 EU/EEA 以外的地區（包括美國）處理。對於 EU/EEA 使用者，這部分的跨境傳輸以 Anthropic 資料處理附約（Data Processing Addendum）所納入的 Standard Contractual Clauses（SCC）作為 GDPR 第 46 條下的適當保障措施；該附約是 Anthropic 商業服務條款（Commercial Terms of Service）的一部分，全文見 https://www.anthropic.com/legal/data-processing-addendum 。

**英文**

> When you turn on "Use AI photo extraction", the content sent to Anthropic may be processed outside the EU/EEA, including in the United States. For users located in the EU/EEA, this transfer relies on the Standard Contractual Clauses (SCC) incorporated in Anthropic's Data Processing Addendum as the appropriate safeguard under GDPR Article 46. The addendum is part of Anthropic's Commercial Terms of Service; the full text is available at https://www.anthropic.com/legal/data-processing-addendum .

**日文**

> 「AIで写真を解析」をオンにした場合、Anthropic へ送信される内容は、EU/EEA 域外（米国を含む）で処理されることがあります。EU または EEA 域内の利用者について、この越境移転は、Anthropic のデータ処理補遺書（Data Processing Addendum）に組み込まれた Standard Contractual Clauses（SCC）を GDPR 第 46 条の適切な保護措置として利用します。同補遺書は Anthropic の商用サービス利用規約（Commercial Terms of Service）の一部であり、全文は https://www.anthropic.com/legal/data-processing-addendum でご確認いただけます。

**韓文**

> "AI로 사진 분석"을 켠 경우 Anthropic으로 전송되는 내용은 EU/EEA 이외의 지역(미국 포함)에서 처리될 수 있습니다. EU 또는 EEA 거주 사용자의 경우, 이 국외 이전은 Anthropic의 데이터 처리 부록(Data Processing Addendum)에 포함된 Standard Contractual Clauses(SCC)를 GDPR 제46조에 따른 적절한 보호조치로 삼습니다. 해당 부록은 Anthropic 상용 서비스 약관(Commercial Terms of Service)의 일부이며, 전문은 https://www.anthropic.com/legal/data-processing-addendum 에서 확인하실 수 있습니다.

### 「第三方服務」章節修改的句子（請審閱）

取代 Anthropic 那一段的最後一句。

| 語系 | 原本 | 改成 |
| --- | --- | --- |
| 正體中文 | Anthropic 自身如何處理收到的資料，請另行參閱其隱私政策。 | Anthropic 依其商業服務條款（Commercial Terms of Service）與資料處理附約（Data Processing Addendum）處理收到的資料，詳見「跨境資料傳輸」。 |
| 英文 | For how Anthropic itself handles the data it receives, please refer to its own privacy policy. | Anthropic handles the data it receives under its Commercial Terms of Service and Data Processing Addendum; see "Cross-border data transfers" for details. |
| 日文 | Anthropic 自身によるデータの取り扱いについては、同社のプライバシーポリシーをご参照ください。 | Anthropic は、受け取ったデータを同社の商用サービス利用規約（Commercial Terms of Service）とデータ処理補遺書（Data Processing Addendum）に基づいて取り扱います。詳しくは「越境データ移転」をご参照ください。 |
| 韓文 | Anthropic 자체의 데이터 처리 방식은 해당 회사의 개인정보 처리방침을 참조하시기 바랍니다. | Anthropic은 전달받은 데이터를 상용 서비스 약관(Commercial Terms of Service)과 데이터 처리 부록(Data Processing Addendum)에 따라 처리합니다. 자세한 내용은 "개인정보의 국외 이전"을 참조하시기 바랍니다. |

### 「資料用途」章節修改的句子（請審閱）

取代最後一段的後半句；前半句「不將任何蒐集資料用於 AI 模型訓練」不變。

| 語系 | 原本 | 改成 |
| --- | --- | --- |
| 正體中文 | 第三方服務自身的資料處理另請參閱其隱私政策。 | 第三方服務自身的資料處理，Anthropic 的部分詳見「第三方服務」，其他服務另請參閱其隱私政策。 |
| 英文 | How third-party services may process data on their own side is subject to their respective privacy policies. | How third-party services may process data on their own side is subject to their respective privacy policies, except for Anthropic, which is covered under "Third-party services". |
| 日文 | 第三者サービス側でのデータ処理については、それぞれのプライバシーポリシーをご参照ください。 | 第三者サービス側でのデータ処理については、Anthropic は「第三者サービス」を、その他のサービスはそれぞれのプライバシーポリシーをご参照ください。 |
| 韓文 | 제3자 서비스 측의 데이터 처리는 각 서비스의 개인정보 처리방침을 참조하시기 바랍니다. | 제3자 서비스 측의 데이터 처리에 대해서는 Anthropic의 경우 "제3자 서비스"를, 그 외 서비스는 각 서비스의 개인정보 처리방침을 참조하시기 바랍니다. |

**版號**：Web minor。和 change `harden-web-client-edge-cases` 一起上線時，合併成一次 `1.10.0`。

## Capabilities

### New Capabilities

（無）

### Modified Capabilities

- `web-privacy-policy`：`dataTransfer` 章節要分別寫出 AWS 與 Anthropic 的傳輸保障措施；第三方清單補上 Anthropic；`dataUsage` 章節把 Anthropic 的資料處理指到第三方清單。

## Impact

- Affected specs: web-privacy-policy
- Affected code:
  - Modified: apps/web/src/lib/i18n/messages/zh-TW.json, apps/web/src/lib/i18n/messages/en.json, apps/web/src/lib/i18n/messages/ja.json, apps/web/src/lib/i18n/messages/ko.json, apps/web/src/lib/config/privacy-policy.ts, apps/web/src/components/privacy/PrivacyPolicySection.tsx, apps/web/src/__tests__/lib/i18n/privacy-parity.test.ts, apps/web/package.json
  - New: none
  - Removed: none
- 部署：Web CD。後端與送給 Anthropic 的內容不變。
- 關聯 issue：#45。
