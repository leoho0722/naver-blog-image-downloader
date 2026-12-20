package contract

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// pythonIdentifierPattern 比對合法的 Python 常數名稱：英文字母或底線開頭，後面接英文字母、數字或底線。
// ReadPythonIntegerConstant 用它擋掉空字串或含特殊字元的名稱，避免組出來的比對規則意外比對到別的東西。
var pythonIdentifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// pythonSourceLine 是 Python 原始碼檔案裡的一行，錯誤訊息用它指出是哪一行。
type pythonSourceLine struct {
	// Number 是這一行在檔案裡的行號 (從 1 開始)。
	Number int
	// Text 是這一行的文字 (已去掉行尾的換行字元)。
	Text string
}

// describePythonSourceLines 把幾行原始碼整理成一句話 (例如「第 3 行 `...`、第 9 行 `...`」)，只用在錯誤訊息。
func describePythonSourceLines(lines []pythonSourceLine) string {
	descriptions := make([]string, 0, len(lines))
	for _, line := range lines {
		descriptions = append(descriptions, fmt.Sprintf("第 %d 行 `%s`", line.Number, line.Text))
	}
	return strings.Join(descriptions, "、")
}

// ReadPythonIntegerConstant 逐行讀 Python 原始碼 source，取出常數 constantName 的整數值 (只以文字讀取，不執行 Python)。
// sourceName 是這份原始碼在 repo 裡的路徑 (例如 apps/backend/src/packager/service.py)，只用在錯誤訊息，不會去讀這個檔案。
//
// 檔案裡必須剛好有一行寫成 `<常數名稱> = <整數>`：從行首開始 (不縮排)、等號兩邊各一個空格、
// 值是沒有前導零的十進位整數、行尾沒有任何東西 (不加型別註記與行尾註解，也不寫運算式)；
// 而且沒有任何其他行也在設定這個常數 (含縮排的設定、型別註記、增量指定，例如 +=)，這樣讀到的值才一定就是 Python 實際使用的值。
// 註解、使用處、兩個等號的比較，以及名稱只是開頭相同的其他常數都不算設定。
//
// 以下情況都回傳 0 與錯誤，錯誤訊息一定寫出檔案 (sourceName)、常數名稱與改法：
// 常數名稱不是合法的 Python 識別字、沒有寫法正確的那一行、有不只一行在設定這個常數 (含其中一行寫法不對)，以及數字大到放不進整數。
//
// 這個函式不接 testing.T、也不讀檔，呼叫端自己讀檔後傳入內容，樣本測試可以直接用內嵌的字串檢查它。
// 目前由 shared 與 aiparser 兩個測試套件用來讀 Python 後端的期限常數 (打包的 PACKAGE_LIFETIME_SECONDS 與任務的 SUBMISSION_LIFETIME_SECONDS)。
func ReadPythonIntegerConstant(sourceName, constantName string, source []byte) (int, error) {
	if !pythonIdentifierPattern.MatchString(constantName) {
		return 0, fmt.Errorf("要從 %s 讀取的常數名稱 %q 不是合法的 Python 識別字 (只能有英文字母、數字與底線，而且不能以數字開頭)；"+
			"請檢查呼叫 ReadPythonIntegerConstant 的合約測試傳入的常數名稱",
			sourceName, constantName)
	}
	quotedName := regexp.QuoteMeta(constantName)
	// exactLinePattern 比對「寫法正確」的設定行，括號裡抓到的是整數的文字。
	exactLinePattern := regexp.MustCompile("^" + quotedName + ` = (0|[1-9][0-9]*)$`)
	// assignmentPattern 比對「看起來在設定這個常數」的行，不論寫法對不對：
	// 可以有縮排，接著是常數名稱，再接型別註記的冒號、等號或增量指定 (例如 +=)；兩個等號 (比較) 與名稱只是開頭相同的其他常數都不算。
	// 它用來在讀不到正確設定行時指出是哪一行寫錯，也用來發現同一個常數被設定了不只一次。
	assignmentPattern := regexp.MustCompile(`^\s*` + quotedName + `\s*(?::|(?:\*\*|//|<<|>>|[-+*/%@&|^])?=(?:[^=]|$))`)

	// settingLines 是所有看起來在設定這個常數的行 (依檔案順序)，exactLines 是其中寫法正確的行。
	var settingLines []pythonSourceLine
	var exactLines []pythonSourceLine
	for index, rawLine := range strings.Split(string(source), "\n") {
		line := pythonSourceLine{Number: index + 1, Text: strings.TrimSuffix(rawLine, "\r")}
		switch {
		case exactLinePattern.MatchString(line.Text):
			settingLines = append(settingLines, line)
			exactLines = append(exactLines, line)
		case assignmentPattern.MatchString(line.Text):
			settingLines = append(settingLines, line)
		}
	}

	fix := fmt.Sprintf("請在 %s 寫一行 `%s = <整數>`，常數要獨立一行、行首不縮排、值是沒有前導零的十進位整數 (不加型別註記與行尾註解，也不寫運算式)；"+
		"真的要改常數名稱或搬動檔案，請同步修改 infra/contract 底下以 ReadPythonIntegerConstant 讀取這個常數的合約測試",
		sourceName, constantName)

	if len(exactLines) == 0 {
		detail := ""
		if len(settingLines) > 0 {
			detail = "檔案裡有這些行看起來在設定它，但寫法不符：" + describePythonSourceLines(settingLines) + "。"
		}
		return 0, fmt.Errorf("%s 讀不到常數 %s：合約測試要從這個檔案裡的 %s 這一行讀出它的值，卻找不到寫法正確的那一行。%s%s",
			sourceName, constantName, constantName, detail, fix)
	}
	if len(settingLines) > 1 {
		return 0, fmt.Errorf("%s 有 %d 行都在設定常數 %s：%s。無法確定哪一行才是 Python 實際使用的值，請只留下一行設定。%s",
			sourceName, len(settingLines), constantName, describePythonSourceLines(settingLines), fix)
	}

	value, err := strconv.Atoi(exactLinePattern.FindStringSubmatch(exactLines[0].Text)[1])
	if err != nil {
		return 0, fmt.Errorf("%s 的常數 %s (第 %d 行 `%s`) 的數字太大，無法當成整數讀取 (%w)。%s",
			sourceName, constantName, exactLines[0].Number, exactLines[0].Text, err, fix)
	}
	return value, nil
}
