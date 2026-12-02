package contract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// mergeKeyTag 是 yaml.v3 替「<<」這個合併鍵標上的標準標籤。
const mergeKeyTag = "!!merge"

// nullTag 是 yaml.v3 替空值 (null、~、鍵後面沒有內容) 標上的標準標籤。
const nullTag = "!!null"

// readMappingDocument 讀取一份 YAML 檔案，回傳最上層的 mapping 節點 (不含 document 外層)。
//
// 這是模板與 workflow 共用的載入流程，設定錯誤一律大聲失敗：
// 檔案讀不到、語法錯誤、空檔案、含有不只一份 YAML 文件、最上層不是 mapping、
// 任何層級的 mapping 有重複的鍵或不是文字的鍵、使用 anchor／alias／合併鍵 (<<)。
// checkTags 為 true 時，還會拒絕不在已知清單內的「!」開頭自訂標籤 (「!!」開頭的 YAML 標準標籤不受限制)。
// 錯誤訊息都會指出檔案路徑與行號。
func readMappingDocument(path string, checkTags bool) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("讀取檔案 %s 失敗：%w", path, err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("檔案 %s 是空的，沒有任何內容", path)
		}
		return nil, fmt.Errorf("解析檔案 %s 的 YAML 失敗：%w", path, err)
	}
	// 再讀一次確認檔案裡只有一份 YAML 文件；多出來的文件如果被默默略過，檢查就會漏掉它們。
	var extra yaml.Node
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return nil, fmt.Errorf("檔案 %s 含有不只一份 YAML 文件 (以 --- 分隔)，只接受一份", path)
		}
		return nil, fmt.Errorf("解析檔案 %s 的 YAML 失敗：%w", path, err)
	}

	if document.Kind != yaml.DocumentNode || len(document.Content) != 1 {
		return nil, fmt.Errorf("檔案 %s 解析後的結構不是單一份 YAML 文件", path)
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("檔案 %s 的最上層必須是 mapping (鍵值對)，實際是別種寫法 (第 %d 行)", path, root.Line)
	}
	if err := validateNode(path, root, checkTags); err != nil {
		return nil, err
	}
	return root, nil
}

// validateNode 遞迴檢查節點與它底下所有節點，遇到第一個問題就回傳錯誤。
// 檢查項目：alias、anchor、未知的自訂標籤 (只在 checkTags 為 true 時)、mapping 的鍵 (重複、不是文字、合併鍵)。
func validateNode(path string, node *yaml.Node, checkTags bool) error {
	if node.Kind == yaml.AliasNode {
		return fmt.Errorf("檔案 %s 第 %d 行使用了 YAML alias *%s：不支援 anchor 與 alias，請把內容直接寫出來", path, node.Line, node.Value)
	}
	if node.Anchor != "" {
		return fmt.Errorf("檔案 %s 第 %d 行定義了 YAML anchor &%s：不支援 anchor 與 alias，請把內容直接寫出來", path, node.Line, node.Anchor)
	}
	if checkTags && isCustomTag(node.Tag) {
		if _, known := shortTagNames[node.Tag]; !known {
			return fmt.Errorf("檔案 %s 第 %d 行出現未知的標籤 %s：只接受 CloudFormation 的簡寫標籤 (例如 !Ref、!Sub、!If)，標籤區分大小寫", path, node.Line, node.Tag)
		}
	}
	if node.Kind == yaml.MappingNode {
		if err := validateMappingKeys(path, node); err != nil {
			return err
		}
	}
	for _, child := range node.Content {
		if err := validateNode(path, child, checkTags); err != nil {
			return err
		}
	}
	return nil
}

// validateMappingKeys 檢查一個 mapping 的所有鍵：鍵必須是單純的文字、不能是合併鍵 (<<)、不能重複。
// 鍵重複時，YAML 規範沒有規定誰蓋掉誰，各工具的做法不同，所以一律視為錯誤。
func validateMappingKeys(path string, node *yaml.Node) error {
	firstLine := make(map[string]int, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i]
		if key.Kind != yaml.ScalarNode {
			return fmt.Errorf("檔案 %s 第 %d 行的鍵不是單純的文字，不支援這種寫法", path, key.Line)
		}
		if key.Tag == mergeKeyTag {
			return fmt.Errorf("檔案 %s 第 %d 行使用了 YAML 合併鍵 <<：不支援合併鍵，請把內容直接寫出來", path, key.Line)
		}
		if line, seen := firstLine[key.Value]; seen {
			return fmt.Errorf("檔案 %s 第 %d 行的鍵 %s 重複出現 (第一次出現在第 %d 行)：重複的鍵會被悄悄蓋掉其中一個，請合併或刪除", path, key.Line, key.Value, line)
		}
		firstLine[key.Value] = key.Line
	}
	return nil
}

// isCustomTag 判斷標籤是不是「!」開頭的自訂標籤 (「!!」開頭的 YAML 標準標籤不算)。
func isCustomTag(tag string) bool {
	return strings.HasPrefix(tag, "!") && !strings.HasPrefix(tag, "!!")
}

// mappingGet 在 mapping 節點裡找出指定鍵對應的值節點；節點是 nil、不是 mapping 或找不到鍵時回傳 (nil, false)。
// 載入時已確認鍵不重複，所以第一個符合的就是唯一的那個。
func mappingGet(node *yaml.Node, key string) (*yaml.Node, bool) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if candidate := node.Content[i]; candidate.Kind == yaml.ScalarNode && candidate.Value == key {
			return node.Content[i+1], true
		}
	}
	return nil, false
}

// plainScalar 取出「純文字」節點的內容：節點是純量，而且沒有 !Ref、!If 這類自訂標籤。
// 節點是 nil、清單、mapping，或帶有自訂標籤時回傳 ("", false)。
func plainScalar(node *yaml.Node) (string, bool) {
	if node == nil || node.Kind != yaml.ScalarNode || isCustomTag(node.Tag) {
		return "", false
	}
	return node.Value, true
}

// isNull 判斷節點是不是空值 (null、~，或鍵後面沒有內容)。
func isNull(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == nullTag
}

// deepCopyNode 回傳節點的深拷貝，修改拷貝不會影響原節點。
func deepCopyNode(node *yaml.Node) *yaml.Node {
	if node == nil {
		return nil
	}
	clone := *node
	clone.Content = nil
	for _, child := range node.Content {
		clone.Content = append(clone.Content, deepCopyNode(child))
	}
	return &clone
}

// sortedNames 回傳 map 全部的鍵並排序，讓走訪順序固定，錯誤訊息才不會因 map 的隨機順序而不一樣。
func sortedNames[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
