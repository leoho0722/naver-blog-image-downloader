//go:build unix

package workflows

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 這個檔案真的執行 deploy-web.yml 上傳網站的步驟 (Upload website to S3) 的 run 腳本，確認上傳順序、快取設定，以及失敗時不更換 index.html。
// aws 以假的取代，不連 AWS；做法和 stack_exists_behavior_test.go 相同。

const (
	// webUploadBucket 是假的網站 bucket 名稱。
	webUploadBucket = "prod-web-hosting-sitebucket-example"
	// fakeWebBucketEnv 是假的 aws 查詢 stack 輸出時印出的 bucket 名稱所用的環境變數。
	fakeWebBucketEnv = "FAKE_WEB_BUCKET"
	// fakeWebFailTargetEnv 是假的 aws 要讓哪一個上傳目的地失敗的環境變數；空字串代表全部成功。
	fakeWebFailTargetEnv = "FAKE_WEB_FAIL_TARGET"
	// fakeAWSWebUploadScript 是假的 aws 指令：查詢網站 stack 時印出 bucket 名稱；
	// 上傳 (s3 cp) 時把全部引數記成一行 (以直線分隔)，目的地是指定要失敗的那一個時以結束碼 1 結束；其他指令記錄後以結束碼 97 結束。
	fakeAWSWebUploadScript = `#!/bin/sh
if [ "$1 $2 $3 $4" = "cloudformation describe-stacks --stack-name prod-web-hosting" ]; then
  echo "$` + fakeWebBucketEnv + `"
  exit 0
fi
(IFS='|'; echo "$*") >> "$` + fakeAWSCallLogEnv + `"
if [ "$1 $2" != "s3 cp" ]; then
  exit 97
fi
if [ "$4" = "$` + fakeWebFailTargetEnv + `" ]; then
  exit 1
fi
`
)

// webUploadRun 是執行一次上傳步驟的結果。
type webUploadRun struct {
	// output 是腳本的結束碼與輸出。
	output commandOutput
	// calls 是假的 aws 依序收到的上傳指令，每次呼叫是它的引數清單。
	calls [][]string
}

// runWebUpload 在全新的暫存目錄裡，以假的 aws 執行上傳網站的步驟。
// bucket 是 stack 輸出的 bucket 名稱，failTarget 是要失敗的上傳目的地，files 是下載下來的網站檔案。
func runWebUpload(t *testing.T, bucket, failTarget string, files []string) webUploadRun {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("找不到 bash，無法執行 workflow 步驟的腳本，略過這個行為測試：%v", err)
	}
	_, steps := deployWebLoadSteps(t)
	step := mustStepByName(t, steps[deployWebPublishJob], deployWebPublishJob, deployWebUploadStepName)
	if len(step.Env) != 0 || strings.Contains(step.Run, "${{") {
		t.Fatalf("步驟 %q 不能有 env (%v) 或在腳本裡展開運算式：測試給的環境會和實際執行的不同", step.Name, step.Env)
	}

	root := t.TempDir()
	home, bin, temp := filepath.Join(root, "home"), filepath.Join(root, "bin"), filepath.Join(root, "temp")
	for _, name := range files {
		path := filepath.Join(temp, "website", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("建立 %s 的資料夾失敗：%v", path, err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatalf("寫出網站檔案失敗：%v", err)
		}
	}
	for _, dir := range []string{home, bin, temp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("建立 %s 失敗：%v", dir, err)
		}
	}
	scriptPath, logPath := filepath.Join(root, "step.sh"), filepath.Join(root, "aws-calls.log")
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fakeAWSWebUploadScript), 0o755); err != nil {
		t.Fatalf("寫出假的 aws 失敗：%v", err)
	}
	if err := os.WriteFile(scriptPath, []byte(step.Run), 0o600); err != nil {
		t.Fatalf("寫出步驟腳本失敗：%v", err)
	}
	env := slices.DeleteFunc(isolatedEnv(root, home), func(entry string) bool {
		return strings.HasPrefix(entry, "PATH=") || strings.HasPrefix(entry, "RUNNER_TEMP=")
	})
	env = append(env, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RUNNER_TEMP="+temp,
		fakeAWSCallLogEnv+"="+logPath, fakeWebBucketEnv+"="+bucket, fakeWebFailTargetEnv+"="+failTarget)
	output, err := runCommand(t.Context(), defaultCommandLimits, home, env, bash, githubDefaultShellFlag, scriptPath)
	if err != nil {
		t.Fatalf("執行 %s 來跑步驟 %q 失敗：%v", bash, step.Name, err)
	}
	content, err := os.ReadFile(logPath)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("讀取假的 aws 的記錄檔失敗：%v", err)
	}
	run := webUploadRun{output: output}
	for _, line := range inputLines(string(content)) {
		run.calls = append(run.calls, strings.Split(strings.ReplaceAll(line, temp+"/website", "<site>"), "|"))
	}
	return run
}

// webUploadFiles 是測試用的網站檔案，包含三類快取與 PWA 設定檔。
var webUploadFiles = []string{"index.html", "favicon.svg", "manifest.webmanifest", "assets/app-abc123.js"}

