package platform

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
	"gopkg.in/yaml.v3"
)

const (
	// environmentExportPrefix 是 export 名稱與匯入名稱在模板裡 (Fn::Sub 的樣板字串) 一律以它開頭的部分：
	// 環境名稱由 Environment 參數帶入，不寫死 test 或 prod，接在後面的才是「名稱」本身。
	environmentExportPrefix = "${Environment}-"
)

// 以下是對照用到的另外兩份模板在兩個環境的 stack 名稱，也是它們的參數檔檔名 (不含副檔名)；
// api-gateway 與 photo-storage 的名稱已在 api_gateway_test.go 與 photo_storage_test.go 定義。
const (
	// photoResourcesStackTest 是測試環境 photo-resources stack 的名稱。
	photoResourcesStackTest = "test-photo-resources"
	// photoResourcesStackProd 是正式環境 photo-resources stack 的名稱。
	photoResourcesStackProd = "prod-photo-resources"
	// aiParserStackTest 是測試環境 AI 解析器 stack 的名稱。
	aiParserStackTest = "test-ai-parser"
	// aiParserStackProd 是正式環境 AI 解析器 stack 的名稱。
	aiParserStackProd = "prod-ai-parser"
)

// loadTemplateAt 載入 relativePath (以 repo 根目錄起算) 的 CloudFormation 模板，找不到或解析失敗時讓測試立刻失敗。
func loadTemplateAt(t *testing.T, relativePath string) *contract.Template {
	t.Helper()
	path, err := contract.RepoPath(relativePath)
	if err != nil {
		t.Fatalf("找不到模板 %s 的位置：%v", relativePath, err)
	}
	tpl, err := contract.LoadTemplate(path)
	if err != nil {
		t.Fatalf("載入模板 %s 失敗：%v", relativePath, err)
	}
	return tpl
}

// subTemplateText 取出節點寫成「Fn::Sub 搭配純字串」時的樣板字串；節點不是這種寫法時回傳 (空字串, false)。
func subTemplateText(node *yaml.Node) (string, bool) {
	sub, isFunction := contract.AsIntrinsic(node)
	if !isFunction || sub.Name != "Fn::Sub" || sub.Args.Kind != yaml.ScalarNode {
		return "", false
	}
	return sub.Args.Value, true
}

// environmentSuffix 取出樣板字串裡接在 ${Environment}- 後面的名稱，
// 例如 ${Environment}-PythonFunctionArn 回傳 PythonFunctionArn。
// 樣板字串不是這個格式時回傳 (空字串, false)：沒有以 ${Environment}- 開頭 (例如把環境名稱寫死)、後面沒有名稱，
// 或後面還有別的 ${...} 佔位符。
func environmentSuffix(template string) (string, bool) {
	suffix, hasPrefix := strings.CutPrefix(template, environmentExportPrefix)
	if !hasPrefix || suffix == "" || strings.Contains(suffix, "${") {
		return "", false
	}
	return suffix, true
}

// conditionalExport 是一個帶有 Condition 的被 export 輸出：它只在條件成立的環境才會 export，其他環境部署時匯入不到它。
// 只有「不看環境」的靜態讀法 (readExportedNames) 用它：TestPhotoStorageExportMatchesBackendImports 要求儲存桶名稱的 export 完全沒有條件。
// 逐環境的對照 (TestAPIGatewayImportsMatchExportedNames) 不用它，改由 effectiveExportedNames 依該環境的條件求出實際有效的 export。
type conditionalExport struct {
	// Output 是提供這個 export 的輸出名稱，用來在問題說明裡指出是哪一個輸出。
	Output string
	// Condition 是輸出的 Condition 欄位 (條件名稱)，用來在問題說明裡指出是哪一個條件。
	Condition string
}

// readExportedNames 讀取 tpl 輸出裡有 export 的名稱，回傳三樣東西。
// 第一樣是匯出集合：鍵是接在 ${Environment}- 後面的名稱，值是提供它的輸出名稱。沒有 Export 的輸出不算 (其他 stack 匯入不到它)。
// 第二樣是帶條件的 export：鍵與匯出集合的鍵相同，值記下提供它的輸出與條件。只記下放進匯出集合的那些，所以它的鍵一定也在匯出集合裡。
// 第三樣是問題清單：每一則都是一句要給人看的說明，沒有問題時是 nil。templatePath 只用來在說明裡寫出是哪一份模板。
// 問題有兩種：export 名稱不是 !Sub "${Environment}-<名稱>" 的寫法、兩個輸出 export 同一個名稱。這兩種的輸出都不會出現在匯出集合裡。
// 帶有 Condition 的輸出不算問題：它仍放進匯出集合、並記在第二樣東西裡，要不要回報由呼叫端依用途決定。
// 這個函式不看環境，不判斷條件在哪個環境成立；要依環境求出「實際有效的 export」請用 effectiveExportedNames。
// 這個函式不接 testing.T，樣本測試可以直接檢查它回報了哪些問題；正式的檢查則由 exportedNames 把每一則問題變成測試失敗。
func readExportedNames(templatePath string, tpl *contract.Template) (map[string]string, map[string]conditionalExport, []string) {
	exported := make(map[string]string)
	conditional := make(map[string]conditionalExport)
	var problems []string
	for _, outputName := range slices.Sorted(maps.Keys(tpl.Outputs)) {
		output := tpl.Outputs[outputName]
		if output.ExportName == nil {
			continue
		}
		text, isSub := subTemplateText(output.ExportName)
		suffix, formatted := environmentSuffix(text)
		if !isSub || !formatted {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 的 export 名稱 (第 %d 行) 應該寫成 !Sub \"%s<名稱>\"：名稱被其他 stack 匯入後不能改，環境名稱不能寫死", templatePath, outputName, output.ExportName.Line, environmentExportPrefix))
			continue
		}
		if other, duplicated := exported[suffix]; duplicated {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 與輸出 %s 的 export 名稱相同 (%s%s)：export 名稱不能重複", templatePath, outputName, other, environmentExportPrefix, suffix))
			continue
		}
		exported[suffix] = outputName
		// 帶有 Condition 的輸出照常放進匯出集合：它仍是這個名稱的提供方。
		// 是否回報由呼叫端依用途決定，所以這裡只記下條件，不回報。
		if output.Condition != "" {
			conditional[suffix] = conditionalExport{Output: outputName, Condition: output.Condition}
		}
	}
	return exported, conditional, problems
}

// exportedNames 是 readExportedNames 的測試包裝：回傳匯出集合與帶條件的 export，並把它回報的每一則問題都變成測試失敗 (t.Error)。
// 呼叫端 (目前只有 TestPhotoStorageExportMatchesBackendImports) 因此照舊在測試裡看到這些問題；帶條件的 export 由呼叫端自行判斷。
func exportedNames(t *testing.T, templatePath string, tpl *contract.Template) (map[string]string, map[string]conditionalExport) {
	t.Helper()
	exported, conditional, problems := readExportedNames(templatePath, tpl)
	for _, problem := range problems {
		t.Error(problem)
	}
	return exported, conditional
}

// importedNames 回傳 tpl 裡每個 Fn::ImportValue 匯入的名稱 (接在 ${Environment}- 後面的部分)：鍵是名稱，值是它第一次出現的行號。
// 這個函式不看環境與條件，整份模板寫了的 Fn::ImportValue 都算；要依環境求出「實際有效的匯入」請用 effectiveImportedNames。
// 匯入的寫法不是 !Sub "${Environment}-<名稱>" 時，以 templatePath 說明是哪一份模板的第幾行並回報錯誤，這個匯入不會出現在回傳的結果裡。
func importedNames(t *testing.T, templatePath string, tpl *contract.Template) map[string]int {
	t.Helper()
	var imports []contract.Intrinsic
	collectImportValues(tpl.Document, &imports)

	imported := make(map[string]int)
	for _, in := range imports {
		text, isSub := subTemplateText(in.Args)
		suffix, formatted := environmentSuffix(text)
		if !isSub || !formatted {
			t.Errorf("%s 的 Fn::ImportValue (第 %d 行) 應該寫成 !Sub \"%s<名稱>\"：環境名稱不能寫死，也不能自己組合別的寫法", templatePath, in.Args.Line, environmentExportPrefix)
			continue
		}
		if _, seen := imported[suffix]; !seen {
			imported[suffix] = in.Args.Line
		}
	}
	return imported
}

