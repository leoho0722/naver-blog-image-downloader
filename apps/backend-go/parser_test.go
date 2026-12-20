package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestValidatePhotoParserSettingsReportsErrorCategory 驗證各種設定錯誤會得到對應的分類，錯誤文字不含金鑰，
// 沒有分類的錯誤歸為 unknown，被包裝過的設定錯誤也能取出分類。
func TestValidatePhotoParserSettingsReportsErrorCategory(t *testing.T) {
	// model 是符合規則的模型名稱，給只想測其他設定錯誤的案例使用。
	const model = "claude-sonnet-5-5"
	// hosts 是核准清單裡的圖片主機，給只想測其他設定錯誤的案例使用。
	const hosts = "postfiles.pstatic.net"
	cases := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// apiKey 是傳入的 Anthropic 金鑰。
		apiKey string
		// model 是傳入的模型名稱。
		model string
		// hosts 是傳入的圖片主機清單（以逗號分隔的字串）。
		hosts string
		// wantCategory 是預期得到的設定錯誤分類。
		wantCategory string
	}{
		{name: "沒有金鑰", apiKey: "", model: model, hosts: hosts, wantCategory: "missing_api_key"},
		{name: "金鑰只有空白", apiKey: "   ", model: model, hosts: hosts, wantCategory: "missing_api_key"},
		{name: "金鑰含換行", apiKey: "key\nvalue", model: model, hosts: hosts, wantCategory: "invalid_api_key"},
		{name: "模型名稱格式錯誤", apiKey: "test-key", model: "invalid model", hosts: hosts, wantCategory: "invalid_model"},
		{name: "沒有模型名稱", apiKey: "test-key", model: "", hosts: hosts, wantCategory: "invalid_model"},
		{name: "圖片主機未核准", apiKey: "test-key", model: model, hosts: "attacker.example", wantCategory: "invalid_image_hosts"},
		{name: "圖片主機清單為空", apiKey: "test-key", model: model, hosts: "", wantCategory: "invalid_image_hosts"},
		{name: "圖片主機重複", apiKey: "test-key", model: model, hosts: "postfiles.pstatic.net,postfiles.pstatic.net", wantCategory: "invalid_image_hosts"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := validatePhotoParserSettings(testCase.apiKey, testCase.model, testCase.hosts)
			if err == nil {
				t.Fatal("設定錯誤時應拒絕建立解析器")
			}
			if got := parserSetupCategory(err); got != testCase.wantCategory {
				t.Fatalf("設定錯誤分類不符：got=%q want=%q err=%v", got, testCase.wantCategory, err)
			}
			if testCase.apiKey != "" && strings.Contains(err.Error(), testCase.apiKey) {
				t.Fatalf("錯誤文字不可含金鑰：%v", err)
			}
		})
	}
	if got := parserSetupCategory(errors.New("沒有分類的錯誤")); got != "unknown" {
		t.Fatalf("沒有分類的錯誤應歸為 unknown：%q", got)
	}
	if got := parserSetupCategory(fmt.Errorf("外層說明：%w", mustSetupError(t))); got != "missing_api_key" {
		t.Fatalf("包裝過的設定錯誤仍應取得分類：%q", got)
	}
}

// mustSetupError 產生一個「缺少金鑰」的設定錯誤，供測試驗證被包裝後仍能取得分類；產生不出來時讓測試失敗。
func mustSetupError(t *testing.T) error {
	t.Helper()
	_, err := validatePhotoParserSettings("", "claude-sonnet-5-5", "postfiles.pstatic.net")
	if err == nil {
		t.Fatal("缺少金鑰時應回錯誤")
	}
	return err
}

// TestParserContextFollowsCallerDeadline 驗證解析期限不會超過呼叫端 (worker) 的期限：呼叫端期限比解析窗口早時以它為準，
// 不再重複扣除保存結果的預留時間 (worker 交出 context 前已經扣掉)；呼叫端期限比解析窗口晚時以解析窗口為準；
// 呼叫端期限已經到了時安全失敗，不開始解析。
func TestParserContextFollowsCallerDeadline(t *testing.T) {
	parser := &NaverPhotoParser{maxWindow: 6 * time.Minute, reserve: 20 * time.Second}
	now := time.Now()
	callerDeadline := now.Add(time.Minute)
	caller, cancelCaller := context.WithDeadline(context.Background(), callerDeadline)
	defer cancelCaller()
	earlyContext, cancelEarly, err := parser.parseContext(caller, now)
	if err != nil {
		t.Fatalf("應能建立受限制的解析 context：%v", err)
	}
	defer cancelEarly()
	earlyDeadline, ok := earlyContext.Deadline()
	if !ok || !earlyDeadline.Equal(callerDeadline) {
		t.Fatalf("呼叫端期限較早時，解析期限應等於呼叫端期限：got=%v want=%v", earlyDeadline, callerDeadline)
	}

	windowDeadline := now.Add(parser.maxWindow - parser.reserve)
	lateCaller, cancelLateCaller := context.WithDeadline(context.Background(), now.Add(time.Hour))
	defer cancelLateCaller()
	windowContext, cancelWindow, err := parser.parseContext(lateCaller, now)
	if err != nil {
		t.Fatalf("呼叫端期限較晚時應能建立解析 context：%v", err)
	}
	defer cancelWindow()
	gotWindowDeadline, ok := windowContext.Deadline()
	if !ok || !gotWindowDeadline.Equal(windowDeadline) {
		t.Fatalf("呼叫端期限較晚時，解析期限應是開始時間加解析窗口再扣預留時間：got=%v want=%v", gotWindowDeadline, windowDeadline)
	}

	expiredCaller, cancelExpiredCaller := context.WithDeadline(context.Background(), now.Add(-time.Second))
	defer cancelExpiredCaller()
	if _, _, err := parser.parseContext(expiredCaller, now); err == nil {
		t.Fatal("期限已經到了的 context 應安全失敗")
	}
}

