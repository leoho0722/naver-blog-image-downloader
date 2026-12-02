package contract

import (
	"os"
	"path/filepath"
	"testing"
)

// samePath 判斷兩個路徑是否指向同一個資料夾；比較前會先解開符號連結，
// 避免 macOS 的 /var 與 /private/var 這種「同一處、不同寫法」被當成不同路徑。
func samePath(t *testing.T, got, want string) bool {
	t.Helper()
	gotResolved, err := filepath.EvalSymlinks(got)
	if err != nil {
		t.Fatalf("解開路徑 %q 的符號連結失敗：%v", got, err)
	}
	wantResolved, err := filepath.EvalSymlinks(want)
	if err != nil {
		t.Fatalf("解開路徑 %q 的符號連結失敗：%v", want, err)
	}
	return gotResolved == wantResolved
}

// TestRepoRoot 確認 RepoRoot 從目前資料夾往上找，找到同時有 infra 與 .github 的那一層；
// 只有其中一個資料夾，或根本找不到時要回傳錯誤，而不是回傳目前資料夾。
func TestRepoRoot(t *testing.T) {
	t.Run("在 repo 內找得到根目錄", func(t *testing.T) {
		root, err := RepoRoot()
		if err != nil {
			t.Fatalf("在 repo 內呼叫 RepoRoot 不該失敗：%v", err)
		}
		for _, name := range []string{"infra", ".github"} {
			info, err := os.Stat(filepath.Join(root, name))
			if err != nil || !info.IsDir() {
				t.Errorf("根目錄 %s 底下應該有 %s 資料夾", root, name)
			}
		}
		// 測試執行時的目錄是 <根目錄>/infra/contract，所以這個模組的 go.mod 一定在這裡。
		if _, err := os.Stat(filepath.Join(root, "infra", "contract", "go.mod")); err != nil {
			t.Errorf("根目錄 %s 底下應該找得到 infra/contract/go.mod：%v", root, err)
		}
	})

	t.Run("從深層子資料夾往上找", func(t *testing.T) {
		root := t.TempDir()
		for _, name := range []string{"infra", ".github", filepath.Join("a", "b")} {
			if err := os.MkdirAll(filepath.Join(root, name), 0o755); err != nil {
				t.Fatalf("建立資料夾 %s 失敗：%v", name, err)
			}
		}
		t.Chdir(filepath.Join(root, "a", "b"))

		got, err := RepoRoot()
		if err != nil {
			t.Fatalf("RepoRoot 不該失敗：%v", err)
		}
		if !samePath(t, got, root) {
			t.Errorf("RepoRoot 應回傳 %q，實際回傳 %q", root, got)
		}
	})

	t.Run("只有 infra 沒有 .github 時不算根目錄", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "infra"), 0o755); err != nil {
			t.Fatalf("建立資料夾失敗：%v", err)
		}
		t.Chdir(dir)

		_, err := RepoRoot()
		requireErrorContains(t, err, ".github")
	})
}

// repoPathCase 是 TestRepoPath 的一組輸入與預期。
type repoPathCase struct {
	// name 是子測試名稱。
	name string
	// parts 是傳給 RepoPath 的路徑片段。
	parts []string
	// want 是預期回傳的完整路徑。
	want string
}

// TestRepoPath 確認 RepoPath 回傳 repo 根目錄底下的路徑，不論傳入多段還是含斜線的一段。
func TestRepoPath(t *testing.T) {
	root, err := RepoRoot()
	if err != nil {
		t.Fatalf("在 repo 內呼叫 RepoRoot 不該失敗：%v", err)
	}

	cases := []repoPathCase{
		{"多段路徑", []string{"infra", "contract", "go.mod"}, filepath.Join(root, "infra", "contract", "go.mod")},
		{"含斜線的一段", []string{".github/workflows"}, filepath.Join(root, ".github", "workflows")},
		{"沒有給路徑時回傳根目錄", nil, root},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := RepoPath(tc.parts...)
			if err != nil {
				t.Fatalf("RepoPath 不該失敗：%v", err)
			}
			if got != tc.want {
				t.Errorf("RepoPath(%q) 應回傳 %q，實際回傳 %q", tc.parts, tc.want, got)
			}
		})
	}
}
