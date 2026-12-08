package contract

import (
	"encoding/json"
	"fmt"
)

// DigValue 沿著 mapping 的鍵一層一層往下找 (對象是 EnvironmentView.Render 化簡後的一般 Go 值，不是 yaml.Node)；
// 任何一層找不到，或不是 mapping 時回傳 (nil, false)。
func DigValue(value any, path ...string) (any, bool) {
	current := value
	for _, key := range path {
		fields, isObject := current.(map[string]any)
		if !isObject {
			return nil, false
		}
		next, found := fields[key]
		if !found {
			return nil, false
		}
		current = next
	}
	return current, true
}

// AsStringList 把字串、字串清單 ([]any 或 []string) 整理成 []string；單一字串當成只有一個項目的清單。
// 值是別種型別，或清單裡有不是字串的項目時回傳 (nil, false)。
func AsStringList(value any) ([]string, bool) {
	switch typed := value.(type) {
	case string:
		return []string{typed}, true
	case []string:
		return typed, true
	case []any:
		items := make([]string, 0, len(typed))
		for _, element := range typed {
			text, isText := element.(string)
			if !isText {
				return nil, false
			}
			items = append(items, text)
		}
		return items, true
	}
	return nil, false
}

// DescribeValue 把任意值轉成縮排的 JSON 文字，只用在失敗訊息。
func DescribeValue(value any) string {
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", value)
	}
	return string(encoded)
}
