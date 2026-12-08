package contract

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// PublicEntryFinding 是偵測到的一個公開入口：任何人不需要經過 API Gateway 的設定與驗證就能呼叫函式的資源。
type PublicEntryFinding struct {
	// LogicalID 是這個資源的邏輯名稱。
	LogicalID string
	// Reason 是它被視為公開入口的原因，只用在失敗訊息。
	Reason string
}

// literalValues 收集一段屬性節點「可能變成」的全部字面值 (文字)，不看條件的結果：
//   - Fn::If 的兩個分支都要走訪，巢狀的 Fn::If 也一併展開；不論條件在哪個環境成立或不成立，每個分支的值都會被收進來。
//   - 清單逐項走訪；其他的內建函式 (例如參數的 Ref) 與純文字，用 view 依這個環境化簡成文字後收進來。
//
// 這樣就算把公開的值藏在 Fn::If 目前沒被選中的分支，也逃不過檢查。
// 下列情況都回傳錯誤，不會默默略過，因為這時候無法確認有沒有公開入口：
//   - Fn::If 的運算元不是剛好 3 個。
//   - 化簡失敗 (不支援的內建函式)。
//   - 化簡後不是文字也不是文字清單，例如寫成 Fn::ImportValue：實際的值由另一個 stack 決定，這份模板看不到，不能當成沒有公開入口。
//   - 化簡後的文字還留著沒有值的參數的 ${名稱} (參數檔沒有給值，模板的預設值不算數；型別是 AWS::SSM::Parameter::Value<…> 的參數，這類參數的值是 Parameter Store 的鍵，也算沒有值)：部署更新既有 stack 時會沿用 stack 現有的值，預設值不能代表實際值，測試無從得知實際是什麼，不能當成沒有公開入口。
//   - 化簡後的文字含有 CloudFormation 動態參照 {{resolve:…}}：部署時才會換成參數儲存區或 Secrets Manager 的值，這份模板看不到實際的值，不能當成沒有公開入口。
//   - 化簡後的文字還留著資源的 ${名稱} (Ref 化簡成 ${資源}，Fn::GetAtt 化簡成 ${資源.屬性})：部署時才會換成資源的實際值，模板與參數檔都看不到，不能當成沒有公開入口；AWS:: 開頭的虛擬參數 (${AWS::AccountId} 等) 不算，見 findResourceValue。
func literalValues(view *EnvironmentView, node *yaml.Node) ([]string, error) {
	if node == nil {
		return nil, nil
	}
	if in, isFunction := AsIntrinsic(node); isFunction && in.Name == "Fn::If" {
		if in.Args == nil || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 {
			return nil, fmt.Errorf("第 %d 行的 Fn::If 需要剛好 3 個運算元 (條件名稱、條件為真時的值、條件為假時的值)", node.Line)
		}
		var values []string
		for _, branch := range in.Args.Content[1:] {
			branchValues, err := literalValues(view, branch)
			if err != nil {
				return nil, err
			}
			values = append(values, branchValues...)
		}
		return values, nil
	}
	if _, isFunction := AsIntrinsic(node); !isFunction && node.Kind == yaml.SequenceNode {
		var values []string
		for _, item := range node.Content {
			itemValues, err := literalValues(view, item)
			if err != nil {
				return nil, err
			}
			values = append(values, itemValues...)
		}
		return values, nil
	}
	rendered, err := view.renderResolved(node)
	if err != nil {
		return nil, fmt.Errorf("化簡第 %d 行的值失敗：%w", node.Line, err)
	}
	// 化簡後必須是文字 (或文字清單) 才能判斷是不是公開入口。
	// 變成 mapping 這類不是文字的結果 (例如 Fn::ImportValue) 代表真正的值在別處，無法確認，所以回報錯誤而不是略過。
	values, isText := AsStringList(rendered)
	if !isText {
		return nil, fmt.Errorf("第 %d 行的值化簡後不是文字 (例如由 Fn::ImportValue 從其他 stack 取得)，無法確認是不是公開入口", node.Line)
	}
	// 文字裡含有 CloudFormation 動態參照 {{resolve:…}}：部署時才會換成參數儲存區或 Secrets Manager 的值，這份模板看不到實際的值，無法確認是不是公開入口，所以回報錯誤，並指出行號。
	// 文字裡還留著沒有值的參數的 ${名稱} (參數檔沒有給值)：部署更新既有 stack 時這個參數會沿用現有的值，模板預設值不能代表實際值，無法確認是不是公開入口，所以回報錯誤，並指出行號與參數名稱。
	for _, value := range values {
		if containsDynamicReference(value) {
			return nil, fmt.Errorf("第 %d 行的值含有 CloudFormation 動態參照 ({{resolve:…}})，部署時才會換成參數儲存區或 Secrets Manager 的值，無法確認是不是公開入口", node.Line)
		}
		if name, found := findParameterWithoutValue(view, value); found {
			// 型別是 SSM 的參數，這類參數的值是 Parameter Store 的鍵，要另外說明，讓使用者知道原因是參數的型別，不是參數檔漏填。
			if parameter := view.Template.Parameters[name]; isSSMValueParameter(parameter) {
				return nil, fmt.Errorf("第 %d 行的值用到參數 %s，它的型別是 %s，這類參數的值是 Parameter Store 的鍵，部署時才換成實際值，無法確認是不是公開入口", node.Line, name, parameter.Type)
			}
			return nil, fmt.Errorf("第 %d 行的值用到參數 %s，參數檔沒有給值，更新既有 stack 時會沿用現有的值，模板預設值不能代表實際值，請在參數檔明確給值，無法確認是不是公開入口", node.Line, name)
		}
		// 文字裡還留著資源的 ${名稱} (Ref 或 Fn::GetAtt 化簡後的樣子)：部署時才會換成資源的實際值，無法確認是不是公開入口，所以回報錯誤，並指出行號與名稱。
		// 這個檢查放在沒有值的參數的檢查之後，所以沒有值的參數仍然維持原本的訊息。
		if name, found := findResourceValue(view, value); found {
			return nil, fmt.Errorf("第 %d 行的值用到 ${%s}，這是其他資源的值 (例如 Ref 或 Fn::GetAtt)，部署時才知道，無法確認是不是公開入口", node.Line, name)
		}
	}
	return values, nil
}

