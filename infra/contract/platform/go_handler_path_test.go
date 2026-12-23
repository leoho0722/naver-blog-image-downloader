package platform

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// GoHandlerSourceFile 是 Go 處理器宣告 AI 路由路徑的原始碼檔案，以 repo 根目錄起算，測試用 contract.RepoPath 組出實際的檔案位置；
	// 它屬於 Go 後端發版線，不在這個套件的檢查範圍，這個套件只讀它的 goHandlerPathConstantName 常數的字串值，不執行 Go。
	GoHandlerSourceFile = "apps/backend-go/http.go"
	// goHandlerPathConstantName 是 GoHandlerSourceFile 裡存放 AI 路由路徑的常數名稱。
	goHandlerPathConstantName = "agentPhotoPath"
)

// goHandlerPathResult 是「讀 Go 處理器的路徑」的結果：讀到了路徑，或是讀不到的原因，兩者只會有一個有值。
type goHandlerPathResult struct {
	// Path 是 GoHandlerSourceFile 裡 goHandlerPathConstantName 這個常數的字串值，讀取失敗時是空字串。
	Path string
	// Err 是讀取失敗的原因 (訊息裡有檔案路徑、常數名稱與該怎麼改)，讀取成功時是 nil。
	Err error
}

// goHandlerAgentPathResult 是 AI 路由的路徑 (取自 Go 處理器)，在這個套件載入時讀一次，用到 AI 路由的測試都用它。
// 讀成功時，api_gateway_test.go 的 aiRouteKey、apiAgentRoute 與依它們組出的 apiRoutes、apiGatewayCases 都以它的 Path 為準 (Go 會依相依順序先算它，再算那些變數)；
// 讀失敗時 Path 是空字串，所以用到這些變數的測試都要先呼叫 requireGoHandlerPath，不會拿空字串組出的路由來比對。
var goHandlerAgentPathResult = readGoHandlerPath()

// requireGoHandlerPath 確認 Go 處理器的路徑讀得到，讀不到就讓呼叫它的測試立刻失敗並印出原因，不 panic、不略過。
// 用到 aiRouteKey、apiAgentRoute、apiRoutes 或 apiGatewayCases 的測試，第一行都要呼叫它：路徑讀失敗時這些變數是用空字串組出來的，
// 拿去比對模板，失敗訊息會指向錯誤的原因。和 AI 路由無關的測試不呼叫，照常執行，一次就看得到所有結果。
func requireGoHandlerPath(t *testing.T) {
	t.Helper()
	if goHandlerAgentPathResult.Err != nil {
		t.Fatal(goHandlerAgentPathResult.Err)
	}
}

// readGoHandlerPath 讀 repo 裡 Go 處理器的原始碼 (GoHandlerSourceFile)，取出常數 goHandlerPathConstantName 的字串值。
// 找不到 repo 根目錄、讀不了檔案，或常數讀不出來 (見 readGoStringConstant) 時，結果的 Err 說明原因，Path 是空字串。
func readGoHandlerPath() goHandlerPathResult {
	file, err := contract.RepoPath(GoHandlerSourceFile)
	if err != nil {
		return goHandlerPathResult{Err: fmt.Errorf("找不到 %s 的位置 (要從裡面讀常數 %s)：%w", GoHandlerSourceFile, goHandlerPathConstantName, err)}
	}
	source, err := os.ReadFile(file)
	if err != nil {
		return goHandlerPathResult{Err: fmt.Errorf("讀取 %s 失敗 (要從裡面讀常數 %s)：%w", GoHandlerSourceFile, goHandlerPathConstantName, err)}
	}
	path, err := readGoStringConstant(GoHandlerSourceFile, source, goHandlerPathConstantName)
	if err != nil {
		return goHandlerPathResult{Err: err}
	}
	return goHandlerPathResult{Path: path}
}

// goConstantDeclaration 是在 Go 原始碼最上層找到的一個 const 宣告：它在哪一組 const 規格裡，以及是那一組裡的第幾個名稱。
type goConstantDeclaration struct {
	// Spec 是宣告這個常數的那一組 const 規格 (單獨一行 const，或 const 區塊裡的一行)。
	Spec *ast.ValueSpec
	// Index 是這個常數的名稱在 Spec.Names 裡的位置；它的值是 Spec.Values 裡相同位置的運算式。
	Index int
}

