package contract

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Template 是載入後的一份 CloudFormation 模板，各區段都保留 yaml.Node，
// 讓簡寫標籤 (!Ref、!Sub 等) 在斷言時仍可辨認。
type Template struct {
	// Path 是載入時傳入的檔案路徑，只用在錯誤訊息與測試失敗訊息。
	Path string
	// Document 是整份模板最上層的 mapping 節點 (不含 YAML 外層的 document 節點)。
	Document *yaml.Node
	// Parameters 是 Parameters 區段，鍵是參數名稱；模板沒有這個區段時是空的 map。
	Parameters map[string]Parameter
	// Conditions 是 Conditions 區段，鍵是條件名稱，值是該條件的運算式節點；沒有這個區段時是空的 map。
	Conditions map[string]*yaml.Node
	// Mappings 是 Mappings 區段的 mapping 節點；模板沒有這個區段時是 nil。
	Mappings *yaml.Node
	// Resources 是 Resources 區段，鍵是資源的邏輯名稱 (Logical ID)；沒有這個區段時是空的 map。
	Resources map[string]Resource
	// Outputs 是 Outputs 區段，鍵是輸出名稱；沒有這個區段時是空的 map。
	Outputs map[string]Output
}

// Parameter 是模板 Parameters 區段裡的一個參數。
type Parameter struct {
	// Name 是參數名稱 (Parameters 底下的鍵)。
	Name string
	// Type 是參數的 Type 欄位，例如 String。
	Type string
	// Default 是預設值；模板沒有寫 Default 時是 nil (和寫成空字串 "" 是不同的情況)。
	Default *string
	// AllowedValues 是允許的值清單；模板沒有寫時是 nil。
	AllowedValues []string
	// NoEcho 表示參數是否設為 true (在主控台與 API 回應中遮蔽值)。
	NoEcho bool
}

// Resource 是模板 Resources 區段裡的一個資源。
type Resource struct {
	// LogicalID 是資源的邏輯名稱 (Resources 底下的鍵)。
	LogicalID string
	// Type 是資源類型，例如 AWS::S3::Bucket。
	Type string
	// Condition 是資源的 Condition 欄位 (條件名稱)；沒有寫時是空字串。
	Condition string
	// DeletionPolicy 是資源的 DeletionPolicy 欄位；沒有寫時是空字串。
	DeletionPolicy string
	// UpdateReplacePolicy 是資源的 UpdateReplacePolicy 欄位；沒有寫時是空字串。
	UpdateReplacePolicy string
	// DependsOn 是資源的 DependsOn 欄位，單一字串與清單寫法都攤平成清單；沒有寫時是 nil。
	DependsOn []string
	// Properties 是資源的 Properties 節點；沒有寫時是 nil。
	Properties *yaml.Node
	// Metadata 是資源的 Metadata 節點；沒有寫時是 nil。
	Metadata *yaml.Node
	// Node 是整個資源的 mapping 節點 (含 Type、Properties 與其他欄位)，要檢查上面沒有列出的欄位時使用。
	Node *yaml.Node
}

// Output 是模板 Outputs 區段裡的一個輸出。
type Output struct {
	// Name 是輸出名稱 (Outputs 底下的鍵)。
	Name string
	// Condition 是輸出的 Condition 欄位 (條件名稱)；沒有寫時是空字串。
	Condition string
	// Value 是輸出的 Value 節點。
	Value *yaml.Node
	// ExportName 是 Export.Name 節點；輸出沒有 Export 時是 nil。
	ExportName *yaml.Node
}