// webUploadWantCalls 是全部成功時預期的上傳指令，順序就是上傳的順序：
// 檔名含雜湊的資源、其他檔案、PWA 設定檔 (要指定類型)，最後才是 index.html。
var webUploadWantCalls = [][]string{
	{"s3", "cp", "<site>/assets", "s3://" + webUploadBucket + "/assets", "--recursive", "--only-show-errors", "--cache-control", "public, max-age=31536000, immutable"},
	{"s3", "cp", "<site>", "s3://" + webUploadBucket, "--recursive", "--only-show-errors", "--exclude", "assets/*", "--exclude", "index.html", "--exclude", "manifest.webmanifest", "--cache-control", "public, max-age=300"},
	{"s3", "cp", "<site>/manifest.webmanifest", "s3://" + webUploadBucket + "/manifest.webmanifest", "--only-show-errors", "--content-type", "application/manifest+json", "--cache-control", "public, max-age=300"},
	{"s3", "cp", "<site>/index.html", "s3://" + webUploadBucket + "/index.html", "--only-show-errors", "--content-type", "text/html; charset=utf-8", "--cache-control", "no-cache"},
}

// requireWebUploadCalls 確認假的 aws 依序收到的上傳指令剛好是 want。
func requireWebUploadCalls(t *testing.T, got, want [][]string) {
	t.Helper()
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Errorf("依序執行的上傳指令必須是 %q，實際是 %q", want, got)
	}
}

// spectra-scenario: delivery-pipelines / 上傳檔案的快取設定
// spectra-scenario: delivery-pipelines / 上傳檔案的快取設定 / 檔案類別
// TestDeployWebUploadsIndexLast 確認上傳的順序與每類檔案的快取設定，而且沒有上傳以外的動作 (例如刪除檔案)；
// bucket 名稱在使用之前先遮蔽，之後的輸出不會再出現。
func TestDeployWebUploadsIndexLast(t *testing.T) {
	run := runWebUpload(t, webUploadBucket, "", webUploadFiles)
	if run.output.ExitCode != 0 {
		t.Fatalf("全部上傳成功時步驟必須成功，實際的結束碼是 %d：%s%s", run.output.ExitCode, run.output.Stdout, run.output.Stderr)
	}
	requireWebUploadCalls(t, run.calls, webUploadWantCalls)
	lines := inputLines(string(run.output.Stdout))
	if len(lines) == 0 || lines[0] != "::add-mask::"+webUploadBucket {
		t.Errorf("第一行輸出必須遮蔽 bucket 名稱，實際的輸出是 %q", lines)
	} else if strings.Contains(strings.Join(lines[1:], "\n"), webUploadBucket) {
		t.Errorf("遮蔽之後不必再印出 bucket 名稱，實際的輸出是 %q", lines)
	}
}

// spectra-scenario: delivery-pipelines / 檔案上傳到一半失敗時保留原本的網站
// TestDeployWebKeepsIndexWhenUploadFails 確認前三次上傳任何一次失敗時，步驟失敗而且不更換 index.html，使用者仍看到原本的網站。
// 步驟失敗時 publish job 失敗，release 就不會建立 tag (見 TestWebCDReleasesAfterSite)。
func TestDeployWebKeepsIndexWhenUploadFails(t *testing.T) {
	for index, call := range webUploadWantCalls[:3] {
		t.Run(call[2], func(t *testing.T) {
			run := runWebUpload(t, webUploadBucket, call[3], webUploadFiles)
			if run.output.ExitCode == 0 {
				t.Errorf("上傳 %s 失敗時步驟必須失敗，實際卻成功", call[2])
			}
			requireWebUploadCalls(t, run.calls, webUploadWantCalls[:index+1])
		})
	}
}

// webUploadRejectCase 是不該上傳任何檔案的一種情況。
type webUploadRejectCase struct {
	// name 是子測試名稱。
	name string
	// bucket 是 stack 輸出的 bucket 名稱。
	bucket string
	// files 是下載下來的網站檔案。
	files []string
}

// TestDeployWebRefusesIncompleteUpload 確認讀不到網站的 bucket，或 artifact 缺少必要的檔案時，步驟以一行錯誤訊息失敗，不上傳任何檔案。
func TestDeployWebRefusesIncompleteUpload(t *testing.T) {
	cases := []webUploadRejectCase{
		{"no_bucket_output", "None", webUploadFiles},
		{"empty_bucket_output", "", webUploadFiles},
		{"other_bucket", "naver-blog-download-jobs", webUploadFiles},
		{"no_index", webUploadBucket, []string{"favicon.svg", "manifest.webmanifest", "assets/app-abc123.js"}},
		{"no_assets", webUploadBucket, []string{"index.html", "favicon.svg", "manifest.webmanifest"}},
		{"no_manifest", webUploadBucket, []string{"index.html", "favicon.svg", "assets/app-abc123.js"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			run := runWebUpload(t, c.bucket, "", c.files)
			lines := inputLines(string(run.output.Stdout))
			if run.output.ExitCode == 0 || len(lines) != 1 || !strings.HasPrefix(lines[0], "::error::") {
				t.Errorf("步驟必須以剛好一行 ::error:: 失敗，實際的結束碼是 %d，輸出是 %q", run.output.ExitCode, lines)
			}
			requireWebUploadCalls(t, run.calls, nil)
		})
	}
}