// exportNameConflict 是兩份模板 export 了同一個名稱的一筆衝突。
type exportNameConflict struct {
	// Name 是重複的 export 名稱 (接在 ${Environment}- 後面的部分)。
	Name string
	// FirstOutput 是第一份模板裡 export 這個名稱的輸出名稱。
	FirstOutput string
	// SecondOutput 是第二份模板裡 export 這個名稱的輸出名稱。
	SecondOutput string
}

// conflictingExportNames 比對兩份匯出集合 (由 exportedNames 或 effectiveExportedNames 產生)，回傳兩邊都 export 的名稱，依名稱排序，
// 並記下每一邊是哪個輸出 export 它。只要名稱一樣就算衝突，不管兩邊的輸出名稱是否相同；沒有衝突時結果是空的。
func conflictingExportNames(first, second map[string]string) []exportNameConflict {
	var conflicts []exportNameConflict
	for _, name := range slices.Sorted(maps.Keys(first)) {
		secondOutput, shared := second[name]
		if !shared {
			continue
		}
		conflicts = append(conflicts, exportNameConflict{
			Name:         name,
			FirstOutput:  first[name],
			SecondOutput: secondOutput,
		})
	}
	return conflicts
}

// exportEnvironment 是對照要檢查的一個環境：它的名稱，以及這個環境裡四份模板各自套用的 stack 名稱。
// stack 名稱同時是參數檔的檔名 (infra/params/<stack 名稱>.json)，每個環境用自己的參數檔求出條件與參數值。
type exportEnvironment struct {
	// Name 是環境名稱 (test 或 prod)，用來當子測試的名稱。
	Name string
	// APIGatewayStack 是這個環境的 api-gateway stack 名稱。
	APIGatewayStack string
	// PhotoResourcesStack 是這個環境的 photo-resources stack 名稱。
	PhotoResourcesStack string
	// PhotoStorageStack 是這個環境的 photo-storage stack 名稱。
	PhotoStorageStack string
	// AIParserStack 是這個環境的 AI 解析器 stack 名稱。
	AIParserStack string
}

// exportEnvironments 是對照要逐一檢查的兩個環境，順序是測試環境、正式環境。
var exportEnvironments = []exportEnvironment{
	{
		Name:                "test",
		APIGatewayStack:     apiGatewayStackTest,
		PhotoResourcesStack: photoResourcesStackTest,
		PhotoStorageStack:   photoStorageStackTest,
		AIParserStack:       aiParserStackTest,
	},
	{
		Name:                "prod",
		APIGatewayStack:     apiGatewayStackProd,
		PhotoResourcesStack: photoResourcesStackProd,
		PhotoStorageStack:   photoStorageStackProd,
		AIParserStack:       aiParserStackProd,
	},
}

// exportProviderView 是一份提供 export 的模板在某個環境的檢視：它的路徑，以及套上這個環境的參數檔之後的結果。
type exportProviderView struct {
	// Path 是模板以 repo 根目錄起算的路徑，用來在問題說明裡指出是哪一份模板。
	Path string
	// View 是這份模板套上這個環境的參數檔之後的檢視 (條件結果、實際會建立的資源與參數值)。
	View *contract.EnvironmentView
}

// effectiveItem 是模板在某個環境裡實際有效的一個項目 (資源或輸出)：內容已依這個環境的條件化簡。
type effectiveItem struct {
	// Description 說明這是哪一個項目 (例如「資源 PhotosInvokePermission」或「輸出 ApiId 的 Value」)，只用在問題說明。
	Description string
	// Node 是化簡後的節點：資源是整個資源的 mapping，輸出是它的 Value。條件不成立的 Fn::If 分支與 Ref: AWS::NoValue 的項目都已經不在裡面。
	Node *yaml.Node
}

// describeStack 回傳問題說明開頭用的位置描述：模板路徑，加上這個環境套用的 stack 名稱 (只寫名稱，不寫任何參數值)。
func describeStack(templatePath string, view *contract.EnvironmentView) string {
	return fmt.Sprintf("%s (stack %s)", templatePath, view.Name)
}

// outputIsActive 判斷輸出在 view 這個環境裡是否實際存在：沒有 Condition 的輸出一定存在，有 Condition 的看條件在這個環境成立與否。
// 條件在這個環境的條件表裡找不到 (求值不出來) 時，不能當成「不存在」而略過，回傳 (false, 說明問題的一句話)；判斷成功時第二個回傳值是空字串。
// templatePath 只用來在說明裡寫出是哪一份模板。
func outputIsActive(templatePath string, view *contract.EnvironmentView, outputName string, output contract.Output) (bool, string) {
	if output.Condition == "" {
		return true, ""
	}
	enabled, known := view.Conditions[output.Condition]
	if !known {
		return false, fmt.Sprintf("%s 的輸出 %s 帶有條件 %s，但這個環境的條件表裡沒有它：條件求值不出來，無法判斷這個輸出存不存在", describeStack(templatePath, view), outputName, output.Condition)
	}
	return enabled, ""
}

// effectiveItems 回傳 view 這個環境裡實際有效的資源與輸出，內容都已依這個環境的條件化簡 (做法見 contract.Resolve)：
// 條件不成立的資源與輸出整個不算，Fn::If 只留被選中的分支，Ref: AWS::NoValue 的項目也不算。資源與輸出各自依名稱排序。
// 第二個回傳值是問題清單：資源化簡失敗 (例如 Fn::If 引用了條件表裡沒有的條件)、輸出的條件求值不出來，每一則都指出模板與項目名稱，
// 這些項目無法判斷有沒有效，不會出現在回傳的項目裡，也不會被默默略過；沒有問題時是 nil。
// templatePath 只用來在說明裡寫出是哪一份模板。
func effectiveItems(templatePath string, view *contract.EnvironmentView) ([]effectiveItem, []string) {
	var items []effectiveItem
	var problems []string
	for _, logicalID := range slices.Sorted(maps.Keys(view.Active)) {
		resolved, err := contract.Resolve(view.Active[logicalID].Node, view.Conditions)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s 的資源 %s 依這個環境的條件化簡失敗，無法判斷它匯入哪些名稱：%v", describeStack(templatePath, view), logicalID, err))
			continue
		}
		if resolved != nil {
			items = append(items, effectiveItem{Description: "資源 " + logicalID, Node: resolved})
		}
	}
	for _, outputName := range slices.Sorted(maps.Keys(view.Template.Outputs)) {
		output := view.Template.Outputs[outputName]
		active, problem := outputIsActive(templatePath, view, outputName, output)
		if problem != "" {
			problems = append(problems, problem)
			continue
		}
		if !active {
			continue
		}
		resolved, err := contract.Resolve(output.Value, view.Conditions)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 的 Value 依這個環境的條件化簡失敗，無法判斷它匯入哪些名稱：%v", describeStack(templatePath, view), outputName, err))
			continue
		}
		if resolved != nil {
			items = append(items, effectiveItem{Description: "輸出 " + outputName + " 的 Value", Node: resolved})
		}
	}
	return items, problems
}

// checkNameResolvable 確認 node (一個匯入或 export 的名稱) 在 view 這個環境裡能化簡成一段完整的文字：
// 化簡失敗、結果不是字串，或結果裡還有沒有值的 ${...} 佔位符 (例如 Environment 參數沒有值) 都回傳錯誤。
// 錯誤只說明原因，不印出化簡後的值。
func checkNameResolvable(view *contract.EnvironmentView, node *yaml.Node) error {
	rendered, err := view.Render(node)
	if err != nil {
		return err
	}
	text, isText := rendered.(string)
	if !isText {
		return fmt.Errorf("化簡後不是一段文字")
	}
	if strings.Contains(text, "${") {
		return fmt.Errorf("化簡後還有沒有值的參數 (例如 Environment 沒有值)")
	}
	return nil
}

