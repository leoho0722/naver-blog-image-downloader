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
	// pythonArnOutput 是 photo-resources 模板裡提供 Python 函式 ARN 的輸出名稱，
	// API Gateway 的 Python 路由 (整合與呼叫權限) 靠匯入它的 export 才能指向 Python 函式。
	pythonArnOutput = "PythonFunctionArn"
)

// nonBucketImports 是各後端模板 (鍵是模板以 repo 根目錄起算的路徑) 除了儲存桶名稱以外，允許匯入的名稱 (接在 ${Environment}- 後面的部分)：
// 這些名稱由 photo-storage 以外的 stack 匯出，TestPhotoStorageExportMatchesBackendImports 不要求 photo-storage 匯出它們。
// 沒有列在這裡的匯入，一律要是 photo-storage 匯出的名稱，所以儲存桶名稱的匯入寫錯時仍會失敗，不會因為有這張表而放行。
// 目前只有 AI 解析器模板匯入照片服務資源模板匯出的任務服務函式 ARN (Go 經任務服務存取任務)；
// 它的提供方由 infra/contract/aiparser 的 TestAIParserInterfaceMatchesOtherTemplates 確認 (照片服務資源模板以同一個名稱匯出)。
var nonBucketImports = map[string][]string{
	AIParserTemplate: {jobServiceArnExport},
}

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
// 帶有 Condition 的輸出不算問題：它仍放進匯出集合、並記在第二樣東西裡，要不要回報，由 conditionalImportProblems 依 API Gateway 有沒有匯入它來決定。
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
		// 帶有 Condition 的輸出照常放進匯出集合：它仍是這個名稱的提供方，參與兩個提供方的名稱重複檢查。
		// 是否回報要看 API Gateway 有沒有匯入它，這裡還不知道，所以只記下條件，不回報。
		if output.Condition != "" {
			conditional[suffix] = conditionalExport{Output: outputName, Condition: output.Condition}
		}
	}
	return exported, conditional, problems
}

// exportedNames 是 readExportedNames 的測試包裝：回傳匯出集合與帶條件的 export，並把它回報的每一則問題都變成測試失敗 (t.Error)。
// 呼叫端 (photo-resources 與 AI 解析器的對照) 因此照舊在測試裡看到這些問題；帶條件的 export 則交給 conditionalImportProblems 依匯入情況判斷。
func exportedNames(t *testing.T, templatePath string, tpl *contract.Template) (map[string]string, map[string]conditionalExport) {
	t.Helper()
	exported, conditional, problems := readExportedNames(templatePath, tpl)
	for _, problem := range problems {
		t.Error(problem)
	}
	return exported, conditional
}

// importedNames 回傳 tpl 裡每個 Fn::ImportValue 匯入的名稱 (接在 ${Environment}- 後面的部分)：鍵是名稱，值是它第一次出現的行號。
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

// conditionalImportProblems 回傳帶條件的 export 裡被 API Gateway 匯入的那些問題：每個同時在 imported 與 conditional 裡的名稱一則，依名稱排序；沒有問題時是 nil。
// imported 是 API Gateway 匯入的名稱 (由 importedNames 產生)，conditional 是 templatePath 這份模板帶條件的 export (由 readExportedNames 產生)。
// API Gateway 在每個環境都會匯入它，而帶條件的 export 只在條件成立的環境存在，所以被匯入的帶條件 export 會讓條件不成立的環境部署失敗；
// 沒有被匯入的帶條件 export 不回報 (例如只給測試工具用的 export)。
// 這個函式不接 testing.T，樣本測試可以直接檢查它回報了哪些問題；templatePath 只用來在說明裡寫出是哪一份模板。
func conditionalImportProblems(templatePath string, imported map[string]int, conditional map[string]conditionalExport) []string {
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(conditional)) {
		if _, isImported := imported[name]; !isImported {
			continue
		}
		export := conditional[name]
		problems = append(problems, fmt.Sprintf("%s 的輸出 %s 帶有條件 %s，只在條件成立的環境才會 export %s%s：API Gateway 在每個環境都會匯入它，條件不成立的環境部署時會匯入不到", templatePath, export.Output, export.Condition, environmentExportPrefix, name))
	}
	return problems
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

// conflictingExportNames 比對兩份匯出集合 (由 exportedNames 產生)，回傳兩邊都 export 的名稱，依名稱排序，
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