// readGoStringConstant 以 go/parser 解析 Go 原始碼 source，取出最上層的 const 常數 constantName 的字串值 (不執行 Go、不做型別檢查)。
// fileName 只用在錯誤訊息與行號 (例如 apps/backend-go/http.go)，不會去讀這個檔案。
// 只看最上層的 const 宣告 (單獨一行或 const 區塊裡的一行都算)；用 var 宣告的、寫在函式裡面的、名稱只是長得像的都不算。
// 以下情況都回傳錯誤，錯誤訊息一定寫出檔案 (fileName) 與常數名稱 (constantName)，並說明要怎麼改：
//   - 原始碼不是合法的 Go。
//   - 找不到這個常數。
//   - 最上層宣告了不只一次，無法確定要讀哪一個。
//   - 它的值不是單一個字串字面值，例如其他常數相加、函式呼叫、iota、沒有寫值，或是數字。
//
// 這個函式不接 testing.T、也不讀檔，樣本測試可以直接用內嵌的字串檢查它。
func readGoStringConstant(fileName string, source []byte, constantName string) (string, error) {
	fileSet := token.NewFileSet()
	parsed, err := parser.ParseFile(fileSet, fileName, source, parser.SkipObjectResolution)
	if err != nil {
		return "", fmt.Errorf("%s 讀不出常數 %s：這個檔案不是合法的 Go 原始碼 (%w)；請先修正檔案的語法錯誤", fileName, constantName, err)
	}

	var declarations []goConstantDeclaration
	for _, declaration := range parsed.Decls {
		general, isGeneral := declaration.(*ast.GenDecl)
		if !isGeneral || general.Tok != token.CONST {
			continue
		}
		for _, spec := range general.Specs {
			valueSpec, isValueSpec := spec.(*ast.ValueSpec)
			if !isValueSpec {
				continue
			}
			for index, name := range valueSpec.Names {
				if name.Name == constantName {
					declarations = append(declarations, goConstantDeclaration{Spec: valueSpec, Index: index})
				}
			}
		}
	}

	switch len(declarations) {
	case 0:
		return "", fmt.Errorf("%s 找不到常數 %s：AI 路由的路徑是從這個常數讀出來的，請在 %s 的最上層用 const 宣告它，例如 const %s = \"/路徑\"；"+
			"用 var 宣告、寫在函式裡面或改了名稱都讀不到，真的要改名請同步修改 infra/contract/platform/go_handler_path_test.go 的 goHandlerPathConstantName",
			fileName, constantName, fileName, constantName)
	case 1:
		// 剛好一個，繼續檢查它的值。
	default:
		return "", fmt.Errorf("%s 的最上層宣告了 %d 次常數 %s，無法確定要讀哪一個：請只留下一個 const %s = \"/路徑\"",
			fileName, len(declarations), constantName, constantName)
	}

	declaration := declarations[0]
	line := fileSet.Position(declaration.Spec.Pos()).Line

	// 名稱與值的數量不一致時 (最常見的是省略值，沿用前一個常數的運算式)，這個常數沒有自己的值，value 維持 nil。
	var value ast.Expr
	if len(declaration.Spec.Values) == len(declaration.Spec.Names) {
		value = declaration.Spec.Values[declaration.Index]
	}
	literal, isLiteral := value.(*ast.BasicLit)
	if !isLiteral || literal.Kind != token.STRING {
		actual := "沒有寫出這個常數自己的值"
		if value != nil {
			actual = types.ExprString(value)
		}
		return "", fmt.Errorf("%s 的常數 %s (第 %d 行) 的值不是單一個字串字面值，實際寫的是：%s；"+
			"請把它寫成單一個字串字面值，例如 const %s = \"/路徑\"，不要用其他常數相加、函式呼叫、iota 或省略值 (這個檢查只讀原始碼、不執行 Go，算不出運算的結果)",
			fileName, constantName, line, actual, constantName)
	}

	text, err := strconv.Unquote(literal.Value)
	if err != nil {
		return "", fmt.Errorf("%s 的常數 %s (第 %d 行) 的字串字面值 %s 無法還原成字串：%w；請把它寫成合法的字串字面值", fileName, constantName, line, literal.Value, err)
	}
	return text, nil
}

