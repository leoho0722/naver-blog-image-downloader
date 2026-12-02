package contract

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// ActiveResources 回傳在給定條件結果下實際會建立的資源：沒有 Condition 的資源，加上 Condition 為 true 的資源。
// conds 通常是 EvaluateConditions 的回傳值；資源引用了 conds 裡沒有的條件時回傳錯誤 (錯誤訊息會指出條件名稱)。
func (tpl *Template) ActiveResources(conds map[string]bool) (map[string]Resource, error) {
	active := make(map[string]Resource, len(tpl.Resources))
	for _, logicalID := range sortedNames(tpl.Resources) {
		resource := tpl.Resources[logicalID]
		if resource.Condition == "" {
			active[logicalID] = resource
			continue
		}
		enabled, known := conds[resource.Condition]
		if !known {
			return nil, fmt.Errorf("資源 %s 引用了未知的條件 %s", logicalID, resource.Condition)
		}
		if enabled {
			active[logicalID] = resource
		}
	}
	return active, nil
}

// Resolve 依條件結果簡化一段模板節點，回傳深拷貝 (不修改傳入的節點)：
// 每個 Fn::If [條件, 甲, 乙] 換成被選中的分支 (分支裡面的 Fn::If 也會繼續化簡)；
// 值是 Ref: AWS::NoValue (簡寫或長格式都算) 的 mapping 項目或清單項目整個移除；
// 其他內建函式 (Ref、Fn::Sub 等) 保持原樣。
// Fn::If 的運算元不是剛好 3 個、條件名稱不是純文字，或引用了 conds 裡沒有的條件時回傳錯誤 (訊息包含「Fn::If」或條件名稱)。
// 傳入 nil，或整個節點本身就被移除 (化簡成 AWS::NoValue) 時，回傳 (nil, nil)。
func Resolve(node *yaml.Node, conds map[string]bool) (*yaml.Node, error) {
	return resolveNode(node, conds)
}

// resolveNode 是 Resolve 的遞迴實作；節點被移除 (傳入 nil 或化簡成 AWS::NoValue) 時回傳 (nil, nil)，
// 呼叫的一方看到 nil 就把這個 mapping 項目或清單項目略過。
func resolveNode(node *yaml.Node, conds map[string]bool) (*yaml.Node, error) {
	if node == nil {
		return nil, nil
	}
	if in, isFunction := AsIntrinsic(node); isFunction {
		switch {
		case in.Name == "Fn::If":
			chosen, err := chooseIfBranch(in, conds)
			if err != nil {
				return nil, err
			}
			return resolveNode(chosen, conds)
		case isNoValue(in):
			return nil, nil
		}
	}

	clone := *node
	clone.Content = nil
	if node.Kind == yaml.MappingNode {
		// mapping 的內容是「鍵、值、鍵、值…」交錯排列；值被移除時，連同它的鍵一起略過。
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := resolveNode(node.Content[i+1], conds)
			if err != nil {
				return nil, err
			}
			if value != nil {
				clone.Content = append(clone.Content, deepCopyNode(node.Content[i]), value)
			}
		}
		return &clone, nil
	}
	for _, child := range node.Content {
		resolved, err := resolveNode(child, conds)
		if err != nil {
			return nil, err
		}
		if resolved != nil {
			clone.Content = append(clone.Content, resolved)
		}
	}
	return &clone, nil
}

// chooseIfBranch 依條件結果選出 Fn::If 的分支：條件為 true 選第二項，為 false 選第三項。
// 運算元不是剛好 3 個、條件名稱不是純文字，或條件不在 conds 裡時回傳錯誤。
func chooseIfBranch(in Intrinsic, conds map[string]bool) (*yaml.Node, error) {
	if in.Args == nil || in.Args.Kind != yaml.SequenceNode || len(in.Args.Content) != 3 {
		return nil, fmt.Errorf("Fn::If 需要剛好 3 個運算元 (條件名稱、條件為真時的值、條件為假時的值)")
	}
	name, plain := plainScalar(in.Args.Content[0])
	if !plain || name == "" {
		return nil, fmt.Errorf("Fn::If 的條件名稱必須是純文字 (第 %d 行)", in.Args.Content[0].Line)
	}
	enabled, known := conds[name]
	if !known {
		return nil, fmt.Errorf("Fn::If 引用了未知的條件 %s", name)
	}
	if enabled {
		return in.Args.Content[1], nil
	}
	return in.Args.Content[2], nil
}

// isNoValue 判斷內建函式是不是 Ref: AWS::NoValue (表示「這個屬性或項目不存在」)。
func isNoValue(in Intrinsic) bool {
	return in.Name == "Ref" && in.Args != nil && in.Args.Kind == yaml.ScalarNode && in.Args.Value == "AWS::NoValue"
}

// Lookup 沿著 mapping 的鍵一層一層往下找：path 的每一段是一層的鍵名，回傳最後那個值節點。
// 任何一層找不到、節點不是 mapping (例如清單)，或傳入的 node 是 nil 時回傳 (nil, false)；
// path 是空的時回傳 node 本身。
func Lookup(node *yaml.Node, path ...string) (*yaml.Node, bool) {
	if node == nil {
		return nil, false
	}
	current := node
	for _, key := range path {
		next, found := mappingGet(current, key)
		if !found {
			return nil, false
		}
		current = next
	}
	return current, true
}
