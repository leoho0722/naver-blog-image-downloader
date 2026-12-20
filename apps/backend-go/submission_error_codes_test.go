package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// submissionRequestErrorCodePrefix 是正式檔裡型別名稱的前綴；去掉它之後剩下的就是成員名稱，例如 BodyMissing。
const submissionRequestErrorCodePrefix = "SubmissionRequestErrorCode"

// upperSnakeFromPascal 把 PascalCase 的成員名稱轉成大寫底線的寫法，用來和共用檔的名稱比對，例如 BodyBase64Unusable 轉成 BODY_BASE64_UNUSABLE。
// 規則是：大寫字母前面要插入底線，但只有前一個字元是小寫字母或數字，或前一個字元也是大寫、而且後一個字元是小寫時才插入
// （例如 BlogURLNotString 的 N 前面要插入，URL 的 L 後面不插入）。最後整串轉成大寫。
func upperSnakeFromPascal(name string) string {
	characters := []rune(name)
	var builder strings.Builder
	for index, character := range characters {
		if index > 0 && unicode.IsUpper(character) {
			previous := characters[index-1]
			nextIsLower := index+1 < len(characters) && unicode.IsLower(characters[index+1])
			if unicode.IsLower(previous) || unicode.IsDigit(previous) || (unicode.IsUpper(previous) && nextIsLower) {
				builder.WriteRune('_')
			}
		}
		builder.WriteRune(character)
	}
	return strings.ToUpper(builder.String())
}

// readSubmissionRequestErrorCodeConstants 用 go/parser 讀正式檔 submission_error_codes.go，回傳每個 SubmissionRequestErrorCode 常數的「名稱 → 數值」。
// 名稱已去掉型別前綴並轉成大寫底線（例如 BODY_MISSING）。常數沒有寫成整數字面值，或名稱、數值重複時，都讓測試失敗。
func readSubmissionRequestErrorCodeConstants(t testing.TB) map[string]int {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "submission_error_codes.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 submission_error_codes.go 失敗：%v", err)
	}
	values := make(map[string]int)
	constantNames := make(map[int]string)
	for _, declaration := range file.Decls {
		genDeclaration, ok := declaration.(*ast.GenDecl)
		if !ok || genDeclaration.Tok != token.CONST {
			continue
		}
		for _, spec := range genDeclaration.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			typeIdent, ok := valueSpec.Type.(*ast.Ident)
			if !ok || typeIdent.Name != "SubmissionRequestErrorCode" {
				continue
			}
			constantName := valueSpec.Names[0].Name
			if len(valueSpec.Values) != 1 {
				t.Fatalf("常數 %s 必須寫出一個整數字面值", constantName)
			}
			literal, ok := valueSpec.Values[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.INT {
				t.Fatalf("常數 %s 的數值必須寫成整數字面值，不可用 iota 或運算式", constantName)
			}
			value, err := strconv.Atoi(literal.Value)
			if err != nil {
				t.Fatalf("常數 %s 的數值 %s 無法轉成整數：%v", constantName, literal.Value, err)
			}
			name := upperSnakeFromPascal(strings.TrimPrefix(constantName, submissionRequestErrorCodePrefix))
			if _, exists := values[name]; exists {
				t.Fatalf("正式檔的成員名稱重複：%s", name)
			}
			if other, exists := constantNames[value]; exists {
				t.Fatalf("正式檔的數值 %d 重複：%s 與 %s", value, other, constantName)
			}
			values[name] = value
			constantNames[value] = constantName
		}
	}
	return values
}

