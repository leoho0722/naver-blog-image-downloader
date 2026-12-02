package contract

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// minLogicalOperands 是 Fn::And 與 Fn::Or 最少要有的運算元個數。
const minLogicalOperands = 2

// maxLogicalOperands 是 Fn::And 與 Fn::Or 最多可以有的運算元個數。
const maxLogicalOperands = 10

// EvaluateConditions 依參數值求出模板 Conditions 區段裡每個條件的結果 (true 或 false)，回傳的 map 含全部條件。
//
// 參數值取自 params，沒給的參數用模板的 Default；只有條件運算式實際讀到某個參數、
// 而它既沒給值也沒有 Default 時才算缺值。支援 Fn::Equals、Fn::And、Fn::Or (2 到 10 個運算元)、
// Fn::Not (1 個運算元) 與 Condition；Fn::Equals 的運算元只能是字串常值、參數的 Ref 或 Fn::FindInMap，
// 比較時一律用字串，所以 YAML 的 true 與字串 "true" 相等。
//
// 以下情況都回傳錯誤 (錯誤訊息會指出出問題的參數、條件或函式名稱)，不會默默忽略：
//   - params 含有模板沒宣告的參數。
//   - params 或 Default 的值不在該參數的 AllowedValues 內 (區分大小寫)。
//   - 條件需要的參數沒給值也沒有 Default。
//   - 條件引用不存在的條件，或條件之間循環參照 (錯誤訊息列出循環路徑上的條件名稱)。
//   - Fn::Equals 的運算元不是上述三種，或各函式的運算元個數不符。
//   - Ref 指到 AWS:: 開頭的虛擬參數、未宣告的參數，或資源。
//   - 條件的運算式不是上述支援的函式。
func (tpl *Template) EvaluateConditions(params map[string]string) (map[string]bool, error) {
	for _, name := range sortedNames(params) {
		parameter, declared := tpl.Parameters[name]
		if !declared {
			return nil, fmt.Errorf("參數 %s 沒有在模板 %s 宣告，不能傳入這個參數", name, tpl.Path)
		}
		if err := checkAllowedValue(parameter, params[name]); err != nil {
			return nil, err
		}
	}

	evaluator := &conditionEvaluator{
		tpl:     tpl,
		params:  params,
		results: make(map[string]bool, len(tpl.Conditions)),
	}
	for _, name := range sortedNames(tpl.Conditions) {
		if _, err := evaluator.evaluate(name); err != nil {
			return nil, err
		}
	}
	return evaluator.results, nil
}

// checkAllowedValue 確認參數值在該參數的 AllowedValues 內 (區分大小寫)；參數沒有限定值時一律通過。
func checkAllowedValue(parameter Parameter, value string) error {
	if len(parameter.AllowedValues) > 0 && !slices.Contains(parameter.AllowedValues, value) {
		return fmt.Errorf("參數 %s 的值 %q 不在 AllowedValues %q 內", parameter.Name, value, parameter.AllowedValues)
	}
	return nil
}

// conditionEvaluator 是求值條件時的工作狀態。
type conditionEvaluator struct {
	// tpl 是正在求值的模板。
	tpl *Template
	// params 是呼叫者傳入的參數值。
	params map[string]string
	// results 是已經求完的條件結果，同時當作快取，每個條件只求值一次。
	results map[string]bool
	// inProgress 是目前正在求值的條件名稱 (依進入的順序排列)，用來偵測循環參照並列出循環的路徑。
	inProgress []string
}

// evaluate 求出一個具名條件的結果；已求過的直接用快取，正在求值中又被引用代表循環參照。
func (e *conditionEvaluator) evaluate(name string) (bool, error) {
	if result, done := e.results[name]; done {
		return result, nil
	}
	if start := slices.Index(e.inProgress, name); start >= 0 {
		cycle := append(slices.Clone(e.inProgress[start:]), name)
		return false, fmt.Errorf("條件循環參照：%s", strings.Join(cycle, " -> "))
	}
	node, exists := e.tpl.Conditions[name]
	if !exists {
		return false, fmt.Errorf("條件 %s 不存在", name)
	}

	e.inProgress = append(e.inProgress, name)
	result, err := e.expression(name, node)
	e.inProgress = e.inProgress[:len(e.inProgress)-1]
	if err != nil {
		return false, err
	}
	e.results[name] = result
	return result, nil
}