// TestParserSettingsRequireKeyModelAndApprovedImageHosts 驗證缺少金鑰、模型名稱格式錯誤或圖片主機不在核准清單時，
// 拒絕建立解析器；核准的圖片主機可以通過。
func TestParserSettingsRequireKeyModelAndApprovedImageHosts(t *testing.T) {
	if _, err := validatePhotoParserSettings("", "claude-sonnet-5-5", "postfiles.pstatic.net"); err == nil {
		t.Fatal("缺少 Anthropic key 時應拒絕建立解析器")
	}
	if _, err := validatePhotoParserSettings("test-key", "invalid model", "postfiles.pstatic.net"); err == nil {
		t.Fatal("模型名稱格式錯誤時應拒絕建立解析器")
	}
	if _, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "attacker.example"); err == nil {
		t.Fatal("圖片主機不在核准清單時應拒絕建立解析器")
	}
	settings, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net")
	if err != nil || len(settings.imageHosts) != 2 {
		t.Fatalf("核准的圖片主機應可建立解析器：settings=%+v err=%v", settings, err)
	}
}

// TestParserSettingsAcceptThreeApprovedImageHosts 驗證環境設定列出三個核准主機 (postfiles.pstatic.net、mblogthumb-phinf.pstatic.net、blogfiles.pstatic.net) 時可以建立解析器，
// 解析出的圖片主機清單剛好是這三個主機，不多也不少；核准清單 approvedImageHosts 本身也剛好是這三個主機。
// 另外確認新加入的 blogfiles.pstatic.net 沿用同樣的嚴格規則：重複列出與只是長得像的主機 (前面多字、後面多網域) 都被拒絕，不是用結尾比對放行。
func TestParserSettingsAcceptThreeApprovedImageHosts(t *testing.T) {
	wantHosts := []string{"blogfiles.pstatic.net", "mblogthumb-phinf.pstatic.net", "postfiles.pstatic.net"}

	if got := slices.Sorted(maps.Keys(approvedImageHosts)); !slices.Equal(got, wantHosts) {
		t.Fatalf("核准的圖片主機清單應剛好是這三個主機：got=%q want=%q", got, wantHosts)
	}

	settings, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", "postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net")
	if err != nil {
		t.Fatalf("三個核准的圖片主機應可建立解析器：err=%v", err)
	}
	if got := slices.Sorted(maps.Keys(settings.imageHosts)); !slices.Equal(got, wantHosts) {
		t.Fatalf("解析出的圖片主機清單應剛好是這三個主機：got=%q want=%q", got, wantHosts)
	}

	rejected := []struct {
		// name 是這個情境的說明，也是子測試的名稱。
		name string
		// hosts 是傳入的圖片主機清單（以逗號分隔的字串）。
		hosts string
	}{
		{name: "新主機重複列出", hosts: "blogfiles.pstatic.net,blogfiles.pstatic.net"},
		{name: "新主機前面多了字", hosts: "xblogfiles.pstatic.net"},
		{name: "新主機後面多了網域", hosts: "blogfiles.pstatic.net.attacker.example"},
		{name: "新主機帶連接埠", hosts: "blogfiles.pstatic.net:8443"},
	}
	for _, testCase := range rejected {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := validatePhotoParserSettings("test-key", "claude-sonnet-5-5", testCase.hosts)
			if err == nil {
				t.Fatal("不合格的圖片主機清單應拒絕建立解析器")
			}
			if got := parserSetupCategory(err); got != "invalid_image_hosts" {
				t.Fatalf("設定錯誤分類不符：got=%q want=%q err=%v", got, "invalid_image_hosts", err)
			}
		})
	}
}

// TestProductionWorkerKeepsUnavailableParserAsNilInterface 驗證 production parser 建立失敗時，worker 內的 parser 維持真正的 nil，
// 事件因此先認領任務再送 fail (不是呼叫一個 nil 的解析器)，之後正常結束。
func TestProductionWorkerKeepsUnavailableParserAsNilInterface(t *testing.T) {
	job := loadAIPhotoJobFixtures(t)["new_pending"]
	jobService := newFakeJobService(t)
	jobService.claimReplies = []claimReply{claimedReply(claimedJobOf(job, job.CreatedAt+30))}
	worker := workerWithProductionParser(jobService, fixedClock{now: time.Unix(job.CreatedAt+30, 0).UTC()}, nil, errors.New("缺少 AI 設定"))
	if worker.parser != nil {
		t.Fatalf("setup 失敗的 production parser 必須維持真正 nil：%T", worker.parser)
	}
	err := worker.Handle(makeWorkerContext(), workerEventFor(job.JobID))
	if err != nil {
		t.Fatalf("缺少 parser 設定時應認領任務並送 fail 後正常結束：%v", err)
	}
	requireOperations(t, jobService, JobServiceOperationClaim, JobServiceOperationFail)
	fail := jobService.CallsOf(JobServiceOperationFail)[0]
	if fail.timedOut || fail.result == nil || len(fail.result.Errors) != 1 || fail.result.Errors[0] != wantParserUnavailableMessage {
		t.Fatalf("缺少 parser 設定時應送出解析器不可用的說明：%+v", fail)
	}
}