// LoadTemplate 讀取並解析一份 CloudFormation 模板。
//
// 以下情況會回傳錯誤，而不是默默接受：檔案讀不到、最上層不是 mapping (含空檔案)、
// 任何層級的 mapping 有重複的鍵、出現不在已知清單內的「!」開頭自訂標籤
// (已知清單是 Ref、Condition、If、Sub、GetAtt、ImportValue、Equals、And、Or、Not、Join、Select、Split、
// FindInMap、Base64、Cidr、GetAZs；標籤區分大小寫，「!!」開頭的 YAML 標準標籤不受限制)、
// 使用 YAML 的 anchor、alias 或合併鍵 (<<)、
// 資源缺少 Type，或資源的 Condition、DeletionPolicy、UpdateReplacePolicy 不是純文字 (例如寫成 !If)。
// 錯誤訊息會指出檔案路徑，並盡量指出出問題的標籤、鍵名或資源名稱。
func LoadTemplate(path string) (*Template, error) {
	root, err := readMappingDocument(path, true)
	if err != nil {
		return nil, err
	}

	tpl := &Template{Path: path, Document: root}
	if err := tpl.loadParameters(); err != nil {
		return nil, err
	}
	if err := tpl.loadConditions(); err != nil {
		return nil, err
	}
	if err := tpl.loadMappings(); err != nil {
		return nil, err
	}
	if err := tpl.loadResources(); err != nil {
		return nil, err
	}
	if err := tpl.loadOutputs(); err != nil {
		return nil, err
	}
	return tpl, nil
}

// FindInMap 查詢 Mappings 區段：回傳 mapName 這張表裡、topKey 底下、secondKey 對應的節點。
// 表、第一層鍵或第二層鍵任何一個找不到 (含模板根本沒有 Mappings 區段) 都回傳錯誤，錯誤訊息會指出找不到的名稱。
func (tpl *Template) FindInMap(mapName, topKey, secondKey string) (*yaml.Node, error) {
	if tpl.Mappings == nil {
		return nil, fmt.Errorf("模板 %s 沒有 Mappings 區段，找不到對照表 %s", tpl.Path, mapName)
	}
	table, found := mappingGet(tpl.Mappings, mapName)
	if !found {
		return nil, fmt.Errorf("模板 %s 的 Mappings 裡沒有對照表 %s", tpl.Path, mapName)
	}
	group, found := mappingGet(table, topKey)
	if !found {
		return nil, fmt.Errorf("模板 %s 的對照表 %s 裡沒有第一層鍵 %s", tpl.Path, mapName, topKey)
	}
	value, found := mappingGet(group, secondKey)
	if !found {
		return nil, fmt.Errorf("模板 %s 的對照表 %s 在第一層鍵 %s 底下沒有第二層鍵 %s", tpl.Path, mapName, topKey, secondKey)
	}
	return value, nil
}

// section 取出最上層的一個區段 (例如 Parameters)，區段必須是 mapping。
// 模板沒有這個區段，或區段是空值時回傳 nil (不是錯誤)；區段存在但不是 mapping 時回傳錯誤。
func (tpl *Template) section(name string) (*yaml.Node, error) {
	node, found := mappingGet(tpl.Document, name)
	if !found || isNull(node) {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("模板 %s 的 %s 區段必須是 mapping (第 %d 行)", tpl.Path, name, node.Line)
	}
	return node, nil
}

// loadParameters 解析 Parameters 區段，填入 tpl.Parameters (沒有這個區段時是空的 map)。
func (tpl *Template) loadParameters() error {
	tpl.Parameters = make(map[string]Parameter)
	section, err := tpl.section("Parameters")
	if err != nil || section == nil {
		return err
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		name := section.Content[i].Value
		parameter, err := tpl.parseParameter(name, section.Content[i+1])
		if err != nil {
			return err
		}
		tpl.Parameters[name] = parameter
	}
	return nil
}

