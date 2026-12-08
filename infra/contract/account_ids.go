package contract

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// accountIDLength 是 AWS 帳號 ID 的位數；模板與參數檔裡不可以出現剛好這麼多位的數字。
const accountIDLength = 12

// digitRun 比對一段連續的阿拉伯數字，用來找出長得像帳號 ID 的數字。
var digitRun = regexp.MustCompile(`[0-9]+`)

// readRepoText 讀取 repo 裡的一個文字檔 (路徑以 repo 根目錄起算)，找不到 repo 根目錄或讀不到檔案時回傳錯誤。
func readRepoText(relativePath string) (string, error) {
	path, err := RepoPath(relativePath)
	if err != nil {
		return "", fmt.Errorf("找不到 %s 的位置：%w", relativePath, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("讀取 %s 失敗：%w", relativePath, err)
	}
	return string(data), nil
}

// accountIDLines 回傳文字裡每一個「剛好 12 位的連續數字」所在的行號 (從 1 開始)。
// 只回傳行號、不回傳數字本身，這樣失敗訊息印在公開的 CI log 時也不會洩漏疑似的帳號 ID。
func accountIDLines(text string) []int {
	var lines []int
	for _, span := range digitRun.FindAllStringIndex(text, -1) {
		if span[1]-span[0] == accountIDLength {
			lines = append(lines, 1+strings.Count(text[:span[0]], "\n"))
		}
	}
	return lines
}

// CheckNoAccountIdentifiers 檢查 repo 裡的一個檔案 (模板或參數檔，路徑以 repo 根目錄起算) 有沒有 12 位數字，
// 回傳每一處的說明 (沒有任何 12 位數字時回傳空的結果)；找不到檔案或讀不到時回傳錯誤，不會當成「沒問題」略過。
// 帳號 ID 與含帳號 ID 的 ARN 都會被這個檢查抓到；帳號一律要用 ${AWS::AccountId} 取得。
// 說明只指出行號、不顯示數字，以免疑似的帳號 ID 印在公開的 CI log 裡。
func CheckNoAccountIdentifiers(relativePath string) ([]string, error) {
	text, err := readRepoText(relativePath)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, line := range accountIDLines(text) {
		problems = append(problems, fmt.Sprintf("%s 第 %d 行含有 12 位數字，看起來像 AWS 帳號 ID (內容不顯示，以免洩漏)；帳號一律用 ${AWS::AccountId} 取得，不可寫死", relativePath, line))
	}
	return problems, nil
}