// exportProvider 是一份提供 export 的模板：它的路徑，以及從它的輸出讀出的 export 資訊。
type exportProvider struct {
	// Path 是模板以 repo 根目錄起算的路徑，用來在問題說明裡指出是哪一份模板。
	Path string
	// Exports 是這份模板的匯出集合 (由 exportedNames 產生)：鍵是接在 ${Environment}- 後面的名稱，值是提供它的輸出名稱。
	Exports map[string]string
	// Conditional 是這份模板帶條件的 export (由 exportedNames 產生)：鍵與匯出集合的鍵相同，值記下提供它的輸出與條件。
	Conditional map[string]conditionalExport
}

// TestAPIGatewayImportsMatchExportedNames 確認 API Gateway 匯入的函式 ARN，另一邊真的有人 export：
// API Gateway 模板匯入的每個名稱，都必須是 photo-resources、photo-storage 或 AI 解析器三份模板其中一份輸出的 export 名稱
// (三邊都寫成 !Sub "${Environment}-<名稱>")；AI 解析器模板輸出的名稱 (Go 函式 ARN) 由 infra/contract/aiparser 檢查它與 AI 解析器模板的對應，
// 而且 photo-resources 輸出的 PythonFunctionArn 確實被 API Gateway 匯入 (Python 路由不會因為少了匯入而默默消失)。
// 各模板輸出的名稱都是從模板的 Outputs 讀出來的，不寫死名稱。
// 另外也會檢查三個提供方 (photo-resources、photo-storage 與 AI 解析器) 的匯出名稱兩兩不重複：同一個名稱不能被兩邊同時 export。
// photo-storage 匯出的儲存桶名稱 (PhotoBucketName) 是給 photo-resources 與 AI 解析器匯入的，不被 API Gateway 匯入也不算問題
// (它與兩個後端匯入的名稱是否一致，由 TestPhotoStorageExportMatchesBackendImports 檢查)；
// 它在這裡的作用是參與名稱重複檢查，避免 photo-resources 或 AI 解析器又 export 同一個名稱。
// 只有被 API Gateway 匯入的 export 不能帶有 Condition：API Gateway 在每個環境都會匯入它們，帶條件的輸出只在部分環境存在，其他環境會匯入不到 (由 conditionalImportProblems 回報)。
// 沒有被匯入的帶條件 export 不回報，但仍參與上面的名稱重複檢查。
//
// 為什麼需要這個對照：photo-resources 屬於後端發版線，API Gateway 與 photo-storage 屬於平台發版線，
// 兩條線的 CI 各自只檢查自己的模板，只改其中一邊的 export 或匯入名稱時，兩邊的 CI 都會通過，
// 要到部署時才被 CloudFormation 拒絕 (找不到被匯入的 export，或 export 名稱已被別的 stack 使用)。
// 這個測試同時讀四份模板，而 Infra CI 在 infra/contract 以 ./... 執行全部測試，
// 所以只改 photo-resources 的 PR 也會跑到它，在 PR 上就失敗，不必等到部署。
func TestAPIGatewayImportsMatchExportedNames(t *testing.T) {
	apiGateway := loadTemplateAt(t, APIGatewayTemplate)
	photoResources := loadTemplateAt(t, PhotoResourcesTemplate)
	photoStorage := loadTemplateAt(t, PhotoStorageTemplate)
	aiParser := loadTemplateAt(t, AIParserTemplate)

	imported := importedNames(t, APIGatewayTemplate, apiGateway)
	photoExports, photoConditional := exportedNames(t, PhotoResourcesTemplate, photoResources)
	storageExports, storageConditional := exportedNames(t, PhotoStorageTemplate, photoStorage)
	aiParserExports, aiParserConditional := exportedNames(t, AIParserTemplate, aiParser)

	providers := []exportProvider{
		{Path: PhotoResourcesTemplate, Exports: photoExports, Conditional: photoConditional},
		{Path: PhotoStorageTemplate, Exports: storageExports, Conditional: storageConditional},
		{Path: AIParserTemplate, Exports: aiParserExports, Conditional: aiParserConditional},
	}

	// 任何兩份模板都不能 export 同一個名稱：同一個帳號與區域裡，同一個 export 名稱只能有一個，否則後部署的 stack 會失敗。
	// 帶條件的 export 也在匯出集合裡，所以同樣參與這個檢查。
	for first := range providers {
		for second := first + 1; second < len(providers); second++ {
			for _, conflict := range conflictingExportNames(providers[first].Exports, providers[second].Exports) {
				t.Errorf("%s 的輸出 %s 與 %s 的輸出 %s 都 export 了 %s%s：同一個帳號與區域的 export 名稱必須唯一，後部署的 stack 會失敗",
					providers[first].Path, conflict.FirstOutput, providers[second].Path, conflict.SecondOutput, environmentExportPrefix, conflict.Name)
			}
		}
	}

	// 沒有任何匯入代表檢查沒有對象，不能因此默默通過。
	if len(imported) == 0 {
		t.Errorf("%s 沒有任何可辨認的 Fn::ImportValue：API Gateway 的整合與呼叫權限應該匯入函式的 ARN", APIGatewayTemplate)
	}

	// 每個匯入的名稱，都必須是三個提供方其中一個 export 的。
	for _, name := range slices.Sorted(maps.Keys(imported)) {
		exportedBySomeone := false
		for _, provider := range providers {
			if _, found := provider.Exports[name]; found {
				exportedBySomeone = true
			}
		}
		if !exportedBySomeone {
			t.Errorf("%s (第 %d 行) 匯入了 %s%s，但 %s、%s 與 %s 的輸出都沒有 export 這個名稱：只改了其中一邊的名稱，部署時會被 CloudFormation 拒絕",
				APIGatewayTemplate, imported[name], environmentExportPrefix, name, PhotoResourcesTemplate, PhotoStorageTemplate, AIParserTemplate)
		}
	}

	// 被 API Gateway 匯入的帶條件 export 要回報：API Gateway 在每個環境都會匯入它，條件不成立的環境部署時會匯入不到。
	// 沒有被匯入的帶條件 export 不回報，它仍參與上面的名稱重複檢查。
	for _, provider := range providers {
		for _, problem := range conditionalImportProblems(provider.Path, imported, provider.Conditional) {
			t.Error(problem)
		}
	}

	// photo-resources 輸出的 PythonFunctionArn 必須被 API Gateway 匯入。
	pythonOutput, declared := photoResources.Outputs[pythonArnOutput]
	if !declared {
		t.Errorf("%s 沒有輸出 %s：API Gateway 的 Python 路由匯入的函式 ARN 沒有提供方", PhotoResourcesTemplate, pythonArnOutput)
		return
	}
	if pythonOutput.ExportName == nil {
		t.Errorf("%s 的輸出 %s 沒有 export：API Gateway 匯入不到 Python 函式的 ARN", PhotoResourcesTemplate, pythonArnOutput)
		return
	}
	// export 名稱的寫法不合規定時，exportedNames 已經回報錯誤，所以這裡只處理寫法正確的 export (帶條件的 export 也在內，它若被匯入，問題由 conditionalImportProblems 回報)。
	for exportName, outputName := range photoExports {
		if outputName != pythonArnOutput {
			continue
		}
		if _, isImported := imported[exportName]; !isImported {
			t.Errorf("%s 輸出 %s 的 export 名稱是 %s%s，但 %s 沒有匯入它：API Gateway 的 Python 路由不會指向 Python 函式",
				PhotoResourcesTemplate, pythonArnOutput, environmentExportPrefix, exportName, APIGatewayTemplate)
		}
	}
}