// expression 求出一個條件運算式 (Fn::Equals、Fn::And、Fn::Or、Fn::Not 或 Condition) 的結果。
// owner 是這個運算式所屬的條件名稱，只用在錯誤訊息。Fn::And 與 Fn::Or 會求出每個運算元，
// 不會因為前面的結果已經確定就跳過後面的，這樣後面運算元的錯誤也不會被漏掉。
func (e *conditionEvaluator) expression(owner string, node *yaml.Node) (bool, error) {
	in, isFunction := AsIntrinsic(node)
	if !isFunction {
		return false, fmt.Errorf("條件 %s 的運算式 (第 %d 行) 必須是 Fn::Equals、Fn::And、Fn::Or、Fn::Not 或 Condition", owner, node.Line)
	}

	switch in.Name {
	case "Fn::Equals":
		operands, err := operandList(owner, in, 2, 2)
		if err != nil {
			return false, err
		}
		left, err := e.operand(owner, in.Name, operands[0])
		if err != nil {
			return false, err
		}
		right, err := e.operand(owner, in.Name, operands[1])
		if err != nil {
			return false, err
		}
		return left == right, nil
	case "Fn::And", "Fn::Or":
		operands, err := operandList(owner, in, minLogicalOperands, maxLogicalOperands)
		if err != nil {
			return false, err
		}
		values := make([]bool, 0, len(operands))
		for _, operand := range operands {
			value, err := e.expression(owner, operand)
			if err != nil {
				return false, err
			}
			values = append(values, value)
		}
		if in.Name == "Fn::And" {
			return !slices.Contains(values, false), nil
		}
		return slices.Contains(values, true), nil
	case "Fn::Not":
		operands, err := operandList(owner, in, 1, 1)
		if err != nil {
			return false, err
		}
		value, err := e.expression(owner, operands[0])
		if err != nil {
			return false, err
		}
		return !value, nil
	case "Condition":
		target, plain := plainScalar(in.Args)
		if !plain || target == "" {
			return false, fmt.Errorf("條件 %s 的 Condition 必須指向一個條件名稱 (第 %d 行)", owner, node.Line)
		}
		if _, exists := e.tpl.Conditions[target]; !exists {
			return false, fmt.Errorf("條件 %s 引用了不存在的條件 %s", owner, target)
		}
		return e.evaluate(target)
	}
	return false, fmt.Errorf("條件 %s 使用了不支援的函式 %s，條件只支援 Fn::Equals、Fn::And、Fn::Or、Fn::Not 與 Condition", owner, in.Name)
}

// operandList 取出內建函式的運算元清單，並確認運算元個數在 minCount 到 maxCount 之間；
// 運算元不是清單，或個數不對時回傳錯誤 (訊息包含函式名稱)。
func operandList(owner string, in Intrinsic, minCount, maxCount int) ([]*yaml.Node, error) {
	if in.Args == nil || in.Args.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("條件 %s 的 %s 的運算元必須寫成清單", owner, in.Name)
	}
	count := len(in.Args.Content)
	if count >= minCount && count <= maxCount {
		return in.Args.Content, nil
	}
	if minCount == maxCount {
		return nil, fmt.Errorf("條件 %s 的 %s 需要剛好 %d 個運算元，實際有 %d 個", owner, in.Name, minCount, count)
	}
	return nil, fmt.Errorf("條件 %s 的 %s 需要 %d 到 %d 個運算元，實際有 %d 個", owner, in.Name, minCount, maxCount, count)
}

