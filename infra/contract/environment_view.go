package contract

import (
	"fmt"
	"maps"
	"regexp"

	"gopkg.in/yaml.v3"
)

// subPlaceholder 比對 Fn::Sub 字串裡的 ${...} 佔位符。
var subPlaceholder = regexp.MustCompile(`\$\{[^}]+\}`)

// ParameterFilePath 回傳某個 stack 的參數檔，以 repo 根目錄起算的路徑 (infra/params/<stack 名稱>.json)。
func ParameterFilePath(stackName string) string {
	return "infra/params/" + stackName + ".json"
}

// EnvironmentView 是「同一份模板套上某個環境的參數檔」之後的檢視。
// 一份模板在不同環境下會建立不同的資源、有不同的屬性，各子套件的測試都透過這個檢視取得「這個環境實際的樣子」。
// 這個型別不依賴 testing：出錯時回傳 error，由各子套件接 testing.T 的薄包裝決定怎麼讓測試失敗。
type EnvironmentView struct {
	// Name 是這份檢視對應的 stack 名稱，只用在失敗訊息。
	Name string
	// Template 是載入後的模板。
	Template *Template
	// Given 是參數檔 (加上呼叫端額外指定的值) 明確給的參數值。
	Given map[string]string
	// Effective 是每個「有值」的參數的實際值：Given 有的用 Given，沒有就用模板的 Default；兩者都沒有的參數不在裡面。
	Effective map[string]string
	// Conditions 是依 Given 求出的每個條件結果。
	Conditions map[string]bool
	// Active 是條件成立後實際會建立的資源。
	Active map[string]Resource
}

// LoadEnvironmentView 載入 templatePath 這份模板 (以 repo 根目錄起算的路徑)，套上 stackName 的參數檔，
// 再疊上 extra (要模擬「本機額外傳入的受保護值」時使用，沒有就傳 nil)，求出條件與實際會建立的資源。
// 任何一步失敗都回傳錯誤，錯誤訊息會指出是哪一份模板或哪個 stack 的哪一步出了問題。
func LoadEnvironmentView(templatePath, stackName string, extra map[string]string) (*EnvironmentView, error) {
	templateFile, err := RepoPath(templatePath)
	if err != nil {
		return nil, fmt.Errorf("找不到模板 %s 的位置：%w", templatePath, err)
	}
	tpl, err := LoadTemplate(templateFile)
	if err != nil {
		return nil, fmt.Errorf("載入模板 %s 失敗：%w", templatePath, err)
	}
	parameterFile, err := RepoPath(ParameterFilePath(stackName))
	if err != nil {
		return nil, fmt.Errorf("找不到 %s 的參數檔位置：%w", stackName, err)
	}
	given, err := LoadParameterFile(parameterFile)
	if err != nil {
		return nil, fmt.Errorf("讀取 %s 的參數檔失敗：%w", stackName, err)
	}
	maps.Copy(given, extra)

	conditions, err := tpl.EvaluateConditions(given)
	if err != nil {
		return nil, fmt.Errorf("以 %s 的參數檔求值模板 %s 的條件失敗：%w", stackName, templatePath, err)
	}
	active, err := tpl.ActiveResources(conditions)
	if err != nil {
		return nil, fmt.Errorf("依 %s 的條件結果篩選模板 %s 的資源失敗：%w", stackName, templatePath, err)
	}

	effective := make(map[string]string, len(tpl.Parameters))
	for name, parameter := range tpl.Parameters {
		if parameter.Default != nil {
			effective[name] = *parameter.Default
		}
	}
	maps.Copy(effective, given)

	return &EnvironmentView{
		Name:       stackName,
		Template:   tpl,
		Given:      given,
		Effective:  effective,
		Conditions: conditions,
		Active:     active,
	}, nil
}

// Render 把一段模板節點化簡成一般的 Go 值，讓測試可以直接比對「這個環境實際的屬性」：
// Fn::If 依條件結果換成被選中的分支，Ref: AWS::NoValue 的屬性整個消失 (節點本身就被移除時回傳 nil)；
// 純文字一律是字串 (連 true、數字也是)；清單是 []any，mapping 是 map[string]any；
// 參數的 Ref 與 Fn::FindInMap 換成實際的值 (對照值是清單或 mapping 時，換成化簡後的清單或 mapping)，Fn::Sub 裡的參數與區域變數也換成實際的值；
// 其餘還沒有值的東西 (資源的 Ref 與 Fn::GetAtt、AWS:: 開頭的虛擬參數、沒有值的參數) 寫成 ${名稱} 的樣子，
// 例如 ${PhotoBucket}、${PythonFunction.Arn}、${AWS::StackName}、${PythonImageUri}；
// Fn::ImportValue 化簡成 {"Fn::ImportValue": 化簡後的參數}。遇到不支援的內建函式時回傳錯誤。
func (v *EnvironmentView) Render(node *yaml.Node) (any, error) {
	resolved, err := Resolve(node, v.Conditions)
	if err != nil {
		return nil, err
	}
	if resolved == nil {
		return nil, nil
	}
	return v.renderResolved(resolved)
}

// Properties 回傳一個實際會建立的資源，其 Properties 化簡後的樣子 (一個 map)；
// 資源沒有實際建立、沒有 Properties 或化簡失敗時回傳錯誤。
func (v *EnvironmentView) Properties(logicalID string) (map[string]any, error) {
	resource, active := v.Active[logicalID]
	if !active {
		return nil, fmt.Errorf("%s：資源 %s 沒有實際建立 (不在這個環境的資源清單裡)", v.Name, logicalID)
	}
	value, err := v.Render(resource.Properties)
	if err != nil {
		return nil, fmt.Errorf("%s：化簡資源 %s 的 Properties 失敗：%w", v.Name, logicalID, err)
	}
	fields, isObject := value.(map[string]any)
	if !isObject {
		return nil, fmt.Errorf("%s：資源 %s 的 Properties 化簡後不是 mapping：%s", v.Name, logicalID, DescribeValue(value))
	}
	return fields, nil
}