// spectra-scenario: delivery-pipelines / Leave both function release lines untouched by photo storage changes
//
// TestPhotoStorageExportMatchesBackendImports 確認 photo-storage 匯出的儲存桶名稱，就是 photo-resources 與 AI 解析器兩份模板匯入的名稱：
// photo-storage 的輸出 PhotoBucketName 有 export (寫成 !Sub "${Environment}-<名稱>"，而且沒有條件，否則條件不成立的環境匯入不到)，
// photo-resources 與 AI 解析器模板都匯入這個名稱，而且它們匯入的每個名稱 (寫成 !Sub "${Environment}-<名稱>") 都是 photo-storage 匯出的。
// 唯一的例外是 nonBucketImports 列出的名稱 (AI 解析器模板匯入的任務服務函式 ARN)：它不是儲存桶名稱，由 photo-resources 匯出，不要求 photo-storage 匯出；
// 除此之外的匯入，包括寫錯的儲存桶名稱，一律照舊要求 photo-storage 匯出，不會被放行。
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
		t.Fatalf("%s 的輸出 %s 沒有寫成 !Sub \"%s<名稱>\" 的 export：照片服務資源與 AI 解析器模板匯入的儲存桶名稱沒有提供方", PhotoStorageTemplate, photoBucketOutput, environmentExportPrefix)
	}
	if export, isConditional := conditional[bucketExport]; isConditional {
		t.Errorf("%s 的輸出 %s 帶有條件 %s：條件不成立的環境匯入不到儲存桶名稱，照片服務資源與 AI 解析器模板在每個環境都會匯入它", PhotoStorageTemplate, export.Output, export.Condition)
	}

	for _, backendPath := range []string{PhotoResourcesTemplate, AIParserTemplate} {
		imported := importedNames(t, backendPath, loadTemplateAt(t, backendPath))
		_, importsBucket := imported[bucketExport]
		if !importsBucket {
			t.Errorf("%s 沒有匯入 %s%s：%s 匯出的儲存桶名稱沒有人使用，這份模板的儲存桶名稱不是來自它", backendPath, environmentExportPrefix, bucketExport, PhotoStorageTemplate)
		}
		for _, name := range slices.Sorted(maps.Keys(imported)) {
			// 不是儲存桶名稱的匯入 (nonBucketImports) 由別的 stack 匯出，不要求 photo-storage 匯出。
			if slices.Contains(nonBucketImports[backendPath], name) {
				continue
			}
			if _, exported := exports[name]; !exported {
				t.Errorf("%s (第 %d 行) 匯入了 %s%s，但 %s 的輸出都沒有 export 這個名稱：只改了其中一邊的名稱，部署時會被 CloudFormation 拒絕", backendPath, imported[name], environmentExportPrefix, name, PhotoStorageTemplate)
			}
		}
	}
}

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

