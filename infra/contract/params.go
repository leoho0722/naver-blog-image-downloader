package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// LoadParameterFile 讀取 CloudFormation 參數檔，回傳「參數名稱 -> 參數值」。
// 格式是 aws cloudformation deploy --parameter-overrides file://… 支援的「CloudFormation like format」：
// [{"ParameterKey": "K", "ParameterValue": "V"}]，空清單 [] 是合法的 (回傳空的 map)，值可以是空字串。
//
// 以下情況都回傳錯誤，不會默默忽略：
//   - 檔案讀不到，或不是合法的 JSON。
//   - 最上層不是清單、清單項目不是物件 (例如 {"Parameters": {...}} 這種形狀，錯誤訊息會提到 ParameterKey)。
//   - 項目含有未知欄位，例如 UsePreviousValue、ResolvedValue (錯誤訊息會指出欄位名稱)。
//   - ParameterKey 是空的，或缺少 ParameterKey、ParameterValue，或 ParameterValue 不是字串。
//   - 同一個 ParameterKey 出現兩次 (錯誤訊息會指出鍵名)。
func LoadParameterFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("讀取參數檔 %s 失敗：%w", path, err)
	}

	// 用逐個 token 的方式讀取，而不是整份解析成 Go 結構：
	// 標準的解析會不分大小寫比對欄位名稱，也會默默採用重複欄位的最後一個，這裡兩者都要擋下來。
	decoder := json.NewDecoder(bytes.NewReader(data))
	opening, err := decoder.Token()
	if err != nil {
		return nil, fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
	}
	if delim, isDelim := opening.(json.Delim); !isDelim || delim != '[' {
		return nil, parameterShapeError(path)
	}

	params := make(map[string]string)
	for index := 1; decoder.More(); index++ {
		key, value, err := readParameterEntry(decoder, path, index)
		if err != nil {
			return nil, err
		}
		if _, exists := params[key]; exists {
			return nil, fmt.Errorf("參數檔 %s 的 ParameterKey %q 重複出現 (第 %d 個項目)", path, key, index)
		}
		params[key] = value
	}

	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("參數檔 %s 在清單結束之後還有多餘的內容", path)
	}
	return params, nil
}

// parameterShapeError 建出「參數檔的整體形狀不對」的錯誤，訊息會寫出正確的格式。
func parameterShapeError(path string) error {
	return fmt.Errorf(`參數檔 %s 的格式不對：必須是 [{"ParameterKey": "名稱", "ParameterValue": "值"}] 這種清單，清單的每個項目都是含 ParameterKey 與 ParameterValue 的物件`, path)
}

// readParameterEntry 從 decoder 讀出清單裡的一個項目 (index 是它的順序，從 1 開始)，回傳參數名稱與參數值。
// 項目必須是只有 ParameterKey 與 ParameterValue 兩個欄位的物件，兩者都必須是字串，ParameterKey 不能是空的，
// 欄位名稱區分大小寫，同一個欄位不能出現兩次；不符合時回傳錯誤。
func readParameterEntry(decoder *json.Decoder, path string, index int) (string, string, error) {
	opening, err := decoder.Token()
	if err != nil {
		return "", "", fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
	}
	if delim, isDelim := opening.(json.Delim); !isDelim || delim != '{' {
		return "", "", parameterShapeError(path)
	}

	var key, value string
	var hasKey, hasValue bool
	for decoder.More() {
		nameToken, err := decoder.Token()
		if err != nil {
			return "", "", fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
		}
		name, isString := nameToken.(string)
		if !isString {
			return "", "", parameterShapeError(path)
		}
		valueToken, err := decoder.Token()
		if err != nil {
			return "", "", fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
		}

		text, valueIsString := valueToken.(string)
		switch name {
		case "ParameterKey":
			if hasKey {
				return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目的 ParameterKey 欄位出現了兩次", path, index)
			}
			if !valueIsString {
				return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目的 ParameterKey 必須是字串", path, index)
			}
			key, hasKey = text, true
		case "ParameterValue":
			if hasValue {
				return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目的 ParameterValue 欄位出現了兩次", path, index)
			}
			if !valueIsString {
				return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目的 ParameterValue 必須是字串", path, index)
			}
			value, hasValue = text, true
		default:
			return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目含有未知的欄位 %s，只接受 ParameterKey 與 ParameterValue", path, index, name)
		}
	}
	if _, err := decoder.Token(); err != nil {
		return "", "", fmt.Errorf("參數檔 %s 不是合法的 JSON：%w", path, err)
	}

	if !hasKey || key == "" {
		return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目缺少 ParameterKey，或 ParameterKey 是空的", path, index)
	}
	if !hasValue {
		return "", "", fmt.Errorf("參數檔 %s 第 %d 個項目 (ParameterKey 是 %s) 缺少 ParameterValue", path, index, key)
	}
	return key, value, nil
}