// effectiveImportedNames 回傳 view 這個環境裡，templatePath 這份模板實際有效的 Fn::ImportValue 匯入的名稱 (接在 ${Environment}- 後面的部分)：
// 鍵是名稱，值是它第一次出現的行號。「實際有效」的範圍是 effectiveItems 求出的資源與輸出，條件不成立的資源與輸出，以及沒被選中的 Fn::If 分支，裡面的匯入都不算。
// 第二個回傳值是問題清單，沒有問題時是 nil，每一則都指出模板與項目名稱，有問題的匯入不會出現在回傳的集合裡：
//   - 資源化簡失敗，或輸出的條件求值不出來 (見 effectiveItems)。
//   - 匯入的寫法不是 !Sub "${Environment}-<名稱>"。
//   - 匯入的名稱在這個環境求值不出來 (見 checkNameResolvable)，例如 Environment 參數沒有值。
//
// 這個函式不接 testing.T，樣本測試可以直接檢查它回報了哪些問題；正式的檢查由 environmentExportProblems 彙整後讓測試失敗。
func effectiveImportedNames(templatePath string, view *contract.EnvironmentView) (map[string]int, []string) {
	imported := make(map[string]int)
	items, problems := effectiveItems(templatePath, view)
	for _, item := range items {
		var imports []contract.Intrinsic
		collectImportValues(item.Node, &imports)
		for _, in := range imports {
			text, isSub := subTemplateText(in.Args)
			suffix, formatted := environmentSuffix(text)
			if !isSub || !formatted {
				problems = append(problems, fmt.Sprintf("%s 的%s 的 Fn::ImportValue (第 %d 行) 應該寫成 !Sub \"%s<名稱>\"：環境名稱不能寫死，也不能自己組合別的寫法", describeStack(templatePath, view), item.Description, in.Args.Line, environmentExportPrefix))
				continue
			}
			if err := checkNameResolvable(view, in.Args); err != nil {
				problems = append(problems, fmt.Sprintf("%s 的%s 的 Fn::ImportValue (第 %d 行) 的名稱在這個環境求值不出來：%v", describeStack(templatePath, view), item.Description, in.Args.Line, err))
				continue
			}
			if _, seen := imported[suffix]; !seen {
				imported[suffix] = in.Args.Line
			}
		}
	}
	return imported, problems
}

// effectiveExportedNames 回傳 view 這個環境裡，templatePath 這份模板實際有效的輸出 export 的名稱 (接在 ${Environment}- 後面的部分)：
// 鍵是名稱，值是提供它的輸出名稱。沒有 Export 的輸出不算 (其他 stack 匯入不到它)；有 Condition 的輸出只在條件於這個環境成立時才算。
// 第二個回傳值是問題清單，沒有問題時是 nil，每一則都指出模板與輸出名稱，有問題的輸出不會出現在回傳的集合裡：
//   - 輸出的條件求值不出來 (條件在這個環境的條件表裡找不到)：不論輸出有沒有 Export 都回報，不當成「條件不成立」而略過。
//   - export 名稱不是 !Sub "${Environment}-<名稱>" 的寫法。
//   - export 名稱在這個環境求值不出來 (見 checkNameResolvable)，例如 Environment 參數沒有值。
//   - 兩個在這個環境都有效的輸出 export 同一個名稱 (先出現的留在集合裡，輸出依名稱排序)；兩個輸出各自只在不同環境有效時不算重複。
//
// 這個函式不接 testing.T，樣本測試可以直接檢查它回報了哪些問題；正式的檢查由 environmentExportProblems 彙整後讓測試失敗。
func effectiveExportedNames(templatePath string, view *contract.EnvironmentView) (map[string]string, []string) {
	exported := make(map[string]string)
	var problems []string
	for _, outputName := range slices.Sorted(maps.Keys(view.Template.Outputs)) {
		output := view.Template.Outputs[outputName]
		active, problem := outputIsActive(templatePath, view, outputName, output)
		if problem != "" {
			problems = append(problems, problem)
			continue
		}
		if !active || output.ExportName == nil {
			continue
		}
		text, isSub := subTemplateText(output.ExportName)
		suffix, formatted := environmentSuffix(text)
		if !isSub || !formatted {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 的 export 名稱 (第 %d 行) 應該寫成 !Sub \"%s<名稱>\"：名稱被其他 stack 匯入後不能改，環境名稱不能寫死", describeStack(templatePath, view), outputName, output.ExportName.Line, environmentExportPrefix))
			continue
		}
		if err := checkNameResolvable(view, output.ExportName); err != nil {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 的 export 名稱 (第 %d 行) 在這個環境求值不出來：%v", describeStack(templatePath, view), outputName, output.ExportName.Line, err))
			continue
		}
		if other, duplicated := exported[suffix]; duplicated {
			problems = append(problems, fmt.Sprintf("%s 的輸出 %s 與輸出 %s 的 export 名稱相同 (%s%s)：export 名稱不能重複", describeStack(templatePath, view), outputName, other, environmentExportPrefix, suffix))
			continue
		}
		exported[suffix] = outputName
	}
	return exported, problems
}

// environmentExportProblems 回傳某一個環境裡，API Gateway 匯入的名稱與提供方 export 的名稱之間的所有問題，沒有問題時是 nil：
//   - API Gateway 模板在這個環境有效的匯入與提供方模板有效的 export 求不出來或寫法不對 (見 effectiveImportedNames 與 effectiveExportedNames)。
//   - 任何兩份提供方模板在這個環境 export 了同一個名稱：同一個帳號與區域裡，同一個 export 名稱只能有一個，否則後部署的 stack 會失敗。
//   - API Gateway 在這個環境沒有任何有效的匯入：沒有匯入代表檢查沒有對象，不能因此默默通過。
//   - API Gateway 在這個環境匯入的名稱，沒有任何一份提供方模板在這個環境 export：部署時會被 CloudFormation 拒絕。
//
// 所有項目都只看這個環境實際有效的部分，所以只在某個環境匯入的名稱，不會因為另一個環境沒有 export 而回報問題。
// 參數 apiGateway 與 providers 的檢視都要是同一個環境的 (套用同一個環境的參數檔)；providers 的順序決定問題說明裡兩份模板誰先誰後。
// 這個函式不接 testing.T，樣本測試可以直接檢查它回報了哪些問題。
func environmentExportProblems(apiGatewayPath string, apiGateway *contract.EnvironmentView, providers []exportProviderView) []string {
	imported, problems := effectiveImportedNames(apiGatewayPath, apiGateway)

	exportedByProvider := make([]map[string]string, 0, len(providers))
	providerPaths := make([]string, 0, len(providers))
	for _, provider := range providers {
		exports, exportProblems := effectiveExportedNames(provider.Path, provider.View)
		problems = append(problems, exportProblems...)
		exportedByProvider = append(exportedByProvider, exports)
		providerPaths = append(providerPaths, provider.Path)
	}

	// 任何兩份模板都不能 export 同一個名稱：同一個帳號與區域裡，同一個 export 名稱只能有一個，否則後部署的 stack 會失敗。
	for first := range providers {
		for second := first + 1; second < len(providers); second++ {
			for _, conflict := range conflictingExportNames(exportedByProvider[first], exportedByProvider[second]) {
				problems = append(problems, fmt.Sprintf("%s 的輸出 %s 與 %s 的輸出 %s 都 export 了 %s%s：同一個帳號與區域的 export 名稱必須唯一，後部署的 stack 會失敗",
					describeStack(providers[first].Path, providers[first].View), conflict.FirstOutput,
					describeStack(providers[second].Path, providers[second].View), conflict.SecondOutput,
					environmentExportPrefix, conflict.Name))
			}
		}
	}

	// 沒有任何有效的匯入代表檢查沒有對象，不能因此默默通過。
	if len(imported) == 0 {
		problems = append(problems, fmt.Sprintf("%s 沒有任何有效的 Fn::ImportValue：API Gateway 的整合與呼叫權限應該匯入函式的 ARN", describeStack(apiGatewayPath, apiGateway)))
	}

	// 每個匯入的名稱，都必須是提供方其中一份模板在這個環境 export 的。
	for _, name := range slices.Sorted(maps.Keys(imported)) {
		exportedBySomeone := false
		for _, exports := range exportedByProvider {
			if _, found := exports[name]; found {
				exportedBySomeone = true
			}
		}
		if !exportedBySomeone {
			problems = append(problems, fmt.Sprintf("%s (第 %d 行) 匯入了 %s%s，但 %s 的輸出在這個環境都沒有 export 這個名稱：只改了其中一邊的名稱，部署時會被 CloudFormation 拒絕",
				describeStack(apiGatewayPath, apiGateway), imported[name], environmentExportPrefix, name, strings.Join(providerPaths, "、")))
		}
	}
	return problems
}