// TestConditionalImportProblems 以已知樣本確認 conditionalImportProblems：
// 帶條件且被匯入要回報一則 (說明裡有模板路徑、輸出名稱、條件名稱與 ${Environment}-<名稱>)，帶條件但沒有被匯入不回報，
// 沒有條件 (不在帶條件的 export 裡) 但被匯入也不回報，多個帶條件且被匯入的依名稱排序。
func TestConditionalImportProblems(t *testing.T) {
	// samplePath 是樣本模板的路徑，只用來確認問題的說明開頭寫的是哪一份模板。
	const samplePath = "sample.yaml"
	tests := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// imported 是 API Gateway 匯入的名稱 (名稱對行號)。
		imported map[string]int
		// conditional 是帶條件的 export (名稱對提供它的輸出與條件)。
		conditional map[string]conditionalExport
		// wantNames 是預期回報問題的 export 名稱，依名稱排序；沒有問題時是 nil。
		wantNames []string
	}{
		{
			name:        "帶條件且被匯入：回報一則問題",
			imported:    map[string]int{"SomeArn": 12},
			conditional: map[string]conditionalExport{"SomeArn": {Output: "SomeOutput", Condition: "IsTest"}},
			wantNames:   []string{"SomeArn"},
		},
		{
			name:        "帶條件但沒有被匯入：不回報",
			imported:    map[string]int{"OtherArn": 12},
			conditional: map[string]conditionalExport{"SomeArn": {Output: "SomeOutput", Condition: "IsTest"}},
			wantNames:   nil,
		},
		{
			name:        "沒有條件但被匯入：不回報",
			imported:    map[string]int{"SomeArn": 12},
			conditional: map[string]conditionalExport{},
			wantNames:   nil,
		},
		{
			name:     "多個帶條件且被匯入：依名稱排序",
			imported: map[string]int{"Zeta": 30, "Alpha": 12, "Mid": 20, "Only": 40},
			conditional: map[string]conditionalExport{
				"Zeta":  {Output: "ZetaOutput", Condition: "IsTest"},
				"Alpha": {Output: "AlphaOutput", Condition: "IsDev"},
				"Mid":   {Output: "MidOutput", Condition: "IsTest"},
			},
			wantNames: []string{"Alpha", "Mid", "Zeta"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := conditionalImportProblems(samplePath, tt.imported, tt.conditional)
			if len(problems) != len(tt.wantNames) {
				t.Fatalf("問題清單有 %d 則 (%q)，預期是 %d 則", len(problems), problems, len(tt.wantNames))
			}
			for i, name := range tt.wantNames {
				export := tt.conditional[name]
				// 每一則問題都要寫出模板路徑、輸出名稱、條件名稱，以及 ${Environment}-<名稱>，而且順序與 wantNames 相同。
				for _, mention := range []string{samplePath, export.Output, export.Condition, environmentExportPrefix + name} {
					if !strings.Contains(problems[i], mention) {
						t.Errorf("第 %d 則問題應該提到 %s，實際是 %q", i+1, mention, problems[i])
					}
				}
			}
		})
	}
}