// parseParameter 解析一個參數的內容。Default、AllowedValues 的項目必須是純文字，NoEcho 必須是 true 或 false。
func (tpl *Template) parseParameter(name string, node *yaml.Node) (Parameter, error) {
	description := fmt.Sprintf("模板 %s 的參數 %s", tpl.Path, name)
	if node.Kind != yaml.MappingNode {
		return Parameter{}, fmt.Errorf("%s 的內容必須是 mapping (第 %d 行)", description, node.Line)
	}

	parameter := Parameter{Name: name}
	paramType, _, err := optionalScalar(node, "Type", description)
	if err != nil {
		return Parameter{}, err
	}
	parameter.Type = paramType

	if defaultNode, found := mappingGet(node, "Default"); found {
		text, plain := plainScalar(defaultNode)
		if !plain {
			return Parameter{}, fmt.Errorf("%s 的 Default 必須是純文字 (第 %d 行)", description, defaultNode.Line)
		}
		parameter.Default = &text
	}

	if parameter.AllowedValues, err = scalarList(node, "AllowedValues", description, false); err != nil {
		return Parameter{}, err
	}
	if parameter.NoEcho, err = optionalBool(node, "NoEcho", description); err != nil {
		return Parameter{}, err
	}
	return parameter, nil
}

// loadConditions 解析 Conditions 區段，填入 tpl.Conditions (沒有這個區段時是空的 map)；
// 條件的運算式保留成節點，要用 EvaluateConditions 才會求值。
func (tpl *Template) loadConditions() error {
	tpl.Conditions = make(map[string]*yaml.Node)
	section, err := tpl.section("Conditions")
	if err != nil || section == nil {
		return err
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		tpl.Conditions[section.Content[i].Value] = section.Content[i+1]
	}
	return nil
}

// loadMappings 解析 Mappings 區段，填入 tpl.Mappings (沒有這個區段時是 nil)。
func (tpl *Template) loadMappings() error {
	section, err := tpl.section("Mappings")
	if err != nil {
		return err
	}
	tpl.Mappings = section
	return nil
}

// loadResources 解析 Resources 區段，填入 tpl.Resources (沒有這個區段時是空的 map)。
func (tpl *Template) loadResources() error {
	tpl.Resources = make(map[string]Resource)
	section, err := tpl.section("Resources")
	if err != nil || section == nil {
		return err
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		logicalID := section.Content[i].Value
		resource, err := tpl.parseResource(logicalID, section.Content[i+1])
		if err != nil {
			return err
		}
		tpl.Resources[logicalID] = resource
	}
	return nil
}

// parseResource 解析一個資源的內容。Type 必須存在；Type、Condition、DeletionPolicy、UpdateReplacePolicy
// 必須是純文字 (不能是 !If 這類函式)，因為一致性檢查要用固定的值判斷它們。
func (tpl *Template) parseResource(logicalID string, node *yaml.Node) (Resource, error) {
	description := fmt.Sprintf("模板 %s 的資源 %s", tpl.Path, logicalID)
	if node.Kind != yaml.MappingNode {
		return Resource{}, fmt.Errorf("%s 的內容必須是 mapping (第 %d 行)", description, node.Line)
	}

	resource := Resource{LogicalID: logicalID, Node: node}
	resourceType, found, err := optionalScalar(node, "Type", description)
	if err != nil {
		return Resource{}, err
	}
	if !found || resourceType == "" {
		return Resource{}, fmt.Errorf("%s 缺少 Type (第 %d 行)", description, node.Line)
	}
	resource.Type = resourceType

	if resource.Condition, _, err = optionalScalar(node, "Condition", description); err != nil {
		return Resource{}, err
	}
	if resource.DeletionPolicy, _, err = optionalScalar(node, "DeletionPolicy", description); err != nil {
		return Resource{}, err
	}
	if resource.UpdateReplacePolicy, _, err = optionalScalar(node, "UpdateReplacePolicy", description); err != nil {
		return Resource{}, err
	}
	if resource.DependsOn, err = scalarList(node, "DependsOn", description, true); err != nil {
		return Resource{}, err
	}
	resource.Properties, _ = mappingGet(node, "Properties")
	resource.Metadata, _ = mappingGet(node, "Metadata")
	return resource, nil
}

