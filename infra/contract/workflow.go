package contract

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Workflow 是載入後的一份 GitHub Actions workflow 檔案。
type Workflow struct {
	// Path 是載入時傳入的檔案路徑，只用在錯誤訊息與測試失敗訊息。
	Path string
	// Document 是整份 workflow 最上層的 mapping 節點 (不含 YAML 外層的 document 節點)。
	Document *yaml.Node
}

// LoadWorkflow 讀取並解析一份 workflow 檔案。
// 檔案讀不到、最上層不是 mapping (含空檔案)、任何層級的 mapping 有重複的鍵，
// 或使用 YAML 的 anchor、alias、合併鍵 (<<) 時回傳錯誤，
// 錯誤訊息會指出檔案路徑，重複鍵的情況也會指出鍵名。
func LoadWorkflow(path string) (*Workflow, error) {
	root, err := readMappingDocument(path, false)
	if err != nil {
		return nil, err
	}
	return &Workflow{Path: path, Document: root}, nil
}

// JobNames 回傳 jobs 底下所有 job 的名稱，順序和檔案裡寫的順序相同 (不排序)。
// 沒有 jobs，或 jobs 不是 mapping 時回傳錯誤，錯誤訊息包含「jobs」。
func (wf *Workflow) JobNames() ([]string, error) {
	jobs, found := mappingGet(wf.Document, "jobs")
	if !found {
		return nil, fmt.Errorf("workflow %s 沒有 jobs", wf.Path)
	}
	if jobs.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("workflow %s 的 jobs 必須是 mapping (第 %d 行)", wf.Path, jobs.Line)
	}
	names := make([]string, 0, len(jobs.Content)/2)
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		names = append(names, jobs.Content[i].Value)
	}
	return names, nil
}

// Job 回傳指定名稱的 job 節點 (jobs 底下那個名稱對應的值)；找不到時回傳 (nil, false)。
func (wf *Workflow) Job(name string) (*yaml.Node, bool) {
	jobs, found := mappingGet(wf.Document, "jobs")
	if !found {
		return nil, false
	}
	return mappingGet(jobs, name)
}

// Triggers 回傳頂層 on 鍵底下的觸發設定節點；沒有 on 鍵時回傳 (nil, false)。
// 不論 on 的值是字串 (on: push)、清單還是 mapping 都原樣回傳。
func (wf *Workflow) Triggers() (*yaml.Node, bool) {
	return mappingGet(wf.Document, "on")
}
