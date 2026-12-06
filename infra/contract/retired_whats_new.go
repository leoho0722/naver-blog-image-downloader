package contract

import (
	"fmt"
	"strings"
)

const (
	// retiredWhatsNewCondition 是已移除的 What's New 路由條件的名稱，模板不能再宣告它。
	retiredWhatsNewCondition = "HasWhatsNewRoute"
	// RetiredWhatsNewWord 是已移除的 What's New 功能在路由與 S3 key 裡的字樣 (全小寫)；
	// 比對前一律先把文字轉成小寫，所以 whatsNew 與 whatsnew/ 都會被抓到。
	RetiredWhatsNewWord = "whatsnew"
)

// FindRetiredWhatsNewTraces 檢查模板有沒有已移除的 What's New 的痕跡，回傳每一處的說明 (沒有痕跡時回傳空的結果)：
// 不能宣告 HasWhatsNewRoute 條件，而且模板裡的任何文字 (含 mapping 的鍵，不含 YAML 註解) 都不能含 whatsnew (不分大小寫)，
// 不論它在哪個條件下才會建立：資源名稱、路由鍵、呼叫權限的來源、政策的資源與條件值都涵蓋。
func FindRetiredWhatsNewTraces(tpl *Template) []string {
	var problems []string
	if _, declared := tpl.Conditions[retiredWhatsNewCondition]; declared {
		problems = append(problems, fmt.Sprintf("模板不應該宣告條件 %s：What's New 已經移除", retiredWhatsNewCondition))
	}
	for _, text := range CollectStrings(tpl.Document) {
		if strings.Contains(strings.ToLower(text), RetiredWhatsNewWord) {
			problems = append(problems, fmt.Sprintf("模板仍然含有已移除的 What's New 內容 (出現在 %q)", text))
		}
	}
	return problems
}
