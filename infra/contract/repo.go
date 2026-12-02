package contract

import (
	"fmt"
	"os"
	"path/filepath"
)

// RepoRoot 從目前的工作目錄往上一層一層找，直到某一層同時有 infra 與 .github 兩個資料夾，
// 回傳那一層的路徑 (repo 根目錄)；一路找到檔案系統最上層都沒找到時回傳錯誤。
// 測試執行時工作目錄是各測試套件所在的資料夾，所以不論在哪個子套件都能找到同一個根目錄。
func RepoRoot() (string, error) {
	start, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("取得目前的工作目錄失敗：%w", err)
	}
	dir := start
	for {
		if isDirectory(filepath.Join(dir, "infra")) && isDirectory(filepath.Join(dir, ".github")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("從 %s 往上找不到同時有 infra 與 .github 資料夾的 repo 根目錄", start)
		}
		dir = parent
	}
}

// RepoPath 回傳 repo 根目錄底下的路徑，parts 會依序接在根目錄後面 (可以直接傳入含斜線的相對路徑，
// 例如 ".github/workflows")；沒有給 parts 時回傳根目錄本身。找不到 repo 根目錄時回傳錯誤。
func RepoPath(parts ...string) (string, error) {
	root, err := RepoRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{root}, parts...)...), nil
}

// isDirectory 判斷路徑是否存在而且是資料夾。
func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