// spectra-scenario: delivery-pipelines / Stop a backend release whose new export collides with another release line
//
// TestAPIGatewayImportsMatchExportedNames 確認 API Gateway 匯入的函式 ARN，另一邊真的有人 export，對 test 與 prod 兩個環境各檢查一次：
// 每個環境都用自己的參數檔 (infra/params/<環境>-<stack>.json) 與 contract.LoadEnvironmentView 求出條件，再依條件化簡模板 (contract.Resolve)，
// 只看這個環境「實際有效」的項目：API Gateway 模板有效的 Fn::ImportValue，以及 photo-resources、photo-storage 與 AI 解析器三份模板有效的輸出 export 名稱
// (三邊都寫成 !Sub "${Environment}-<名稱>")；條件不成立的資源與輸出不算，Fn::If 只算被選中的分支。
// 比對在同一個環境內做：API Gateway 匯入的每個名稱，都必須是同一個環境的三份提供方模板其中一份 export 的。
// 所以只在測試環境匯入的名稱，不會因為正式環境沒有 export 而讓測試失敗；正式環境匯入卻沒有 export 的名稱仍然失敗。
// AI 解析器模板輸出的名稱 (Go 函式 ARN) 由 infra/contract/aiparser 檢查它與 AI 解析器模板的對應。
// 各模板輸出的名稱都是從模板的 Outputs 讀出來的，不寫死名稱。
// 某個 Condition 或匯入、export 的名稱在某個環境求值不出來時，檢查失敗並列出模板與項目名稱，不略過。
// 三個提供方 (photo-resources、photo-storage 與 AI 解析器) 在同一個環境的匯出名稱也要兩兩不重複，同樣逐環境檢查：同一個名稱不能被兩邊同時 export。
// photo-storage 匯出的儲存桶名稱 (PhotoBucketName) 是給 photo-resources 匯入的，不被 API Gateway 匯入也不算問題
// (它與 photo-resources 匯入的名稱是否一致，由 TestPhotoStorageExportMatchesBackendImports 檢查)；
// 它在這裡的作用是參與名稱重複檢查，避免 photo-resources 或 AI 解析器又 export 同一個名稱。
//
// 為什麼需要這個對照：photo-resources 屬於後端發版線，API Gateway 與 photo-storage 屬於平台發版線，
// 兩條線的 CI 各自只檢查自己的模板，只改其中一邊的 export 或匯入名稱時，兩邊的 CI 都會通過，
// 要到部署時才被 CloudFormation 拒絕 (找不到被匯入的 export，或 export 名稱已被別的 stack 使用)。
// 這個測試同時讀四份模板，Platform CI、Backend CI 與 Backend Go CI 都執行整個 infra/contract/platform 套件
// (Infra CI 也在 infra/contract 以 ./... 執行全部測試)，所以只改 photo-resources 或 AI 解析器模板 export 的 PR，
// 在 PR 上就失敗；合併到 main 時，等這兩個 CI 的 Backend CD、Backend Go CD 也不會部署。
func TestAPIGatewayImportsMatchExportedNames(t *testing.T) {
	for _, environment := range exportEnvironments {
		t.Run(environment.Name, func(t *testing.T) {
			apiGateway := loadEnvironmentView(t, APIGatewayTemplate, environment.APIGatewayStack, nil).EnvironmentView
			providers := []exportProviderView{
				{Path: PhotoResourcesTemplate, View: loadEnvironmentView(t, PhotoResourcesTemplate, environment.PhotoResourcesStack, nil).EnvironmentView},
				{Path: PhotoStorageTemplate, View: loadEnvironmentView(t, PhotoStorageTemplate, environment.PhotoStorageStack, nil).EnvironmentView},
				{Path: AIParserTemplate, View: loadEnvironmentView(t, AIParserTemplate, environment.AIParserStack, nil).EnvironmentView},
			}
			for _, problem := range environmentExportProblems(APIGatewayTemplate, apiGateway, providers) {
				t.Error(problem)
			}
		})
	}
}

// spectra-scenario: delivery-pipelines / Leave both function release lines untouched by photo storage changes
//
// TestPhotoStorageExportMatchesBackendImports 確認 photo-storage 匯出的儲存桶名稱，就是 photo-resources 匯入的名稱，而 AI 解析器不碰 photo-storage：
// photo-storage 的輸出 PhotoBucketName 有 export (寫成 !Sub "${Environment}-<名稱>"，而且沒有條件，否則條件不成立的環境匯入不到)，
// photo-resources 模板必須匯入這個名稱，而且它匯入的每個名稱都要是 photo-storage 匯出的；AI 解析器模板不匯入 photo-storage 匯出的任何名稱 (它只經任務服務函式的 ARN 取得任務，
// 那個 ARN 由 photo-resources 匯出，不在這裡檢查)。
// 任何一邊改了名稱、另一邊沒跟著改，部署時才會被 CloudFormation 拒絕 (找不到被匯入的 export)；
// 兩個後端的 CI 不監聽 photo-storage 模板 (只改這份模板的 PR 不會觸發它們)，所以由 Platform CI 在這裡先擋下來。
// 匯入方各自的檢查 (匯入的名稱、不定義儲存桶、沒有參數) 在 infra/contract/shared 與 infra/contract/aiparser。
func TestPhotoStorageExportMatchesBackendImports(t *testing.T) {
	photoStorage := loadTemplateAt(t, PhotoStorageTemplate)
	exports, conditional := exportedNames(t, PhotoStorageTemplate, photoStorage)

	// 儲存桶名稱的 export：找出輸出 PhotoBucketName 對應的 export 名稱 (接在 ${Environment}- 後面的部分)。
	var bucketExport string
	for name, outputName := range exports {
		if outputName == photoBucketOutput {
			bucketExport = name
		}
	}
	if bucketExport == "" {
		t.Fatalf("%s 的輸出 %s 沒有寫成 !Sub \"%s<名稱>\" 的 export：照片服務資源模板匯入的儲存桶名稱沒有提供方", PhotoStorageTemplate, photoBucketOutput, environmentExportPrefix)
	}
	if export, isConditional := conditional[bucketExport]; isConditional {
		t.Errorf("%s 的輸出 %s 帶有條件 %s：條件不成立的環境匯入不到儲存桶名稱，照片服務資源模板在每個環境都會匯入它", PhotoStorageTemplate, export.Output, export.Condition)
	}

	// photo-resources 必須匯入儲存桶名稱，而且它匯入的每個名稱都要是 photo-storage 匯出的：
	// 寫錯的儲存桶名稱，或多匯入一個 photo-storage 沒有匯出的名稱，部署時都會被 CloudFormation 拒絕，這裡先擋下來。
	photoResourcesImports := importedNames(t, PhotoResourcesTemplate, loadTemplateAt(t, PhotoResourcesTemplate))
	if _, importsBucket := photoResourcesImports[bucketExport]; !importsBucket {
		t.Errorf("%s 沒有匯入 %s%s：%s 匯出的儲存桶名稱沒有人使用，照片服務資源的儲存桶名稱不是來自它", PhotoResourcesTemplate, environmentExportPrefix, bucketExport, PhotoStorageTemplate)
	}
	for _, name := range slices.Sorted(maps.Keys(photoResourcesImports)) {
		if _, exported := exports[name]; !exported {
			t.Errorf("%s (第 %d 行) 匯入了 %s%s，但 %s 的輸出都沒有 export 這個名稱：只改了其中一邊的名稱，部署時會被 CloudFormation 拒絕", PhotoResourcesTemplate, photoResourcesImports[name], environmentExportPrefix, name, PhotoStorageTemplate)
		}
	}

	// AI 解析器模板不匯入 photo-storage 匯出的任何名稱：它的儲存桶相關權限與環境變數都已移除，只剩任務服務函式的 ARN。
	aiParserImports := importedNames(t, AIParserTemplate, loadTemplateAt(t, AIParserTemplate))
	for _, name := range slices.Sorted(maps.Keys(aiParserImports)) {
		if _, fromPhotoStorage := exports[name]; fromPhotoStorage {
			t.Errorf("%s (第 %d 行) 匯入了 %s%s，這是 %s 匯出的名稱：AI 解析器模板不能再匯入照片儲存 stack 的任何名稱", AIParserTemplate, aiParserImports[name], environmentExportPrefix, name, PhotoStorageTemplate)
		}
	}
}