// renderResolved 是 Render 的遞迴實作，傳入的節點已經用 Resolve 化簡過 (沒有 Fn::If)。
func (v *EnvironmentView) renderResolved(node *yaml.Node) (any, error) {
	if in, isFunction := AsIntrinsic(node); isFunction {
		return v.renderIntrinsic(in)
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return node.Value, nil
	case yaml.SequenceNode:
		items := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			item, err := v.renderResolved(child)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		return items, nil
	case yaml.MappingNode:
		fields := make(map[string]any, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := v.renderResolved(node.Content[i+1])
			if err != nil {
				return nil, err
			}
			fields[node.Content[i].Value] = value
		}
		return fields, nil
	}
	return nil, fmt.Errorf("第 %d 行的節點種類不支援化簡", node.Line)
}

// renderIntrinsic 化簡一個內建函式呼叫，支援的函式見 Render 的說明。
func (v *EnvironmentView) renderIntrinsic(in Intrinsic) (any, error) {
	switch in.Name {
	case "Ref":
		if in.Args.Kind != yaml.ScalarNode {
			return nil, fmt.Errorf("Ref 的參數必須是名稱 (第 %d 行)", in.Args.Line)
		}
		return v.renderRef(in.Args.Value), nil
	case "Fn::GetAtt":
		resource, attribute, err := GetAttParts(in)
		if err != nil {
			return nil, err
		}
		return "${" + resource + "." + attribute + "}", nil
	case "Fn::Sub":
		return v.renderSub(in.Args)
	case "Fn::FindInMap":
		return v.renderFindInMap(in.Args)
	case "Fn::ImportValue":
		imported, err := v.renderResolved(in.Args)
		if err != nil {
			return nil, err
		}
		return map[string]any{"Fn::ImportValue": imported}, nil
	}
	return nil, fmt.Errorf("化簡不支援內建函式 %s", in.Name)
}

// renderRef 化簡 Ref：有值的參數換成它的實際值，其餘 (虛擬參數、資源、沒有值的參數) 寫成 ${名稱}。
func (v *EnvironmentView) renderRef(name string) string {
	if _, isParameter := v.Template.Parameters[name]; isParameter {
		if value, hasValue := v.Effective[name]; hasValue {
			return value
		}
	}
	return "${" + name + "}"
}

// renderSub 化簡 Fn::Sub：字串與「[字串, 區域變數 mapping]」兩種寫法都支援。
// 區域變數先化簡成字串再代入，其次代入有值的參數，其餘的 ${...} 原封不動留著。
func (v *EnvironmentView) renderSub(args *yaml.Node) (any, error) {
	var templateNode *yaml.Node
	variables := make(map[string]string)

	switch args.Kind {
	case yaml.ScalarNode:
		templateNode = args
	case yaml.SequenceNode:
		if len(args.Content) != 2 || args.Content[1].Kind != yaml.MappingNode {
			return nil, fmt.Errorf("Fn::Sub 的清單寫法必須是 [字串, 變數 mapping] (第 %d 行)", args.Line)
		}
		templateNode = args.Content[0]
		definitions := args.Content[1]
		for i := 0; i+1 < len(definitions.Content); i += 2 {
			value, err := v.renderResolved(definitions.Content[i+1])
			if err != nil {
				return nil, err
			}
			text, isText := value.(string)
			if !isText {
				return nil, fmt.Errorf("Fn::Sub 的變數 %s 必須化簡成字串 (第 %d 行)", definitions.Content[i].Value, definitions.Content[i+1].Line)
			}
			variables[definitions.Content[i].Value] = text
		}
	default:
		return nil, fmt.Errorf("Fn::Sub 的參數必須是字串或清單 (第 %d 行)", args.Line)
	}
	if templateNode.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("Fn::Sub 的樣板必須是字串 (第 %d 行)", templateNode.Line)
	}

	return subPlaceholder.ReplaceAllStringFunc(templateNode.Value, func(placeholder string) string {
		name := placeholder[2 : len(placeholder)-1]
		if value, found := variables[name]; found {
			return value
		}
		if _, isParameter := v.Template.Parameters[name]; isParameter {
			if value, hasValue := v.Effective[name]; hasValue {
				return value
			}
		}
		return placeholder
	}), nil
}

// renderFindInMap 化簡 Fn::FindInMap：三個運算元先化簡成字串，再到模板的 Mappings 查值，
// 查到的值依它的形狀化簡：純文字是字串，清單是 []any，mapping 是 map[string]any，
// 所以對照值是字串清單時，呼叫端拿到的就是那份清單 (不會變成空字串)。
func (v *EnvironmentView) renderFindInMap(args *yaml.Node) (any, error) {
	if args.Kind != yaml.SequenceNode || len(args.Content) != 3 {
		return nil, fmt.Errorf("Fn::FindInMap 需要剛好 3 個運算元 (第 %d 行)", args.Line)
	}
	keys := make([]string, 0, len(args.Content))
	for _, operand := range args.Content {
		value, err := v.renderResolved(operand)
		if err != nil {
			return nil, err
		}
		text, isText := value.(string)
		if !isText {
			return nil, fmt.Errorf("Fn::FindInMap 的運算元必須化簡成字串 (第 %d 行)", operand.Line)
		}
		keys = append(keys, text)
	}
	found, err := v.Template.FindInMap(keys[0], keys[1], keys[2])
	if err != nil {
		return nil, err
	}
	return v.renderResolved(found)
}
