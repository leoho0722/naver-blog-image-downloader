package contract

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// intrinsicNames 是 CloudFormation 內建函式的長格式名稱清單，也就是 Intrinsic.Name 可能的值。
// 簡寫標籤都是「驚嘆號加上去掉 Fn:: 的名稱」，例如 Fn::If 對應 !If、Ref 對應 !Ref。
var intrinsicNames = []string{
	"Ref",
	"Condition",
	"Fn::If",
	"Fn::Sub",
	"Fn::GetAtt",
	"Fn::ImportValue",
	"Fn::Equals",
	"Fn::And",
	"Fn::Or",
	"Fn::Not",
	"Fn::Join",
	"Fn::Select",
	"Fn::Split",
	"Fn::FindInMap",
	"Fn::Base64",
	"Fn::Cidr",
	"Fn::GetAZs",
}

// shortTagNames 是簡寫標籤對應的長格式名稱，例如 !If 對應 Fn::If；
// 同時也是 LoadTemplate 接受的自訂標籤清單，不在這份清單內的「!」標籤會被拒絕。
var shortTagNames = newShortTagNames()

// newShortTagNames 依 intrinsicNames 建出簡寫標籤到長格式名稱的對照表。
func newShortTagNames() map[string]string {
	names := make(map[string]string, len(intrinsicNames))
	for _, name := range intrinsicNames {
		names["!"+strings.TrimPrefix(name, "Fn::")] = name
	}
	return names
}

// Intrinsic 是 CloudFormation 的一個內建函式呼叫 (Ref、Fn::If、Fn::Sub 等)，
// 不論模板裡寫的是簡寫標籤 (!Ref) 還是長格式 (Ref:、Fn::If:)，都整理成同一個樣子。
type Intrinsic struct {
	// Name 是內建函式的長格式名稱，一律是以下其中之一：
	// Ref、Condition、Fn::If、Fn::Sub、Fn::GetAtt、Fn::ImportValue、Fn::Equals、Fn::And、Fn::Or、Fn::Not、
	// Fn::Join、Fn::Select、Fn::Split、Fn::FindInMap、Fn::Base64、Fn::Cidr、Fn::GetAZs。
	// 簡寫標籤會對應成長格式，例如 !Ref 對應 Ref、!If 對應 Fn::If、!Sub 對應 Fn::Sub。
	Name string
	// Args 是函式的參數節點。簡寫標籤時是「去掉自訂標籤的淺拷貝」(純量標為 !!str、清單標為 !!seq、
	// mapping 標為 !!map，原節點不被修改)，所以對 Args 再呼叫 AsIntrinsic 不會又認成同一個函式；
	// 長格式時就是那個單一鍵的值節點本身 (它自己可以是另一個內建函式，例如 Fn::ImportValue 底下的 !Sub)。
	Args *yaml.Node
}

// AsIntrinsic 判斷節點是不是內建函式呼叫，是的話回傳整理後的 Intrinsic。
// 兩種寫法都認得：簡寫標籤 (看 node.Tag，例如 !Ref、!If)，
// 以及長格式 (只有一個鍵、而且鍵名是上面 Name 清單之一的 mapping)。
// 節點是 nil、鍵不只一個的 mapping、標籤不在已知清單內，或大小寫不符，都回傳 false。
func AsIntrinsic(node *yaml.Node) (Intrinsic, bool) {
	if node == nil {
		return Intrinsic{}, false
	}
	if name, isShortForm := shortTagNames[node.Tag]; isShortForm {
		args := *node
		args.Tag = standardTag(node.Kind)
		args.Style &^= yaml.TaggedStyle
		return Intrinsic{Name: name, Args: &args}, true
	}
	if node.Kind == yaml.MappingNode && len(node.Content) == 2 {
		key := node.Content[0]
		if key.Kind == yaml.ScalarNode && slices.Contains(intrinsicNames, key.Value) {
			return Intrinsic{Name: key.Value, Args: node.Content[1]}, true
		}
	}
	return Intrinsic{}, false
}

// standardTag 回傳某種節點在沒有自訂標籤時的 YAML 標準標籤。
func standardTag(kind yaml.Kind) string {
	switch kind {
	case yaml.ScalarNode:
		return "!!str"
	case yaml.SequenceNode:
		return "!!seq"
	case yaml.MappingNode:
		return "!!map"
	}
	return ""
}

// GetAttParts 把 Fn::GetAtt 的參數拆成「資源邏輯名稱」與「屬性名稱」。
// 支援字串形式 (!GetAtt Fn.Arn，以第一個點號切開，所以 Db.Endpoint.Address 會得到 Db 與 Endpoint.Address)
// 與清單形式 (!GetAtt [Fn, Arn])，兩種寫法得到相同的結果。
// 傳入的不是 Fn::GetAtt、字串沒有點號、清單不是剛好兩個字串項目，或任何一段是空的，都回傳錯誤，
// 錯誤訊息會包含「Fn::GetAtt」。
func GetAttParts(in Intrinsic) (resource, attribute string, err error) {
	if in.Name != "Fn::GetAtt" {
		return "", "", fmt.Errorf("GetAttParts 只能處理 Fn::GetAtt，實際收到 %q", in.Name)
	}
	if in.Args == nil {
		return "", "", fmt.Errorf("Fn::GetAtt 沒有參數")
	}

	switch in.Args.Kind {
	case yaml.ScalarNode:
		text, plain := plainScalar(in.Args)
		if !plain {
			return "", "", fmt.Errorf("Fn::GetAtt 的字串寫法必須是純文字 (第 %d 行)", in.Args.Line)
		}
		var hasDot bool
		resource, attribute, hasDot = strings.Cut(text, ".")
		if !hasDot {
			return "", "", fmt.Errorf("Fn::GetAtt 的字串寫法必須是「資源.屬性」，%q 沒有點號", text)
		}
	case yaml.SequenceNode:
		if len(in.Args.Content) != 2 {
			return "", "", fmt.Errorf("Fn::GetAtt 的清單寫法必須剛好有 [資源, 屬性] 兩個項目，實際有 %d 個", len(in.Args.Content))
		}
		var resourceIsPlain, attributeIsPlain bool
		resource, resourceIsPlain = plainScalar(in.Args.Content[0])
		attribute, attributeIsPlain = plainScalar(in.Args.Content[1])
		if !resourceIsPlain || !attributeIsPlain {
			return "", "", fmt.Errorf("Fn::GetAtt 的清單項目必須都是純文字 (第 %d 行)", in.Args.Line)
		}
	default:
		return "", "", fmt.Errorf("Fn::GetAtt 的參數必須是字串或清單 (第 %d 行)", in.Args.Line)
	}

	if resource == "" || attribute == "" {
		return "", "", fmt.Errorf("Fn::GetAtt 的資源名稱與屬性名稱都不能是空的 (資源 %q，屬性 %q)", resource, attribute)
	}
	return resource, attribute, nil
}