// spectra-scenario: delivery-pipelines / Stop a backend release whose new export collides with another release line
//
// TestConflictingExportNames 以已知樣本確認 conflictingExportNames：沒有交集、有一個交集、有多個交集 (依名稱排序)，
// 以及其中一邊完全沒有 export 的情況，結果都要符合預期。
func TestConflictingExportNames(t *testing.T) {
	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// first 是第一份模板的匯出集合 (名稱對輸出名稱)。
		first map[string]string
		// second 是第二份模板的匯出集合 (名稱對輸出名稱)。
		second map[string]string
		// want 是預期的衝突結果，沒有衝突時為 nil。
		want []exportNameConflict
	}{
		{
			name:   "沒有交集",
			first:  map[string]string{"PhotoTableName": "PhotoTable", "PythonFunctionArn": "PythonFunctionArn"},
			second: map[string]string{"ParserFunctionArn": "ParserFunction", "ParserQueueUrl": "ParserQueue"},
			want:   nil,
		},
		{
			name:   "有一個交集",
			first:  map[string]string{"PhotoTableName": "PhotoTable", "PythonFunctionArn": "PythonFunctionArn"},
			second: map[string]string{"PythonFunctionArn": "ParserPythonArn", "ParserQueueUrl": "ParserQueue"},
			want: []exportNameConflict{
				{Name: "PythonFunctionArn", FirstOutput: "PythonFunctionArn", SecondOutput: "ParserPythonArn"},
			},
		},
		{
			name:   "有多個交集，依名稱排序",
			first:  map[string]string{"Zeta": "ZetaFirst", "Alpha": "AlphaFirst", "Mid": "MidFirst", "Only": "OnlyFirst"},
			second: map[string]string{"Mid": "MidSecond", "Zeta": "ZetaSecond", "Alpha": "AlphaSecond"},
			want: []exportNameConflict{
				{Name: "Alpha", FirstOutput: "AlphaFirst", SecondOutput: "AlphaSecond"},
				{Name: "Mid", FirstOutput: "MidFirst", SecondOutput: "MidSecond"},
				{Name: "Zeta", FirstOutput: "ZetaFirst", SecondOutput: "ZetaSecond"},
			},
		},
		{
			name:   "其中一邊完全沒有 export",
			first:  map[string]string{},
			second: map[string]string{"ParserFunctionArn": "ParserFunction"},
			want:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := conflictingExportNames(tt.first, tt.second)
			if !slices.Equal(got, tt.want) {
				t.Errorf("衝突結果是 %+v，預期是 %+v", got, tt.want)
			}
		})
	}
}

// writeSampleTemplate 把 content 寫成這個測試專屬暫存資料夾裡的 sample.yaml，回傳檔案路徑；測試結束後會自動清除。
// 樣本一律用 contract.LoadTemplate 從檔案載入，解析規則與正式模板完全相同。
func writeSampleTemplate(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("寫入樣本模板 %s 失敗：%v", path, err)
	}
	return path
}

// TestReadExportedNamesRecordsConditionalOutputs 以樣本模板確認 readExportedNames 對帶條件輸出的處理。
// 第一個樣本是只在測試環境提供 export 的輸出 (帶 Condition)：不回報問題，名稱仍放進匯出集合，並記在帶條件的 export 裡，說明是哪個輸出、哪個條件。
// 第二個樣本是同樣的輸出但沒有條件：不回報問題，也不記在帶條件的 export 裡。第三個樣本是帶條件但沒有 export 的輸出：其他 stack 本來就匯入不到它，所以什麼都不記。
// 第四個樣本是帶條件的輸出與先出現的輸出 export 同一個名稱：回報一則重複的問題，帶條件的輸出不進集合，也不記在帶條件的 export 裡。
func TestReadExportedNamesRecordsConditionalOutputs(t *testing.T) {
	// sampleTemplateHead 是樣本模板 Outputs 區段之前的內容：宣告 Environment 參數，以及只在測試環境成立的 IsTest 條件。
	const sampleTemplateHead = `Parameters:
  Environment:
    Type: String
Conditions:
  IsTest: !Equals [!Ref Environment, test]
Outputs:
`
	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// outputs 是接在 Outputs: 後面的 YAML 內容，輸出名稱要縮排兩格，與 sampleTemplateHead 的寫法一致。
		outputs string
		// wantExports 是預期的匯出集合 (名稱對輸出名稱)。
		wantExports map[string]string
		// wantConditional 是預期的帶條件 export (名稱對輸出與條件)，沒有時是空的 map。
		wantConditional map[string]conditionalExport
		// wantProblems 是預期的問題則數，沒有問題時是 0。
		wantProblems int
		// mentions 是預期的問題清單裡必須出現的文字 (輸出名稱)，樣本沒有問題時留空。
		mentions []string
	}{
		{
			name: "只在測試環境 export 的輸出帶有條件：不回報問題，名稱仍放進集合並記在帶條件的 export 裡",
			outputs: `  SomeOutput:
    Value: !Ref Environment
    Condition: IsTest
    Export:
      Name: !Sub "${Environment}-SomeArn"
`,
			wantExports:     map[string]string{"SomeArn": "SomeOutput"},
			wantConditional: map[string]conditionalExport{"SomeArn": {Output: "SomeOutput", Condition: "IsTest"}},
			wantProblems:    0,
		},
		{
			name: "同樣的輸出沒有條件：不回報問題，也不記在帶條件的 export 裡",
			outputs: `  SomeOutput:
    Value: !Ref Environment
    Export:
      Name: !Sub "${Environment}-SomeArn"
`,
			wantExports:     map[string]string{"SomeArn": "SomeOutput"},
			wantConditional: map[string]conditionalExport{},
			wantProblems:    0,
		},
		{
			name: "帶條件但沒有 export 的輸出：不回報問題，也不進集合與帶條件的 export",
			outputs: `  SomeOutput:
    Value: !Ref Environment
    Condition: IsTest
`,
			wantExports:     map[string]string{},
			wantConditional: map[string]conditionalExport{},
			wantProblems:    0,
		},
		{
			name: "帶條件的輸出與先出現的輸出 export 同一個名稱：回報一則重複的問題，帶條件的輸出不進集合也不記下",
			outputs: `  AFirstOutput:
    Value: !Ref Environment
    Export:
      Name: !Sub "${Environment}-SomeArn"
  BSecondOutput:
    Value: !Ref Environment
    Condition: IsTest
    Export:
      Name: !Sub "${Environment}-SomeArn"
`,
			wantExports:     map[string]string{"SomeArn": "AFirstOutput"},
			wantConditional: map[string]conditionalExport{},
			wantProblems:    1,
			mentions:        []string{"BSecondOutput", "AFirstOutput"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeSampleTemplate(t, sampleTemplateHead+tt.outputs)
			tpl, err := contract.LoadTemplate(path)
			if err != nil {
				t.Fatalf("載入樣本模板失敗：%v", err)
			}
			exported, conditional, problems := readExportedNames(path, tpl)
			if !maps.Equal(exported, tt.wantExports) {
				t.Errorf("匯出集合是 %v，預期是 %v", exported, tt.wantExports)
			}
			if !maps.Equal(conditional, tt.wantConditional) {
				t.Errorf("帶條件的 export 是 %v，預期是 %v", conditional, tt.wantConditional)
			}
			if len(problems) != tt.wantProblems {
				t.Fatalf("問題清單有 %d 則 (%q)，預期是 %d 則", len(problems), problems, tt.wantProblems)
			}
			text := strings.Join(problems, "\n")
			for _, mention := range tt.mentions {
				if !strings.Contains(text, mention) {
					t.Errorf("問題清單應該提到 %s，實際是 %q", mention, text)
				}
			}
		})
	}
}

