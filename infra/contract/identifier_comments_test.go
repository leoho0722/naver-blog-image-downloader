package contract

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 這個檔案看守根目錄 AGENTS.md 的註解規則：每個宣告的識別字（函式內的區域變數除外）都要有自己的上方註解，
// 一則註解不能同時說明兩個以上的識別字（看守只抓得到一行宣告多個名稱；註解文字一次說明兩個名稱的寫法要靠審查）。
// apps/backend-go 的 identifier_comments_test.go 是同一份看守：從 missingComment 的說明開始到檔案結尾必須逐字相同，
// 由 identifier_comments_sync_test.go 的 TestIdentifierCommentGuardsMatch 核對；規則改了，兩份要一起改。
// 看守放在根套件並走訪整個模組，所以只跑根套件的 CI（Backend CI、Backend Go CI、Platform CI）也會檢查子套件的檔案；
// infra/ 底下的改動都會觸發跑整個模組的 Infra CI，缺漏在合併前就會被擋下，不會留到之後讓不相關的 CI 失敗。

// missingComment 是一個沒有自己上方註解的識別字。
type missingComment struct {
	// position 是識別字所在的檔案與行號。
	position token.Position
	// kind 是宣告的種類（例如「struct 欄位」），讓失敗訊息看得出要補哪一種註解。
	kind string
	// name 是識別字的名稱；嵌入的欄位沒有自己的名稱，記成它的型別。
	name string
}

// String 把一筆缺漏寫成「檔案:行號 種類 名稱」，方便在失敗訊息裡直接點過去。
func (missing missingComment) String() string {
	return fmt.Sprintf("%s:%d %s %s", missing.position.Filename, missing.position.Line, missing.kind, missing.name)
}

// hasOwnComment 回報一則上方註解有沒有說明文字。只有編譯指示（例如 //go:embed、//nolint:unused）的註解不算：
// Text 會拿掉這類指示，剩下空字串就代表沒有任何說明。
func hasOwnComment(group *ast.CommentGroup) bool {
	return group != nil && strings.TrimSpace(group.Text()) != ""
}

// findMissingComments 列出一個檔案裡沒有自己上方註解的識別字，依出現順序排列。
// 頂層的函式、方法、型別、常數與變數，函式內的常數與型別，以及任何地方的 struct 欄位與 interface 方法都要檢查；
// 函式內的變數（包括 := 與 var）不檢查。一行宣告多個名稱時，一則註解就會同時說明它們，所以也算缺漏。
func findMissingComments(fileSet *token.FileSet, file *ast.File) []missingComment {
	var found []missingComment
	report := func(position token.Pos, kind, name string) {
		found = append(found, missingComment{position: fileSet.Position(position), kind: kind, name: name})
	}
	checkDeclaration := func(declaration *ast.GenDecl, local bool) {
		if declaration.Tok == token.IMPORT || (local && declaration.Tok == token.VAR) {
			return
		}
		// 沒有括號的單一宣告，註解寫在 const／var／type 關鍵字上方；有括號的群組，群組上方只寫整體用途，每個名稱要各自寫
		grouped := declaration.Lparen.IsValid()
		prefix := ""
		if local {
			prefix = "函式內的"
		}
		for _, spec := range declaration.Specs {
			switch typed := spec.(type) {
			case *ast.TypeSpec:
				if !hasOwnComment(typed.Doc) && (grouped || !hasOwnComment(declaration.Doc)) {
					report(typed.Pos(), prefix+"型別", typed.Name.Name)
				}
			case *ast.ValueSpec:
				kind := prefix + map[token.Token]string{token.CONST: "常數", token.VAR: "變數"}[declaration.Tok]
				if len(typed.Names) > 1 {
					report(typed.Pos(), kind+"（一行宣告多個名稱）", joinNames(typed.Names))
				} else if !hasOwnComment(typed.Doc) && (grouped || !hasOwnComment(declaration.Doc)) {
					report(typed.Pos(), kind, typed.Names[0].Name)
				}
			}
		}
	}
	for _, declaration := range file.Decls {
		switch typed := declaration.(type) {
		case *ast.FuncDecl:
			if !hasOwnComment(typed.Doc) {
				kind := "函式"
				if typed.Recv != nil {
					kind = "方法"
				}
				report(typed.Pos(), kind, typed.Name.Name)
			}
		case *ast.GenDecl:
			checkDeclaration(typed, false)
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.DeclStmt:
			// DeclStmt 只會出現在函式內
			if declaration, ok := typed.Decl.(*ast.GenDecl); ok {
				checkDeclaration(declaration, true)
			}
		case *ast.StructType:
			for _, field := range typed.Fields.List {
				switch {
				case len(field.Names) > 1:
					report(field.Pos(), "struct 欄位（一行宣告多個名稱）", joinNames(field.Names))
				case hasOwnComment(field.Doc):
				case len(field.Names) == 1:
					report(field.Pos(), "struct 欄位", field.Names[0].Name)
				default:
					report(field.Pos(), "嵌入的 struct 欄位", types.ExprString(field.Type))
				}
			}
		case *ast.InterfaceType:
			for _, method := range typed.Methods.List {
				// 沒有名稱的是嵌入的介面或型別集合（例如 error、~int），不是方法，不檢查
				if len(method.Names) > 0 && !hasOwnComment(method.Doc) {
					report(method.Pos(), "interface 方法", method.Names[0].Name)
				}
			}
		}
		return true
	})
	sort.SliceStable(found, func(left, right int) bool { return found[left].position.Offset < found[right].position.Offset })
	return found
}