// findParameterWithoutValue 找出文字裡第一個「沒有值的參數」，回傳參數名稱與 true；找不到就回傳 ("", false)。
// 文字裡的 ${名稱} 必須同時符合兩點才算：名稱是模板宣告的參數 (Template.Parameters 有它)，而且 view 的 Effective 沒有它的值。
// 呼叫端傳入的是只用參數檔值的檢視 (見 FindPublicEntryPoints 建立的 givenOnly)，所以 Effective 沒有它，就代表參數檔沒有給值，或它是 SSM 型別的參數 (見 givenValuesOnly)；模板的預設值不算數。
// 虛擬參數 (${AWS::AccountId} 等) 與資源的 ${名稱} (${PhotoBucket}、${PythonFunction.Arn} 等) 不是模板的參數，不會被找到。
func findParameterWithoutValue(view *EnvironmentView, text string) (string, bool) {
	for _, placeholder := range subPlaceholder.FindAllString(text, -1) {
		// 去掉開頭的 "${" 與結尾的 "}" 就是名稱。
		name := placeholder[2 : len(placeholder)-1]
		if _, isParameter := view.Template.Parameters[name]; !isParameter {
			continue
		}
		if _, hasValue := view.Effective[name]; !hasValue {
			return name, true
		}
	}
	return "", false
}