// sampleExportHead 是樣本模板的開頭 (資源或輸出接在它後面)：宣告 Environment 參數 (只能是 test 或 prod)，
// 以及兩個條件：只在測試環境成立的 IsTest，與只在正式環境成立的 IsProd。
const sampleExportHead = `Parameters:
  Environment:
    Type: String
    AllowedValues:
      - test
      - prod
Conditions:
  IsTest: !Equals [!Ref Environment, test]
  IsProd: !Equals [!Ref Environment, prod]
`

// sampleNoValueHead 是「Environment 參數沒有值」的樣本模板開頭：參數沒有預設值，也沒有任何條件，
// 所以樣本不給參數值時，模板仍然載得進來，但所有 ${Environment} 都求不出值。
const sampleNoValueHead = `Parameters:
  Environment:
    Type: String
`

// sampleResourceTemplate 把 resources (縮排兩格的資源段落) 接在 sampleExportHead 後面，組成一份完整的樣本模板文字。
func sampleResourceTemplate(resources string) string {
	return sampleExportHead + "Resources:\n" + resources
}

// sampleOutputTemplate 把 outputs (縮排兩格的輸出段落) 接在 sampleExportHead 後面，組成一份完整的樣本模板文字。
func sampleOutputTemplate(outputs string) string {
	return sampleExportHead + "Outputs:\n" + outputs
}

// sampleImportResource 回傳樣本模板裡的一個資源段落 (縮排兩格，結尾有換行)：
// 它的 FunctionName 匯入 ${Environment}-<exportName>；condition 不是空字串時，資源帶上這個 Condition。
func sampleImportResource(logicalID, condition, exportName string) string {
	text := "  " + logicalID + ":\n    Type: AWS::Lambda::Permission\n"
	if condition != "" {
		text += "    Condition: " + condition + "\n"
	}
	return text + "    Properties:\n      FunctionName:\n        Fn::ImportValue: !Sub \"${Environment}-" + exportName + "\"\n"
}

// sampleIfResource 回傳樣本模板裡的一個資源段落 (縮排兩格，結尾有換行)：
// 它的 FunctionName 是 !If [condition, 匯入 ${Environment}-TestArn, 匯入 ${Environment}-ProdArn]，條件成立時匯入前者，不成立時匯入後者。
func sampleIfResource(logicalID, condition string) string {
	return "  " + logicalID + ":\n    Type: AWS::Lambda::Permission\n    Properties:\n      FunctionName: !If\n        - " + condition +
		"\n        - Fn::ImportValue: !Sub \"${Environment}-TestArn\"\n        - Fn::ImportValue: !Sub \"${Environment}-ProdArn\"\n"
}

// sampleExportOutput 回傳樣本模板裡的一個輸出段落 (縮排兩格，結尾有換行)：
// 它 export ${Environment}-<exportName>；condition 不是空字串時，輸出帶上這個 Condition。
func sampleExportOutput(outputName, condition, exportName string) string {
	text := "  " + outputName + ":\n    Value: !Ref Environment\n"
	if condition != "" {
		text += "    Condition: " + condition + "\n"
	}
	return text + "    Export:\n      Name: !Sub \"${Environment}-" + exportName + "\"\n"
}

// newSampleExportView 把樣本模板文字寫成暫存檔載入，套上 Environment 參數的值，求出條件與實際會建立的資源，建出名為 stackName 的檢視。
// 做法照 contract.LoadEnvironmentView，只是樣本不經過 repo 底下的參數檔：environment 是空字串時不給 Environment 這個參數值 (沒有預設值的參數就沒有值)。
// 任何一步失敗都讓測試立刻失敗。
func newSampleExportView(t *testing.T, stackName, content, environment string) *contract.EnvironmentView {
	t.Helper()
	tpl, err := contract.LoadTemplate(writeSampleTemplate(t, content))
	if err != nil {
		t.Fatalf("載入樣本模板 %s 失敗：%v", stackName, err)
	}
	given := make(map[string]string)
	if environment != "" {
		given["Environment"] = environment
	}
	conditions, err := tpl.EvaluateConditions(given)
	if err != nil {
		t.Fatalf("求值樣本模板 %s 的條件失敗：%v", stackName, err)
	}
	active, err := tpl.ActiveResources(conditions)
	if err != nil {
		t.Fatalf("篩選樣本模板 %s 實際會建立的資源失敗：%v", stackName, err)
	}
	effective := make(map[string]string, len(tpl.Parameters))
	for name, parameter := range tpl.Parameters {
		if parameter.Default != nil {
			effective[name] = *parameter.Default
		}
	}
	maps.Copy(effective, given)
	return &contract.EnvironmentView{
		Name:       stackName,
		Template:   tpl,
		Given:      given,
		Effective:  effective,
		Conditions: conditions,
		Active:     active,
	}
}

// requireProblems 確認 problems 剛好有 wantCount 則，而且合起來的文字提到 mentions 的每一項 (模板、項目或名稱)；數量不符時讓測試立刻失敗。
func requireProblems(t *testing.T, problems []string, wantCount int, mentions []string) {
	t.Helper()
	if len(problems) != wantCount {
		t.Fatalf("問題清單有 %d 則 (%q)，預期是 %d 則", len(problems), problems, wantCount)
	}
	text := strings.Join(problems, "\n")
	for _, mention := range mentions {
		if !strings.Contains(text, mention) {
			t.Errorf("問題清單應該提到 %s，實際是 %q", mention, text)
		}
	}
}