// loadOutputs 解析 Outputs 區段，填入 tpl.Outputs (沒有這個區段時是空的 map)。
func (tpl *Template) loadOutputs() error {
	tpl.Outputs = make(map[string]Output)
	section, err := tpl.section("Outputs")
	if err != nil || section == nil {
		return err
	}
	for i := 0; i+1 < len(section.Content); i += 2 {
		name := section.Content[i].Value
		output, err := tpl.parseOutput(name, section.Content[i+1])
		if err != nil {
			return err
		}
		tpl.Outputs[name] = output
	}
	return nil
}

// parseOutput 解析一個輸出的內容。Value 必須存在；有 Export 時必須有 Name。
func (tpl *Template) parseOutput(name string, node *yaml.Node) (Output, error) {
	description := fmt.Sprintf("模板 %s 的輸出 %s", tpl.Path, name)
	if node.Kind != yaml.MappingNode {
		return Output{}, fmt.Errorf("%s 的內容必須是 mapping (第 %d 行)", description, node.Line)
	}

	output := Output{Name: name}
	condition, _, err := optionalScalar(node, "Condition", description)
	if err != nil {
		return Output{}, err
	}
	output.Condition = condition

	value, found := mappingGet(node, "Value")
	if !found {
		return Output{}, fmt.Errorf("%s 缺少 Value (第 %d 行)", description, node.Line)
	}
	output.Value = value

	if export, found := mappingGet(node, "Export"); found {
		exportName, hasName := mappingGet(export, "Name")
		if !hasName {
			return Output{}, fmt.Errorf("%s 的 Export 必須是含有 Name 的 mapping (第 %d 行)", description, export.Line)
		}
		output.ExportName = exportName
	}
	return output, nil
}

// optionalScalar 讀取 owner mapping 裡的一個純文字欄位，回傳 (內容, 欄位是否存在, 錯誤)。
// 欄位不存在時回傳空字串與 false；欄位存在但不是純文字 (例如寫成 !If 或清單) 時回傳錯誤。
// description 說明 owner 是哪個物件，只用在錯誤訊息。
func optionalScalar(owner *yaml.Node, key, description string) (string, bool, error) {
	node, found := mappingGet(owner, key)
	if !found {
		return "", false, nil
	}
	text, plain := plainScalar(node)
	if !plain {
		return "", true, fmt.Errorf("%s 的 %s 必須是純文字，不能是函式或清單 (第 %d 行)", description, key, node.Line)
	}
	return text, true, nil
}

// scalarList 讀取 owner mapping 裡的一個「純文字清單」欄位。欄位不存在時回傳 nil。
// allowSingle 為 true 時，單一純文字 (例如 DependsOn: Foo) 也接受，並當成只有一個項目的清單。
// 欄位存在但不是純文字清單時回傳錯誤。
func scalarList(owner *yaml.Node, key, description string, allowSingle bool) ([]string, error) {
	node, found := mappingGet(owner, key)
	if !found {
		return nil, nil
	}
	if single, plain := plainScalar(node); plain && allowSingle {
		return []string{single}, nil
	}
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("%s 的 %s 必須是純文字的清單 (第 %d 行)", description, key, node.Line)
	}
	values := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		text, plain := plainScalar(item)
		if !plain {
			return nil, fmt.Errorf("%s 的 %s 的項目必須是純文字 (第 %d 行)", description, key, item.Line)
		}
		values = append(values, text)
	}
	return values, nil
}

// optionalBool 讀取 owner mapping 裡的一個 true／false 欄位。欄位不存在時回傳 false；
// 欄位存在但不是 true 或 false 時回傳錯誤。
func optionalBool(owner *yaml.Node, key, description string) (bool, error) {
	node, found := mappingGet(owner, key)
	if !found {
		return false, nil
	}
	text, plain := plainScalar(node)
	switch {
	case plain && (text == "true" || text == "True" || text == "TRUE"):
		return true, nil
	case plain && (text == "false" || text == "False" || text == "FALSE"):
		return false, nil
	}
	return false, fmt.Errorf("%s 的 %s 必須是 true 或 false (第 %d 行)", description, key, node.Line)
}
