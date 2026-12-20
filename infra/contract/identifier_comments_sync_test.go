package contract

import (
	"os"
	"strings"
	"testing"
)

// identifierCommentGuardMarker 是兩份識別字註解看守共用段落的開頭：從這一行到檔案結尾必須逐字相同。
const identifierCommentGuardMarker = "// missingComment 是一個沒有自己上方註解的識別字。"

// TestIdentifierCommentGuardsMatch 確認 apps/backend-go 與 infra/contract 的識別字註解看守逐字相同。
// 兩個 Go 模組不能互相匯入測試程式，所以各放一份；只改一邊時，兩個模組會照不同的規則檢查而沒有人發現。
// 這支測試在根套件，Backend Go CI 跑 infra/contract 的根套件，所以只改 apps/backend-go 那份也會被擋下。
func TestIdentifierCommentGuardsMatch(t *testing.T) {
	// sharedPart 讀出一份看守從 identifierCommentGuardMarker 開始到結尾的內容
	sharedPart := func(parts ...string) string {
		path, err := RepoPath(parts...)
		if err != nil {
			t.Fatalf("找不到 repo 根目錄：%v", err)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("讀取 %s 失敗：%v", path, err)
		}
		text := string(content)
		if count := strings.Count(text, identifierCommentGuardMarker); count != 1 {
			t.Fatalf("%s 必須剛好有一行「%s」作為共用段落的開頭，實際有 %d 行", path, identifierCommentGuardMarker, count)
		}
		return text[strings.Index(text, identifierCommentGuardMarker):]
	}
	backendGo := sharedPart("apps", "backend-go", "identifier_comments_test.go")
	contract := sharedPart("infra", "contract", "identifier_comments_test.go")
	if backendGo == contract {
		return
	}
	backendGoLines := strings.Split(backendGo, "\n")
	contractLines := strings.Split(contract, "\n")
	for index := 0; index < len(backendGoLines) || index < len(contractLines); index++ {
		var left, right string
		if index < len(backendGoLines) {
			left = backendGoLines[index]
		}
		if index < len(contractLines) {
			right = contractLines[index]
		}
		if left != right {
			t.Fatalf("兩份識別字註解看守從共用段落開頭算起第 %d 行不同，改規則時兩份要一起改：\napps/backend-go：%s\ninfra/contract：%s", index+1, left, right)
		}
	}
	// 逐行比對都相同卻不相等，只剩結尾多一個空行的情況
	t.Fatal("兩份識別字註解看守的共用段落只差在結尾的空行，請讓兩份的結尾一致")
}