// joinNames 把一行宣告的多個名稱以逗號串起來，寫進失敗訊息。
func joinNames(names []*ast.Ident) string {
	texts := make([]string, len(names))
	for index, name := range names {
		texts[index] = name.Name
	}
	return strings.Join(texts, ", ")
}

// TestEveryIdentifierHasItsOwnComment 確認這個模組（含子套件與測試，不含 testdata）的每個 Go 檔案都遵守註解規則，
// 失敗時列出每個缺漏的檔案、行號、種類與名稱。
func TestEveryIdentifierHasItsOwnComment(t *testing.T) {
	var paths []string
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == "testdata" {
			return filepath.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(path, ".go") {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("列出 Go 檔案失敗：%v", err)
	}
	if len(paths) == 0 {
		t.Fatal("找不到任何 Go 檔案，看守沒有檢查到東西")
	}
	fileSet := token.NewFileSet()
	var found []string
	for _, path := range paths {
		file, err := parser.ParseFile(fileSet, path, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("解析 %s 失敗：%v", path, err)
		}
		for _, missing := range findMissingComments(fileSet, file) {
			found = append(found, missing.String())
		}
	}
	if len(found) > 0 {
		t.Errorf("下列識別字沒有自己的上方註解（規則見根目錄 AGENTS.md 的「程式碼註解與 log 語言」）：\n%s", strings.Join(found, "\n"))
	}
}

// TestFindMissingCommentsCatchesEachKind 以合成的原始碼確認看守抓得到每一種缺漏，也不會誤判寫好註解的宣告，
// 避免 findMissingComments 壞掉之後 TestEveryIdentifierHasItsOwnComment 空轉通過。
func TestFindMissingCommentsCatchesEachKind(t *testing.T) {
	// source 是合成的原始碼：每一種缺漏各放一個，也放了寫好註解、不該被抓到的宣告。
	const source = `package sample

// documentedConstant 有自己的註解。
const documentedConstant = 1

const bareConstant = 2

// 群組上方的整體說明不算個別的註解。
const (
	// groupedDocumented 有自己的註解。
	groupedDocumented = 3
	groupedBare = 4
)

var first, second = 5, 6

// documentedVariable 有自己的註解。
var documentedVariable = 7

var bareVariable = 8

//go:embed sample.txt
var directiveOnlyVariable string

// documentedType 有自己的註解。
type documentedType struct {
	// documentedField 有自己的註解。
	documentedField int
	bareField int
	left, right int
	//nolint:unused
	directiveOnlyField int
	documentedEmbedded
}

// documentedEmbedded 有自己的註解。
type documentedEmbedded struct{}

type bareType int

// 群組上方的整體說明不算個別的註解。
type (
	// groupedDocumentedType 有自己的註解。
	groupedDocumentedType int
	groupedBareType int
)

// documentedInterface 有自己的註解。
type documentedInterface interface {
	error
	// DocumentedMethod 有自己的註解。
	DocumentedMethod()
	BareMethod()
}

func bareFunction() {
	const localBare = 9
	// localDocumented 有自己的註解。
	const localDocumented = 10
	type localBareType int
	// localDocumentedType 有自己的註解。
	type localDocumentedType int
	var localVariable = 11
	_ = localVariable
	cases := []struct {
		// input 有自己的註解。
		input string
		want string
	}{}
	_ = cases
}

//go:noinline
func directiveOnlyFunction() {}

// documentedMethod 有自己的註解。
func (documentedType) documentedMethod() {}

func (documentedType) bareMethod() {}
`
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, "sample.go", source, parser.ParseComments)
	if err != nil {
		t.Fatalf("解析合成的原始碼失敗：%v", err)
	}
	var got []string
	for _, missing := range findMissingComments(fileSet, file) {
		got = append(got, missing.kind+" "+missing.name)
	}
	want := []string{
		"常數 bareConstant",
		"常數 groupedBare",
		"變數（一行宣告多個名稱） first, second",
		"變數 bareVariable",
		"變數 directiveOnlyVariable",
		"struct 欄位 bareField",
		"struct 欄位（一行宣告多個名稱） left, right",
		"struct 欄位 directiveOnlyField",
		"嵌入的 struct 欄位 documentedEmbedded",
		"型別 bareType",
		"型別 groupedBareType",
		"interface 方法 BareMethod",
		"函式 bareFunction",
		"函式內的常數 localBare",
		"函式內的型別 localBareType",
		"struct 欄位 want",
		"函式 directiveOnlyFunction",
		"方法 bareMethod",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("找到的缺漏和預期不同\n得到：\n%s\n預期：\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