// TestEffectiveExportedNames 以樣本模板確認 effectiveExportedNames 逐環境求出實際有效的 export：
// 沒有條件的輸出在每個環境都有效，帶條件的輸出只在條件成立的環境有效 (不成立時不進集合也不回報問題)，沒有 Export 的輸出不算；
// 輸出的條件在條件表裡找不到 (不論有沒有 Export)、export 名稱把環境名稱寫死、Environment 沒有值時，都要回報問題並指出模板與輸出名稱，不能略過；
// 同一個環境兩個有效的輸出 export 同一個名稱要回報重複，兩個輸出各自只在不同環境有效則不算重複。
func TestEffectiveExportedNames(t *testing.T) {
	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// environment 是樣本檢視的 Environment 參數值，空字串表示不給值。
		environment string
		// template 是樣本模板的文字。
		template string
		// wantExports 是預期的匯出集合 (名稱對輸出名稱)，沒有時是空的 map。
		wantExports map[string]string
		// wantProblems 是預期的問題則數，沒有問題時是 0。
		wantProblems int
		// mentions 是預期的問題清單裡必須出現的文字 (模板、輸出名稱或條件名稱)，樣本沒有問題時留空。
		mentions []string
	}{
		{
			name:        "沒有條件的輸出：算在匯出集合裡",
			environment: "test",
			template:    sampleOutputTemplate(sampleExportOutput("CommonOutput", "", "CommonArn")),
			wantExports: map[string]string{"CommonArn": "CommonOutput"},
		},
		{
			name:        "帶條件的輸出，條件在這個環境成立 (測試環境)：算在匯出集合裡",
			environment: "test",
			template:    sampleOutputTemplate(sampleExportOutput("TestOnlyOutput", "IsTest", "TestOnlyArn")),
			wantExports: map[string]string{"TestOnlyArn": "TestOnlyOutput"},
		},
		{
			name:        "帶條件的輸出，條件在這個環境不成立 (正式環境)：不進匯出集合，也不回報問題",
			environment: "prod",
			template:    sampleOutputTemplate(sampleExportOutput("TestOnlyOutput", "IsTest", "TestOnlyArn")),
			wantExports: map[string]string{},
		},
		{
			name:        "帶條件但沒有 Export 的輸出：不進匯出集合，也不回報問題",
			environment: "test",
			template: sampleOutputTemplate(`  PlainOutput:
    Value: !Ref Environment
    Condition: IsTest
`),
			wantExports: map[string]string{},
		},
		{
			name:         "輸出的條件在條件表裡找不到：回報一則問題，指出模板、輸出與條件，輸出不進匯出集合",
			environment:  "test",
			template:     sampleOutputTemplate(sampleExportOutput("BrokenOutput", "NoSuchCondition", "BrokenArn")),
			wantExports:  map[string]string{},
			wantProblems: 1,
			mentions:     []string{"sample-provider.yaml", "BrokenOutput", "NoSuchCondition"},
		},
		{
			name:        "沒有 Export 的輸出，條件在條件表裡找不到：同樣回報一則問題，不當成條件不成立而略過",
			environment: "test",
			template: sampleOutputTemplate(`  PlainOutput:
    Value: !Ref Environment
    Condition: NoSuchCondition
`),
			wantExports:  map[string]string{},
			wantProblems: 1,
			mentions:     []string{"sample-provider.yaml", "PlainOutput", "NoSuchCondition"},
		},
		{
			name:        "export 名稱把環境名稱寫死：回報一則問題，指出模板與輸出",
			environment: "test",
			template: sampleOutputTemplate(`  FixedOutput:
    Value: !Ref Environment
    Export:
      Name: !Sub "test-FixedArn"
`),
			wantExports:  map[string]string{},
			wantProblems: 1,
			mentions:     []string{"sample-provider.yaml", "FixedOutput"},
		},
		{
			name:         "同一個環境兩個有效的輸出 export 同一個名稱：回報一則重複的問題，先出現的輸出留在匯出集合裡",
			environment:  "test",
			template:     sampleOutputTemplate(sampleExportOutput("AFirstOutput", "", "SomeArn") + sampleExportOutput("BSecondOutput", "", "SomeArn")),
			wantExports:  map[string]string{"SomeArn": "AFirstOutput"},
			wantProblems: 1,
			mentions:     []string{"sample-provider.yaml", "AFirstOutput", "BSecondOutput"},
		},
		{
			name:        "兩個輸出各自只在不同環境有效，測試環境：不算重複，只有測試環境的輸出有效",
			environment: "test",
			template:    sampleOutputTemplate(sampleExportOutput("SwitchTestOutput", "IsTest", "SwitchArn") + sampleExportOutput("SwitchProdOutput", "IsProd", "SwitchArn")),
			wantExports: map[string]string{"SwitchArn": "SwitchTestOutput"},
		},
		{
			name:        "兩個輸出各自只在不同環境有效，正式環境：不算重複，只有正式環境的輸出有效",
			environment: "prod",
			template:    sampleOutputTemplate(sampleExportOutput("SwitchTestOutput", "IsTest", "SwitchArn") + sampleExportOutput("SwitchProdOutput", "IsProd", "SwitchArn")),
			wantExports: map[string]string{"SwitchArn": "SwitchProdOutput"},
		},
		{
			name:         "Environment 沒有值：export 名稱求值不出來，回報一則問題，輸出不進匯出集合",
			environment:  "",
			template:     sampleNoValueHead + "Outputs:\n" + sampleExportOutput("CommonOutput", "", "CommonArn"),
			wantExports:  map[string]string{},
			wantProblems: 1,
			mentions:     []string{"sample-provider.yaml", "CommonOutput"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			view := newSampleExportView(t, "sample-provider", tt.template, tt.environment)
			exported, problems := effectiveExportedNames("sample-provider.yaml", view)
			if !maps.Equal(exported, tt.wantExports) {
				t.Errorf("匯出集合是 %v，預期是 %v", exported, tt.wantExports)
			}
			requireProblems(t, problems, tt.wantProblems, tt.mentions)
		})
	}
}

// TestEffectiveImportedNames 以樣本模板確認 effectiveImportedNames 逐環境求出實際有效的匯入：
// 沒有條件的資源在每個環境都有效，帶條件的資源只在條件成立的環境有效；Fn::If 只算被選中的分支；輸出的 Value 裡的匯入也算，條件不成立的輸出不算；
// Fn::If 引用條件表裡沒有的條件、輸出的條件找不到、匯入把名稱寫死、Environment 沒有值時，都要回報問題並指出模板與項目名稱，不能略過。
func TestEffectiveImportedNames(t *testing.T) {
	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// environment 是樣本檢視的 Environment 參數值，空字串表示不給值。
		environment string
		// template 是樣本模板的文字。
		template string
		// wantNames 是預期的匯入名稱 (依名稱排序)，沒有時是 nil。
		wantNames []string
		// wantProblems 是預期的問題則數，沒有問題時是 0。
		wantProblems int
		// mentions 是預期的問題清單裡必須出現的文字 (模板、項目名稱或條件名稱)，樣本沒有問題時留空。
		mentions []string
	}{
		{
			name:        "沒有條件的資源：匯入在每個環境都算",
			environment: "prod",
			template:    sampleResourceTemplate(sampleImportResource("CommonPermission", "", "CommonArn")),
			wantNames:   []string{"CommonArn"},
		},
		{
			name:        "帶條件的資源，條件在這個環境成立 (測試環境)：匯入算",
			environment: "test",
			template:    sampleResourceTemplate(sampleImportResource("TestOnlyPermission", "IsTest", "TestOnlyArn")),
			wantNames:   []string{"TestOnlyArn"},
		},
		{
			name:        "帶條件的資源，條件在這個環境不成立 (正式環境)：匯入不算，也不回報問題",
			environment: "prod",
			template:    sampleResourceTemplate(sampleImportResource("TestOnlyPermission", "IsTest", "TestOnlyArn")),
			wantNames:   nil,
		},
		{
			name:        "Fn::If 在測試環境：只算被選中的第一個分支",
			environment: "test",
			template:    sampleResourceTemplate(sampleIfResource("IfPermission", "IsTest")),
			wantNames:   []string{"TestArn"},
		},
		{
			name:        "Fn::If 在正式環境：只算被選中的第二個分支",
			environment: "prod",
			template:    sampleResourceTemplate(sampleIfResource("IfPermission", "IsTest")),
			wantNames:   []string{"ProdArn"},
		},
		{
			name:         "Fn::If 引用條件表裡沒有的條件：回報一則問題，指出模板、資源與條件",
			environment:  "test",
			template:     sampleResourceTemplate(sampleIfResource("BrokenPermission", "NoSuchCondition")),
			wantNames:    nil,
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "BrokenPermission", "NoSuchCondition"},
		},
		{
			name:        "匯入把名稱寫死：回報一則問題，指出模板與資源",
			environment: "test",
			template: sampleResourceTemplate(`  FixedPermission:
    Type: AWS::Lambda::Permission
    Properties:
      FunctionName:
        Fn::ImportValue: fixed-name
`),
			wantNames:    nil,
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "FixedPermission"},
		},
		{
			name:        "輸出的 Value 裡的匯入，輸出的條件成立 (測試環境)：算",
			environment: "test",
			template: sampleOutputTemplate(`  ImportedOutput:
    Value:
      Fn::ImportValue: !Sub "${Environment}-OutputArn"
    Condition: IsTest
`),
			wantNames: []string{"OutputArn"},
		},
		{
			name:        "輸出的 Value 裡的匯入，輸出的條件不成立 (正式環境)：不算，也不回報問題",
			environment: "prod",
			template: sampleOutputTemplate(`  ImportedOutput:
    Value:
      Fn::ImportValue: !Sub "${Environment}-OutputArn"
    Condition: IsTest
`),
			wantNames: nil,
		},
		{
			name:        "輸出的條件在條件表裡找不到：回報一則問題，指出模板、輸出與條件",
			environment: "test",
			template: sampleOutputTemplate(`  BrokenOutput:
    Value:
      Fn::ImportValue: !Sub "${Environment}-OutputArn"
    Condition: NoSuchCondition
`),
			wantNames:    nil,
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "BrokenOutput", "NoSuchCondition"},
		},
		{
			name:         "Environment 沒有值：匯入的名稱求值不出來，回報一則問題，指出模板與資源",
			environment:  "",
			template:     sampleNoValueHead + "Resources:\n" + sampleImportResource("CommonPermission", "", "CommonArn"),
			wantNames:    nil,
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "CommonPermission"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			view := newSampleExportView(t, "sample-api-gateway", tt.template, tt.environment)
			imported, problems := effectiveImportedNames("sample-api-gateway.yaml", view)
			if gotNames := slices.Sorted(maps.Keys(imported)); !slices.Equal(gotNames, tt.wantNames) {
				t.Errorf("匯入的名稱是 %q，預期是 %q", gotNames, tt.wantNames)
			}
			requireProblems(t, problems, tt.wantProblems, tt.mentions)
		})
	}
}