// findResourceValue 找出文字裡第一個「資源的值」的 ${名稱}，回傳名稱與 true；找不到就回傳 ("", false)。
// 資源的值是 Ref 或 Fn::GetAtt 化簡後留下的 ${資源名稱} 或 ${資源.屬性}：部署時才會換成資源的實際值，模板與參數檔看不到，無法確認是不是公開入口。
// 下列的 ${…} 不算資源的值，略過不看：
//   - AWS:: 開頭的虛擬參數 (${AWS::AccountId}、${AWS::Region} 等)：值固定，不會是 * 或萬用路由。
//   - 模板宣告的參數：沒有值的參數由 findParameterWithoutValue 回報，有值的參數在化簡時就已經換成實際的值。
//   - 以 ${! 開頭的跳脫寫法 (例如 ${!Literal})：CloudFormation 會把它變成字面的 ${Literal}，不是任何值的參照。
//
// 跳脫寫法要在這裡明確略過：subPlaceholder 的樣式是 \$\{[^}]+\}，會連 ${!Literal} 一起比對到。
// 化簡時它會原樣保留，文字裡仍是 ${!Literal}，但 FindPublicEntryPoints 只比對 *、ANY 開頭與 $default，這個差異不影響判斷。
func findResourceValue(view *EnvironmentView, text string) (string, bool) {
	for _, placeholder := range subPlaceholder.FindAllString(text, -1) {
		// 去掉開頭的 "${" 與結尾的 "}" 就是名稱。
		name := placeholder[2 : len(placeholder)-1]
		// AWS:: 開頭的是虛擬參數，! 開頭的是跳脫寫法，兩者都不是資源的值。
		if strings.HasPrefix(name, "AWS::") || strings.HasPrefix(name, "!") {
			continue
		}
		// 模板宣告的參數不是資源的值，沒有值的參數交給 findParameterWithoutValue 回報。
		if _, isParameter := view.Template.Parameters[name]; isParameter {
			continue
		}
		return name, true
	}
	return "", false
}

// ssmValueTypePrefix 是 SSM 參數值的型別開頭，完整的型別例如 AWS::SSM::Parameter::Value<String>。
// 這種參數的值是 Parameter Store 的鍵，部署時 CloudFormation 才會去讀出實際的值，從模板與參數檔無法得知，所以不能拿來判斷公開入口。
const ssmValueTypePrefix = "AWS::SSM::Parameter::Value<"

// isSSMValueParameter 回報參數的型別是不是 SSM 參數值 (型別以 AWS::SSM::Parameter::Value< 開頭)。
// 這種參數就算參數檔給了值，那個值也只是 Parameter Store 的鍵，所以在只用參數檔值的檢視裡視為沒有值 (見 givenValuesOnly)。
func isSSMValueParameter(parameter Parameter) bool {
	return strings.HasPrefix(parameter.Type, ssmValueTypePrefix)
}

// givenValuesOnly 回傳參數檔給的值 (view.Given) 的複本，並略過型別是 SSM 的參數 (見 isSSMValueParameter)。
// 被略過的參數不會出現在結果裡，化簡時就保留 ${名稱}，之後由 findParameterWithoutValue 回報錯誤。
// 回傳的是新的 map，不會改到 view.Given。
func givenValuesOnly(view *EnvironmentView) map[string]string {
	values := make(map[string]string, len(view.Given))
	for name, value := range view.Given {
		if parameter, isParameter := view.Template.Parameters[name]; isParameter && isSSMValueParameter(parameter) {
			continue
		}
		values[name] = value
	}
	return values
}

// containsDynamicReference 回報文字裡是否含有 CloudFormation 動態參照 {{resolve:…}}，例如 {{resolve:ssm:…}} 或 {{resolve:secretsmanager:…}}。
// 只比對開頭的 {{resolve: 就夠了，不解析參照的內容：不論內容是什麼，部署時都會換成別的值，從模板本身無法確認，所以不需要知道它指向哪裡。
func containsDynamicReference(text string) bool {
	return strings.Contains(text, "{{resolve:")
}

