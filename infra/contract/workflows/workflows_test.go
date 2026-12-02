package workflows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// TestEveryRepositoryWorkflowLoads 確認 .github/workflows 底下每一個 .yml／.yaml 檔都能被 LoadWorkflow 載入
// (語法正確、沒有重複的鍵)，而且都有 on 觸發設定與至少一個 job。
// 這是最基本的結構檢查；各 workflow 的細部斷言 (觸發條件、權限、步驟內容等) 在同一個套件裡各自的測試檔。
func TestEveryRepositoryWorkflowLoads(t *testing.T) {
	dir, err := contract.RepoPath(WorkflowsDir)
	if err != nil {
		t.Fatalf("找不到 workflow 資料夾 %s：%v", WorkflowsDir, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("讀取資料夾 %s 失敗：%v", dir, err)
	}

	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		extension := strings.ToLower(filepath.Ext(entry.Name()))
		if extension == ".yml" || extension == ".yaml" {
			files = append(files, entry.Name())
		}
	}
	if len(files) == 0 {
		t.Fatalf("資料夾 %s 底下沒有任何 .yml 或 .yaml 檔，檢查沒有意義", dir)
	}

	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			workflow, err := contract.LoadWorkflow(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("載入 %s 失敗：%v", name, err)
			}
			if _, ok := workflow.Triggers(); !ok {
				t.Errorf("%s 沒有 on 觸發設定", name)
			}
			jobs, err := workflow.JobNames()
			if err != nil {
				t.Fatalf("%s 取得 job 清單失敗：%v", name, err)
			}
			if len(jobs) == 0 {
				t.Errorf("%s 至少要有一個 job", name)
			}
		})
	}
}
