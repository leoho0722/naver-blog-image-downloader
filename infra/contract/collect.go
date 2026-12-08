package contract

import "gopkg.in/yaml.v3"

// CollectStrings 回傳節點底下所有純量節點的文字 (含 mapping 的鍵)，不含 YAML 註解；
// 用來掃描模板裡有沒有不該出現的字樣。
func CollectStrings(node *yaml.Node) []string {
	if node == nil {
		return nil
	}
	var texts []string
	if node.Kind == yaml.ScalarNode {
		texts = append(texts, node.Value)
	}
	for _, child := range node.Content {
		texts = append(texts, CollectStrings(child)...)
	}
	return texts
}

// CollectIntrinsicNames 走訪節點底下所有節點，把出現過的內建函式長格式名稱 (例如 Fn::If、Ref) 記進 names。
func CollectIntrinsicNames(node *yaml.Node, names map[string]bool) {
	if node == nil {
		return
	}
	if in, isFunction := AsIntrinsic(node); isFunction {
		names[in.Name] = true
	}
	for _, child := range node.Content {
		CollectIntrinsicNames(child, names)
	}
}

// CollectIfConditionNames 走訪節點底下所有節點，把每個 Fn::If 引用的條件名稱 (第一個運算元) 記進 names。
func CollectIfConditionNames(node *yaml.Node, names map[string]bool) {
	if node == nil {
		return
	}
	if in, isFunction := AsIntrinsic(node); isFunction && in.Name == "Fn::If" {
		if in.Args.Kind == yaml.SequenceNode && len(in.Args.Content) > 0 {
			names[in.Args.Content[0].Value] = true
		}
	}
	for _, child := range node.Content {
		CollectIfConditionNames(child, names)
	}
}