// TestSubmissionRequestErrorCodesMatchSharedCodes 確認正式檔的每個錯誤代碼，名稱、數值與說明都和共用檔的 codes 逐一相同；多的或少的都會列出來。
// spectra-scenario: photo-jobs / Every implementation agrees on the shared submission cases
func TestSubmissionRequestErrorCodesMatchSharedCodes(t *testing.T) {
	shared := loadSharedSubmissionRequestErrors(t)
	source := readSubmissionRequestErrorCodeConstants(t)

	sharedNames := make(map[string]bool, len(shared.Codes))
	for _, code := range shared.Codes {
		sharedNames[code.Name] = true
	}
	// 共用檔的每一筆：正式檔必須有同名的常數，而且數值相同。
	for _, code := range shared.Codes {
		sourceValue, exists := source[code.Name]
		if !exists {
			t.Errorf("共用檔的代碼 %s（%d）在正式檔找不到對應的常數", code.Name, code.Value)
			continue
		}
		if sourceValue != code.Value {
			t.Errorf("代碼 %s 的數值不同：正式檔是 %d，共用檔是 %d", code.Name, sourceValue, code.Value)
		}
	}
	// 正式檔多出來的常數也要列出來；排序後再輸出，錯誤訊息的順序才會穩定。
	for _, name := range slices.Sorted(maps.Keys(source)) {
		if !sharedNames[name] {
			t.Errorf("正式檔的常數 %s（%d）在共用檔 codes 裡找不到", name, source[name])
		}
	}
	// 共用檔的每一筆：查得到的說明必須和共用檔的 meaning 逐字相同。
	for _, code := range shared.Codes {
		if got := SubmissionRequestErrorMeaning(SubmissionRequestErrorCode(code.Value)); got != code.Meaning {
			t.Errorf("代碼 %s（%d）的說明不同：正式檔是 %q，共用檔是 %q", code.Name, code.Value, got, code.Meaning)
		}
	}
	// 說明對照表的筆數必須和共用檔的 codes 一樣多。
	if len(submissionRequestErrorMeanings) != len(shared.Codes) {
		t.Errorf("說明對照表有 %d 筆，共用檔 codes 有 %d 筆，筆數必須相同", len(submissionRequestErrorMeanings), len(shared.Codes))
	}
}

// TestSubmissionRequestErrorMeaningOfUnknownCode 確認查不到的代碼（沒有定義的 2000 與 1001）回傳「未知的錯誤代碼」，而且不會當機。
// spectra-scenario: photo-jobs / Look up the meaning of an unknown code
func TestSubmissionRequestErrorMeaningOfUnknownCode(t *testing.T) {
	cases := []struct {
		// name 是這筆案例的說明，失敗時用來指出是哪一個數值。
		name string
		// value 是要查的數值，這裡放的都是沒有定義的代碼。
		value SubmissionRequestErrorCode
	}{
		{name: "2000 留空不用", value: SubmissionRequestErrorCode(2000)},
		{name: "1001 屬於打包的代碼區段", value: SubmissionRequestErrorCode(1001)},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := SubmissionRequestErrorMeaning(testCase.value); got != "未知的錯誤代碼" {
				t.Errorf("查詢代碼 %d 的說明：實際是 %q，預期是 %q", testCase.value, got, "未知的錯誤代碼")
			}
		})
	}
}

// TestUpperSnakeFromPascal 確認名稱轉換的規則：底線插在正確的位置，才能和共用檔的成員名稱對得上。
func TestUpperSnakeFromPascal(t *testing.T) {
	cases := []struct {
		// input 是 PascalCase 的成員名稱，例如 BodyBase64Unusable。
		input string
		// want 是轉換後應該得到的大寫底線名稱，例如 BODY_BASE64_UNUSABLE。
		want string
	}{
		{input: "BodyMissing", want: "BODY_MISSING"},
		{input: "BodyBase64Unusable", want: "BODY_BASE64_UNUSABLE"},
		{input: "BodyNotJSON", want: "BODY_NOT_JSON"},
		{input: "BlogURLNotString", want: "BLOG_URL_NOT_STRING"},
		{input: "IdempotencyKeyNotUUID", want: "IDEMPOTENCY_KEY_NOT_UUID"},
	}
	for _, testCase := range cases {
		t.Run(testCase.input, func(t *testing.T) {
			if got := upperSnakeFromPascal(testCase.input); got != testCase.want {
				t.Errorf("upperSnakeFromPascal(%q) 得到 %q，預期是 %q", testCase.input, got, testCase.want)
			}
		})
	}
}