// operand 求出一個「值運算元」的字串值：只能是字串常值、參數的 Ref，或 Fn::FindInMap。
// function 是使用這個運算元的函式名稱 (Fn::Equals 或 Fn::FindInMap)，只用在錯誤訊息。
// YAML 的 true、數字等常值一律用它在檔案裡寫的文字比較，所以 true 與字串 "true" 相等。
func (e *conditionEvaluator) operand(owner, function string, node *yaml.Node) (string, error) {
	if in, isFunction := AsIntrinsic(node); isFunction {
		switch in.Name {
		case "Ref":
			return e.refOperand(owner, in)
		case "Fn::FindInMap":
			return e.findInMapOperand(owner, in)
		}
		return "", fmt.Errorf("條件 %s 的 %s 運算元不支援 %s，只能是字串常值、參數的 Ref 或 Fn::FindInMap", owner, function, in.Name)
	}
	if node.Kind == yaml.ScalarNode && !isNull(node) {
		return node.Value, nil
	}
	return "", fmt.Errorf("條件 %s 的 %s 運算元 (第 %d 行) 必須是字串常值、參數的 Ref 或 Fn::FindInMap", owner, function, node.Line)
}

// refOperand 求出 Ref 運算元的值：Ref 必須指向模板宣告的參數 (AWS:: 開頭的虛擬參數與資源都不行)，
// 值取自呼叫者傳入的參數，沒給時用 Default。
func (e *conditionEvaluator) refOperand(owner string, in Intrinsic) (string, error) {
	target, plain := plainScalar(in.Args)
	if !plain || target == "" {
		return "", fmt.Errorf("條件 %s 的 Ref 必須指向一個名稱 (第 %d 行)", owner, in.Args.Line)
	}
	if strings.HasPrefix(target, "AWS::") {
		return "", fmt.Errorf("條件 %s 的 Ref 指到虛擬參數 %s，條件只能讀取模板自己宣告的參數", owner, target)
	}
	if _, declared := e.tpl.Parameters[target]; !declared {
		if _, isResource := e.tpl.Resources[target]; isResource {
			return "", fmt.Errorf("條件 %s 的 Ref 指到資源 %s，條件只能引用參數", owner, target)
		}
		return "", fmt.Errorf("條件 %s 的 Ref 指到未宣告的參數 %s", owner, target)
	}
	return e.parameterValue(owner, target)
}

// parameterValue 取得參數的值：呼叫者有給就用給的，沒給就用 Default；兩者都沒有時回傳錯誤。
// 取得的值也必須在 AllowedValues 內 (Default 寫錯也會被抓到)。
func (e *conditionEvaluator) parameterValue(owner, name string) (string, error) {
	parameter := e.tpl.Parameters[name]
	value, given := e.params[name]
	if !given {
		if parameter.Default == nil {
			return "", fmt.Errorf("條件 %s 需要參數 %s 的值，但沒有給值，模板也沒有為它設定 Default", owner, name)
		}
		value = *parameter.Default
	}
	if err := checkAllowedValue(parameter, value); err != nil {
		return "", err
	}
	return value, nil
}

// findInMapOperand 求出 Fn::FindInMap 運算元的值：對照表名稱必須是字串常值，
// 兩個鍵可以是字串常值、參數的 Ref，或另一個 Fn::FindInMap；查到的值必須是純文字。
func (e *conditionEvaluator) findInMapOperand(owner string, in Intrinsic) (string, error) {
	operands, err := operandList(owner, in, 3, 3)
	if err != nil {
		return "", err
	}
	mapName, plain := plainScalar(operands[0])
	if !plain {
		return "", fmt.Errorf("條件 %s 的 Fn::FindInMap 的對照表名稱必須是字串常值 (第 %d 行)", owner, operands[0].Line)
	}
	topKey, err := e.operand(owner, in.Name, operands[1])
	if err != nil {
		return "", err
	}
	secondKey, err := e.operand(owner, in.Name, operands[2])
	if err != nil {
		return "", err
	}

	found, err := e.tpl.FindInMap(mapName, topKey, secondKey)
	if err != nil {
		return "", fmt.Errorf("條件 %s 的 Fn::FindInMap 查不到值：%w", owner, err)
	}
	value, plainValue := plainScalar(found)
	if !plainValue {
		return "", fmt.Errorf("條件 %s 的 Fn::FindInMap 查到的值 (第 %d 行) 必須是純文字", owner, found.Line)
	}
	return value, nil
}
