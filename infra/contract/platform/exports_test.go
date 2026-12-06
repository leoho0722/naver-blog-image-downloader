package platform

import (
	"maps"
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

// exportedNames 回傳 tpl 輸出裡有 export 的名稱：鍵是接在 ${Environment}- 後面的名稱，值是提供它的輸出名稱。
// 沒有 Export 的輸出不算 (其他 stack 匯入不到它)。
// 有 Export 但名稱不是 !Sub "${Environment}-<名稱>" 的寫法，或兩個輸出 export 同一個名稱時，
// 以 templatePath 說明是哪一份模板的哪一個輸出並回報錯誤，這個輸出不會出現在回傳的結果裡。
func exportedNames(t *testing.T, templatePath string, tpl *contract.Template) map[string]string {
	t.Helper()
	exported := make(map[string]string)
	for _, outputName := range slices.Sorted(maps.Keys(tpl.Outputs)) {
		output := tpl.Outputs[outputName]
		if output.ExportName == nil {
			continue
		}
		text, isSub := subTemplateText(output.ExportName)
		suffix, formatted := environmentSuffix(text)
		if !isSub || !formatted {
			t.Errorf("%s 的輸出 %s 的 export 名稱 (第 %d 行) 應該寫成 !Sub \"%s<名稱>\"：名稱被其他 stack 匯入後不能改，環境名稱不能寫死", templatePath, outputName, output.ExportName.Line, environmentExportPrefix)
			continue
		}
		if other, duplicated := exported[suffix]; duplicated {
			t.Errorf("%s 的輸出 %s 與輸出 %s 的 export 名稱相同 (%s%s)：export 名稱不能重複", templatePath, outputName, other, environmentExportPrefix, suffix)
			continue
		}
		exported[suffix] = outputName
	}
	return exported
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

// TestAPIGatewayImportsMatchExportedNames 確認 API Gateway 匯入的函式 ARN，另一邊真的有人 export：
// API Gateway 模板匯入的每個名稱，扣掉 AI 解析器模板輸出的名稱 (Go 函式 ARN，由 infra/contract/aiparser 檢查它與 AI 解析器模板的對應) 之後，
// 都必須是 photo-resources 模板輸出的 export 名稱 (兩邊都寫成 !Sub "${Environment}-<名稱>")，
// 而且 photo-resources 輸出的 PythonFunctionArn 確實被 API Gateway 匯入 (Python 路由不會因為少了匯入而默默消失)。
// AI 解析器模板輸出的名稱是從模板的 Outputs 讀出來的，不寫死名稱。
//
// 為什麼需要這個對照：photo-resources 屬於後端發版線，API Gateway 屬於平台發版線，
// 兩條線的 CI 各自只檢查自己的模板，只改其中一邊的 export 或匯入名稱時，兩邊的 CI 都會通過，
// 要到部署時才被 CloudFormation 拒絕 (找不到被匯入的 export)。
// 這個測試同時讀三份模板，而 Infra CI 在 infra/contract 以 ./... 執行全部測試，
// 所以只改 photo-resources 的 PR 也會跑到它，在 PR 上就失敗，不必等到部署。
func TestAPIGatewayImportsMatchExportedNames(t *testing.T) {
	apiGateway := loadTemplateAt(t, APIGatewayTemplate)
	photoResources := loadTemplateAt(t, PhotoResourcesTemplate)
	aiParser := loadTemplateAt(t, AIParserTemplate)

	imported := importedNames(t, APIGatewayTemplate, apiGateway)
	photoExports := exportedNames(t, PhotoResourcesTemplate, photoResources)
	aiParserExports := exportedNames(t, AIParserTemplate, aiParser)

	// 沒有任何匯入代表檢查沒有對象，不能因此默默通過。
	if len(imported) == 0 {
		t.Errorf("%s 沒有任何可辨認的 Fn::ImportValue：API Gateway 的整合與呼叫權限應該匯入函式的 ARN", APIGatewayTemplate)
	}

	// 每個匯入的名稱，不是 AI 解析器模板 export 的，就必須是 photo-resources 模板 export 的。
	for _, name := range slices.Sorted(maps.Keys(imported)) {
		if _, fromAiParser := aiParserExports[name]; fromAiParser {
			continue
		}
		if _, fromPhotoResources := photoExports[name]; !fromPhotoResources {
			t.Errorf("%s (第 %d 行) 匯入了 %s%s，但 %s 與 %s 的輸出都沒有 export 這個名稱：只改了其中一邊的名稱，部署時會被 CloudFormation 拒絕",
				APIGatewayTemplate, imported[name], environmentExportPrefix, name, PhotoResourcesTemplate, AIParserTemplate)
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
	// export 名稱的寫法不合規定時，exportedNames 已經回報錯誤，所以這裡只處理寫法正確的 export。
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