// spectra-scenario: delivery-pipelines / Refuse a Go handler path that cannot be read
// spectra-scenario: delivery-pipelines / Refuse a Go handler path that cannot be read / Go handler sources
//
// TestReadGoStringConstant 以內嵌的 Go 原始碼樣本確認 readGoStringConstant：
// spec 範例表 (Go handler sources) 的三列 (最上層 const 區塊宣告成字串字面值就讀到值、沒有這個常數、值是其他常數加字串都失敗，失敗的訊息要有 apps/backend-go/http.go 與 agentPhotoPath)，
// 另外補上單行 const、反引號字串、同一行宣告多個常數、用 var 宣告、宣告兩次、沒有寫值、iota、數字與不是合法 Go 的樣本；
// 最後一個子測試讀真實的 apps/backend-go/http.go，確認讀到的路徑不是空的、以斜線開頭，所以 http.go 被改壞時，這個測試會指出是哪裡壞了。
func TestReadGoStringConstant(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// source 是樣本的 Go 原始碼。
		source string
		// want 是預期讀到的字串值，只在 wantFailure 是 false 時使用。
		want string
		// wantFailure 代表這個樣本預期讀取失敗。
		wantFailure bool
	}{
		// 以下三列對應 spec 範例表 (Go handler sources) 的三列。
		{
			name: "const 區塊宣告 agentPhotoPath 為字串字面值 (範例表第一列)",
			source: `package main

// 提交入口與背景事件共用的基本常數
const (
	// agentPhotoPath 是唯一受理的 API 路徑。
	agentPhotoPath = "/api/photos/agent"
	// maxRequestBodyBytes 是請求本文大小上限。
	maxRequestBodyBytes = 16 << 10
)
`,
			want: "/api/photos/agent",
		},
		{
			name: "沒有名為 agentPhotoPath 的常數 (範例表第二列)",
			source: `package main

const (
	// maxRequestBodyBytes 是請求本文大小上限。
	maxRequestBodyBytes = 16 << 10
	// agentPhotoPathPrefix 只是名稱開頭相同，不是同一個常數。
	agentPhotoPathPrefix = "/api/photos"
)
`,
			wantFailure: true,
		},
		{
			name: "agentPhotoPath = apiPrefix + \"/agent\" (範例表第三列)",
			source: `package main

const (
	// apiPrefix 是 API 路徑的共同開頭。
	apiPrefix = "/api/photos"
	// agentPhotoPath 的值是兩段字串相加，不是單一個字串字面值。
	agentPhotoPath = apiPrefix + "/agent"
)
`,
			wantFailure: true,
		},

		// 以下是補充的樣本。
		{
			name:   "單獨一行 const 宣告",
			source: "package main\n\nconst agentPhotoPath = \"/api/photos/agent\"\n",
			want:   "/api/photos/agent",
		},
		{
			name:   "反引號字串",
			source: "package main\n\nconst agentPhotoPath = `/api/photos/agent`\n",
			want:   "/api/photos/agent",
		},
		{
			name:   "同一行宣告多個常數，各自對到自己位置的值",
			source: "package main\n\nconst first, agentPhotoPath = \"/first\", \"/api/photos/agent\"\n",
			want:   "/api/photos/agent",
		},
		{
			name:        "用 var 宣告不算常數",
			source:      "package main\n\nvar agentPhotoPath = \"/api/photos/agent\"\n",
			wantFailure: true,
		},
		{
			name:        "寫在函式裡面的常數不算",
			source:      "package main\n\nfunc handler() {\n\tconst agentPhotoPath = \"/api/photos/agent\"\n}\n",
			wantFailure: true,
		},
		{
			name:        "最上層宣告兩次",
			source:      "package main\n\nconst agentPhotoPath = \"/api/photos/agent\"\n\nconst (\n\tagentPhotoPath = \"/api/photos/other\"\n)\n",
			wantFailure: true,
		},
		{
			name:        "只有型別、沒有寫值",
			source:      "package main\n\nconst agentPhotoPath string\n",
			wantFailure: true,
		},
		{
			name:        "值是 iota",
			source:      "package main\n\nconst (\n\tagentPhotoPath = iota\n)\n",
			wantFailure: true,
		},
		{
			name:        "區塊裡省略值 (沿用前一個常數的運算式)",
			source:      "package main\n\nconst (\n\tfirst = \"/first\"\n\tagentPhotoPath\n)\n",
			wantFailure: true,
		},
		{
			name:        "值是數字",
			source:      "package main\n\nconst agentPhotoPath = 42\n",
			wantFailure: true,
		},
		{
			name:        "不是合法的 Go 原始碼",
			source:      "package main\n\nconst agentPhotoPath = \n",
			wantFailure: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readGoStringConstant(GoHandlerSourceFile, []byte(tc.source), goHandlerPathConstantName)
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該讀到 %q，卻失敗：%v", tc.want, err)
				}
				if got != tc.want {
					t.Errorf("讀到的值應為 %q，實際是 %q", tc.want, got)
				}
				return
			}
			if err == nil {
				t.Fatalf("應該讀取失敗，卻讀到 %q", got)
			}
			if got != "" {
				t.Errorf("讀取失敗時應該回傳空字串，實際是 %q", got)
			}
			// 失敗訊息要讓人知道是哪個檔案的哪個常數出了問題。
			for _, needle := range []string{GoHandlerSourceFile, goHandlerPathConstantName} {
				if !strings.Contains(err.Error(), needle) {
					t.Errorf("失敗訊息應該寫出 %q，實際是：%v", needle, err)
				}
			}
		})
	}

	t.Run("真實的 apps/backend-go/http.go", func(t *testing.T) {
		result := readGoHandlerPath()
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		if result.Path == "" || !strings.HasPrefix(result.Path, "/") {
			t.Errorf("%s 的 %s 應該是以斜線開頭的路徑，實際是 %q", GoHandlerSourceFile, goHandlerPathConstantName, result.Path)
		}
	})
}