// propertyLiterals 收集資源的某個屬性 (例如 Principal、RouteKey) 可能出現的全部字面值，做法見 literalValues。
// view 必須是只用參數檔值的檢視 (見 FindPublicEntryPoints)，這樣沒有值的參數 (模板只有預設值的參數，以及型別是 SSM 的參數) 與資源的 ${名稱} 才會保留在文字裡並被回報。
// 資源沒有 Properties 或沒有這個屬性時回傳空的結果 (確定沒有)；
// Properties 不是一般的 mapping (例如整段包在內建函式裡)、屬性的值化簡後不是文字 (例如寫成 Fn::ImportValue)，
// 或化簡後的文字還留著沒有值的參數的 ${名稱}、資源的 ${名稱}，或含有 CloudFormation 動態參照 {{resolve:…}} 時，回傳錯誤，因為這樣就無法確認裡面有沒有公開入口；錯誤訊息會附上資源名稱與屬性名稱。
func propertyLiterals(view *EnvironmentView, logicalID string, resource Resource, property string) ([]string, error) {
	if resource.Properties == nil {
		return nil, nil
	}
	if _, isFunction := AsIntrinsic(resource.Properties); isFunction || resource.Properties.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("資源 %s 的 Properties (第 %d 行) 不是一般的 mapping，無法確認 %s 有沒有公開入口", logicalID, resource.Properties.Line, property)
	}
	value, found := Lookup(resource.Properties, property)
	if !found {
		return nil, nil
	}
	values, err := literalValues(view, value)
	if err != nil {
		return nil, fmt.Errorf("資源 %s 的 %s：%w", logicalID, property, err)
	}
	return values, nil
}

// defaultRouteKey 是 API Gateway 預設路由的 RouteKey 字面值 $default：沒有命中其他路由的請求都會走到它，所以它也算公開入口。
const defaultRouteKey = "$default"