// TestEnvironmentExportProblems 以樣本模板確認 environmentExportProblems 逐環境比對匯入與 export：
// 只在測試環境匯入的名稱 (資源帶只在測試環境成立的條件)，在正式環境不會失敗，只在測試環境 export 也不會讓正式環境失敗；
// 正式環境匯入而正式環境沒有 export (提供方的輸出只在測試環境有效) 的名稱仍然失敗，同一份模板在測試環境則沒有問題；
// 完全沒人 export 的名稱失敗；沒有任何有效的匯入失敗；
// 輸出的條件求值不出來、Fn::If 引用條件表裡沒有的條件、Environment 沒有值時，都失敗並指出模板與項目名稱，不略過；
// 兩份提供方在同一個環境 export 同一個名稱失敗，兩份各自只在不同環境 export 同一個名稱則不算衝突。
func TestEnvironmentExportProblems(t *testing.T) {
	// commonImport 是 API Gateway 樣本在每個環境都有的匯入資源，commonExport 是提供方樣本在每個環境都有的 export 輸出，兩者的名稱一致。
	commonImport := sampleImportResource("CommonPermission", "", "CommonArn")
	commonExport := sampleExportOutput("CommonOutput", "", "CommonArn")
	// testOnlyAPIGateway 與 testOnlyProvider 是一組「只在測試環境匯入、只在測試環境 export」的樣本：兩邊的條件都只在測試環境成立。
	testOnlyAPIGateway := sampleResourceTemplate(commonImport + sampleImportResource("TestOnlyPermission", "IsTest", "TestOnlyArn"))
	testOnlyProvider := sampleOutputTemplate(commonExport + sampleExportOutput("TestOnlyOutput", "IsTest", "TestOnlyArn"))
	// prodOnlyAPIGateway 是只在正式環境匯入 ProdOnlyArn 的樣本，mismatchedProvider 是只在測試環境才有 ProdOnlyArn 的提供方：兩者在正式環境對不上。
	prodOnlyAPIGateway := sampleResourceTemplate(commonImport + sampleImportResource("ProdOnlyPermission", "IsProd", "ProdOnlyArn"))
	mismatchedProvider := sampleOutputTemplate(commonExport + sampleExportOutput("ProdOnlyOutput", "IsTest", "ProdOnlyArn"))
	// switchAPIGateway 匯入 SwitchArn，兩份 switchProviders 各自只在不同環境 export 它。
	switchAPIGateway := sampleResourceTemplate(sampleImportResource("SwitchPermission", "", "SwitchArn"))
	switchProviders := []string{
		sampleOutputTemplate(sampleExportOutput("SwitchTestOutput", "IsTest", "SwitchArn")),
		sampleOutputTemplate(sampleExportOutput("SwitchProdOutput", "IsProd", "SwitchArn")),
	}

	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// environment 是樣本檢視的 Environment 參數值，空字串表示不給值。
		environment string
		// apiGateway 是 API Gateway 樣本模板的文字。
		apiGateway string
		// providers 是提供方樣本模板的文字，依序是第 1、2 份提供方 (路徑是 sample-provider-<序號>.yaml)。
		providers []string
		// wantProblems 是預期的問題則數，沒有問題時是 0。
		wantProblems int
		// mentions 是預期的問題清單裡必須出現的文字 (模板、項目名稱、匯入的名稱或條件名稱)，樣本沒有問題時留空。
		mentions []string
	}{
		{
			name:        "測試環境：匯入與 export 都有效而且對得上",
			environment: "test",
			apiGateway:  testOnlyAPIGateway,
			providers:   []string{testOnlyProvider},
		},
		{
			name:        "正式環境：只在測試環境匯入與 export 的名稱不算，不會讓正式環境失敗",
			environment: "prod",
			apiGateway:  testOnlyAPIGateway,
			providers:   []string{testOnlyProvider},
		},
		{
			name:         "正式環境：匯入的名稱只在測試環境有 export，正式環境仍然失敗",
			environment:  "prod",
			apiGateway:   prodOnlyAPIGateway,
			providers:    []string{mismatchedProvider},
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "ProdOnlyArn"},
		},
		{
			name:        "測試環境：同一份模板只在正式環境匯入的名稱不算，不會讓測試環境失敗",
			environment: "test",
			apiGateway:  prodOnlyAPIGateway,
			providers:   []string{mismatchedProvider},
		},
		{
			name:         "匯入的名稱完全沒有人 export：失敗，指出匯入的名稱",
			environment:  "prod",
			apiGateway:   sampleResourceTemplate(commonImport + sampleImportResource("MissingPermission", "", "MissingArn")),
			providers:    []string{sampleOutputTemplate(commonExport)},
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "MissingArn"},
		},
		{
			name:         "沒有任何有效的匯入：失敗，不能因為沒有對象而默默通過",
			environment:  "prod",
			apiGateway:   sampleResourceTemplate(sampleImportResource("TestOnlyPermission", "IsTest", "TestOnlyArn")),
			providers:    []string{sampleOutputTemplate(commonExport)},
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "沒有任何有效的 Fn::ImportValue"},
		},
		{
			name:         "提供方輸出的條件求值不出來：失敗，指出模板、輸出與條件",
			environment:  "test",
			apiGateway:   sampleResourceTemplate(commonImport),
			providers:    []string{sampleOutputTemplate(commonExport + sampleExportOutput("BrokenOutput", "NoSuchCondition", "BrokenArn"))},
			wantProblems: 1,
			mentions:     []string{"sample-provider-1.yaml", "BrokenOutput", "NoSuchCondition"},
		},
		{
			name:         "API Gateway 資源的 Fn::If 引用條件表裡沒有的條件：失敗，指出模板、資源與條件",
			environment:  "test",
			apiGateway:   sampleResourceTemplate(commonImport + sampleIfResource("BrokenPermission", "NoSuchCondition")),
			providers:    []string{sampleOutputTemplate(commonExport)},
			wantProblems: 1,
			mentions:     []string{"sample-api-gateway.yaml", "BrokenPermission", "NoSuchCondition"},
		},
		{
			// 三則問題：API Gateway 匯入的名稱求值不出來、提供方 export 的名稱求值不出來、API Gateway 沒有任何有效的匯入。
			name:         "Environment 沒有值：匯入與 export 的名稱都求值不出來，失敗，指出模板與項目",
			environment:  "",
			apiGateway:   sampleNoValueHead + "Resources:\n" + commonImport,
			providers:    []string{sampleNoValueHead + "Outputs:\n" + commonExport},
			wantProblems: 3,
			mentions:     []string{"sample-api-gateway.yaml", "CommonPermission", "sample-provider-1.yaml", "CommonOutput"},
		},
		{
			name:        "兩份提供方在同一個環境 export 同一個名稱：失敗，指出兩份模板與兩個輸出",
			environment: "test",
			apiGateway:  sampleResourceTemplate(commonImport),
			providers: []string{
				sampleOutputTemplate(commonExport),
				sampleOutputTemplate(sampleExportOutput("OtherCommonOutput", "", "CommonArn")),
			},
			wantProblems: 1,
			mentions:     []string{"sample-provider-1.yaml", "sample-provider-2.yaml", "CommonOutput", "OtherCommonOutput"},
		},
		{
			name:        "兩份提供方各自只在不同環境 export 同一個名稱，測試環境：不算衝突，匯入對得上",
			environment: "test",
			apiGateway:  switchAPIGateway,
			providers:   switchProviders,
		},
		{
			name:        "兩份提供方各自只在不同環境 export 同一個名稱，正式環境：不算衝突，匯入對得上",
			environment: "prod",
			apiGateway:  switchAPIGateway,
			providers:   switchProviders,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			apiGateway := newSampleExportView(t, "sample-api-gateway", tt.apiGateway, tt.environment)
			providers := make([]exportProviderView, 0, len(tt.providers))
			for index, content := range tt.providers {
				stackName := fmt.Sprintf("sample-provider-%d", index+1)
				providers = append(providers, exportProviderView{Path: stackName + ".yaml", View: newSampleExportView(t, stackName, content, tt.environment)})
			}
			requireProblems(t, environmentExportProblems("sample-api-gateway.yaml", apiGateway, providers), tt.wantProblems, tt.mentions)
		})
	}
}