// FindPublicEntryPoints 掃描 resources 裡的資源，回傳其中的公開入口 (依邏輯名稱排序)：
//   - 類型是 AWS::Lambda::Url (Function URL)：函式有了自己的公開網址，繞過 API Gateway。
//   - 類型是 AWS::Lambda::Permission，而且 Principal 是 *：任何人都能呼叫函式。
//   - 類型是 AWS::ApiGatewayV2::Route，而且 RouteKey 以「ANY 」開頭：萬用方法的路由，不屬於本專案設計的 POST 路由。
//   - 類型是 AWS::ApiGatewayV2::Route，而且 RouteKey 等於「$default」：預設路由，接收所有沒命中其他路由的請求，不屬於本專案設計的 POST 路由。
//
// Principal 與 RouteKey 不是只看「目前這個環境」化簡後的值：屬性寫成 Fn::If 時，每個分支 (含巢狀的 Fn::If) 的字面值都一起判斷，
// 任何一個分支是公開入口就算違規，所以不能把公開入口藏在另一個環境或另一種開關才會選中的分支裡。
// Principal 與 RouteKey 化簡時只用參數檔給的值，不用模板的預設值：部署更新既有 stack 時，參數檔沒給的參數會沿用 stack 現有的值，
// 模板的預設值只在第一次建立 stack 時才用到，所以預設值不能代表正式環境實際的 Principal 與 RouteKey。
// view 用來化簡參數的 Ref 等內建函式；化簡失敗時回傳錯誤。
// Principal 或 RouteKey 化簡後不是文字 (例如寫成 Fn::ImportValue，實際的值由另一個 stack 決定) 時也回傳錯誤：
// 這時候無法確認有沒有公開入口，不會當成沒有公開入口而通過。
// Principal 或 RouteKey 化簡後的文字還留著沒有值的參數的 ${名稱} (參數檔沒有給值，模板的預設值不算數) 時，同樣回傳錯誤，錯誤訊息會指出行號與參數名稱：
// 部署時會沿用 stack 現有的值，無法確認它是不是 * 或 ANY 開頭的路由、或 $default 路由。
// Principal 或 RouteKey 化簡後的文字還留著資源的 ${名稱} (資源的 Ref，例如 !Ref SomeRole 或 Fn::Sub 裡的 ${SomeRole}；Fn::GetAtt，例如 !GetAtt SomeRole.Arn 或 Fn::Sub 裡的 ${SomeRole.Arn}) 時，同樣回傳錯誤，錯誤訊息會指出行號與名稱：
// 部署時才會換成資源的實際值，從模板本身無法確認它是不是 * 或 ANY 開頭的路由、或 $default 路由。虛擬參數 (${AWS::AccountId} 等) 與 Fn::Sub 的跳脫寫法 ${!Literal} 不受影響。
// 型別是 AWS::SSM::Parameter::Value<…> 的參數也視為沒有值：這類參數的值是 Parameter Store 的鍵，不是實際的 Principal 或 RouteKey，部署時才會換成實際值，
// 所以就算參數檔給了鍵，用到它時同樣回傳錯誤，錯誤訊息會說明參數的型別與原因。
// Principal 或 RouteKey 化簡後的文字含有 CloudFormation 動態參照 {{resolve:…}} 時，同樣回傳錯誤，錯誤訊息會指出行號：
// 部署時才會換成參數儲存區或 Secrets Manager 的值，從模板本身無法確認它是不是 * 或 ANY 開頭的路由、或 $default 路由。
func FindPublicEntryPoints(view *EnvironmentView, resources map[string]Resource) ([]PublicEntryFinding, error) {
	// givenOnly 是 view 的複本，只把 Effective 換成 Given (參數檔給的值，加上呼叫端額外指定的值)，專門用來化簡 Principal 與 RouteKey。
	// Effective 是 Given 的複本，並略過型別是 SSM 的參數 (見 givenValuesOnly)，所以這裡沒有值的參數包括只有預設值的參數，以及 SSM 型別的參數。
	// 化簡後會保留它們的 ${名稱}，交給 findParameterWithoutValue 回報錯誤。
	// 條件結果與實際會建立的資源仍沿用 view 原本的，view 本身不會被改動；Effective 是新做的複本，不會影響 view.Given。
	givenOnly := *view
	givenOnly.Effective = givenValuesOnly(view)
	var findings []PublicEntryFinding
	for _, logicalID := range slices.Sorted(maps.Keys(resources)) {
		resource := resources[logicalID]
		switch resource.Type {
		case "AWS::Lambda::Url":
			findings = append(findings, PublicEntryFinding{logicalID, "類型是 AWS::Lambda::Url (Function URL)"})
		case "AWS::Lambda::Permission":
			principals, err := propertyLiterals(&givenOnly, logicalID, resource, "Principal")
			if err != nil {
				return nil, err
			}
			if slices.Contains(principals, "*") {
				findings = append(findings, PublicEntryFinding{logicalID, "呼叫權限的 Principal 是 * (含 Fn::If 各分支的值；任何人都能呼叫函式)"})
			}
		case "AWS::ApiGatewayV2::Route":
			routeKeys, err := propertyLiterals(&givenOnly, logicalID, resource, "RouteKey")
			if err != nil {
				return nil, err
			}
			for _, routeKey := range routeKeys {
				if strings.HasPrefix(routeKey, "ANY ") {
					findings = append(findings, PublicEntryFinding{logicalID, fmt.Sprintf("路由 %q 以 ANY 開頭 (含 Fn::If 各分支的值；萬用方法的路由)", routeKey)})
					break
				}
				// $default 是預設路由，沒有命中其他路由的請求都會走到它，所以和 ANY 開頭的路由一樣算公開入口。
				if routeKey == defaultRouteKey {
					findings = append(findings, PublicEntryFinding{logicalID, fmt.Sprintf("路由 %q 是預設路由 (含 Fn::If 各分支的值；接收所有沒命中其他路由的請求，不屬於本專案設計的 POST 路由)", routeKey)})
					break
				}
			}
		}
	}
	return findings, nil
}
