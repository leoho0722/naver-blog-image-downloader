package contract

import (
	"strings"
	"testing"
)

const (
	// samplePythonSourceName 是樣本測試傳給 ReadPythonIntegerConstant 的檔案名稱，只用在錯誤訊息，測試不會去讀這個檔案。
	samplePythonSourceName = "apps/backend/src/jobs/service.py"
	// samplePythonConstantName 是樣本測試要讀的常數名稱。
	samplePythonConstantName = "SUBMISSION_LIFETIME_SECONDS"
)

// samplePythonSource 把幾行文字接成一份 Python 原始碼 (每行以換行結尾)，讓樣本測試不必寫很長的字串。
func samplePythonSource(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
//
// TestReadPythonIntegerConstant 以內嵌的 Python 原始碼樣本確認 ReadPythonIntegerConstant：
// 寫法正確的那一行 (含夾在註解與其他程式之間、Windows 換行、沒有結尾換行、名稱只是開頭相同的其他常數、用兩個等號的比較、docstring 等多行字串裡的同名行) 讀得到整數值；
// 沒有那一行、被註解掉、只有使用處、只寫在 docstring 裡、有不只一行在設定、多行字串沒有關閉、值不是單純的整數 (運算式、字串、小數、帶底線或前導零、負數、十六進位、函式呼叫、數字太大)、
// 行首有縮排、帶型別註記、帶行尾註解、等號旁沒有空格、增量指定都讀不到，而且失敗訊息要寫出檔案、常數名稱與改法。
func TestReadPythonIntegerConstant(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// source 是樣本的 Python 原始碼。
		source string
		// want 是預期讀到的整數；預期讀取失敗時是 0 (失敗時要回傳 0)。
		want int
		// wantFailure 代表這個樣本預期讀取失敗。
		wantFailure bool
	}{
		// 以下是讀得到的樣本。
		{
			name:        "單獨一行，值是 480",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "夾在註解與其他程式之間，註解與使用處提到的常數名稱不算設定",
			source:      samplePythonSource("# 任務從建立起算的期限（秒）", "SUBMISSION_LIFETIME_SECONDS = 480", "", "    # SUBMISSION_LIFETIME_SECONDS = 999 只是註解", "    expires_at = created_at + SUBMISSION_LIFETIME_SECONDS"),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "Windows 換行 (行尾是 \\r\\n)",
			source:      "SUBMISSION_LIFETIME_SECONDS = 480\r\n",
			want:        480,
			wantFailure: false,
		},
		{
			name:        "檔案最後一行沒有結尾換行",
			source:      "SUBMISSION_LIFETIME_SECONDS = 480",
			want:        480,
			wantFailure: false,
		},
		{
			name:        "名稱只是開頭相同的另一個常數不算設定",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS_LIMIT = 900", "SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "用兩個等號的比較不算設定",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "SUBMISSION_LIFETIME_SECONDS == 480"),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "值是 0 (讀得到，值合不合理由呼叫端判斷)",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 0"),
			want:        0,
			wantFailure: false,
		},
		{
			name:        "docstring 裡縮排的說明行不算設定",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "def submit():", "    \"\"\"提交任務。", "", "    SUBMISSION_LIFETIME_SECONDS: 任務期限（秒）", "    SUBMISSION_LIFETIME_SECONDS = 600", "    \"\"\""),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "模組 docstring 裡不縮排的同名行不算設定",
			source:      samplePythonSource("\"\"\"任務規則。", "", "SUBMISSION_LIFETIME_SECONDS = 600", "\"\"\"", "SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        480,
			wantFailure: false,
		},
		{
			name:        "三個單引號的多行字串裡的同名行不算設定，裡面的三個雙引號與跳脫的引號不會讓它提早結束",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "TEXT = '''說明 \"\"\" \\'''", "SUBMISSION_LIFETIME_SECONDS = 600", "'''"),
			want:        480,
			wantFailure: false,
		},

		// 以下是讀不到的樣本。
		{
			name:        "空的原始碼",
			source:      "",
			want:        0,
			wantFailure: true,
		},
		{
			name:        "沒有那一行",
			source:      samplePythonSource("JOB_NOT_FOUND_MESSAGE = \"找不到這個任務\"", "_DEFAULT_FAILED_MESSAGE = \"處理失敗\""),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有被註解掉的設定",
			source:      samplePythonSource("# SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有使用處，沒有設定",
			source:      samplePythonSource("expires_at = created_at + SUBMISSION_LIFETIME_SECONDS"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有名稱開頭相同的另一個常數",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS_LIMIT = 480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "兩行都寫法正確",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "一行寫法正確，另一行的值是運算式",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "SUBMISSION_LIFETIME_SECONDS = 8 * 60"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "一行寫法正確，另一行是增量指定",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "SUBMISSION_LIFETIME_SECONDS += 30"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "一行寫法正確，另一行有縮排",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "    SUBMISSION_LIFETIME_SECONDS = 600"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "單行 docstring、註解與單行字串裡的三個引號不會開始多行字串，後面有縮排的設定仍然算",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "\"\"\"單行說明。\"\"\"", "# 註解裡的 \"\"\"", "QUOTES = '\"\"\"'", "    SUBMISSION_LIFETIME_SECONDS = 600"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有 docstring 裡有寫法正確的那一行",
			source:      samplePythonSource("\"\"\"任務規則。", "SUBMISSION_LIFETIME_SECONDS = 480", "\"\"\""),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "多行字串到檔案結束都沒有關閉",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "TEXT = \"\"\"說明", "SUBMISSION_LIFETIME_SECONDS = 600"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是運算式 8 * 60",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 8 * 60"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是字串 \"480\"",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = \"480\""),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是函式呼叫",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = int(os.environ[\"SUBMISSION_LIFETIME\"])"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "行首有縮排",
			source:      samplePythonSource("    SUBMISSION_LIFETIME_SECONDS = 480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "帶型別註記",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS: int = 480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "帶行尾註解",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480  # 秒"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "等號旁沒有空格",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS=480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字帶底線",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 4_80"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字有前導零",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 0480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是小數",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480.0"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是負數",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = -480"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是十六進位",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 0x1E0"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字大到放不進整數",
			source:      samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 99999999999999999999999999"),
			want:        0,
			wantFailure: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadPythonIntegerConstant(samplePythonSourceName, samplePythonConstantName, []byte(tc.source))
			if got != tc.want {
				t.Errorf("讀到的值應為 %d，實際是 %d", tc.want, got)
			}
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該讀到 %d，卻失敗：%v", tc.want, err)
				}
				return
			}
			// 失敗訊息要讓人知道是哪個檔案的哪個常數出了問題，以及該怎麼改。
			requireErrorContains(t, err, samplePythonSourceName, samplePythonConstantName, "`SUBMISSION_LIFETIME_SECONDS = <整數>`")
		})
	}
}

// TestReadPythonIntegerConstantPointsAtTheWrongLines 確認讀不到或設定不只一次時，錯誤訊息會寫出是第幾行、那一行寫了什麼，
// 讓修改的人不必自己找；數字太大時也要寫出是哪一行。
func TestReadPythonIntegerConstantPointsAtTheWrongLines(t *testing.T) {
	t.Run("寫法不對的那一行", func(t *testing.T) {
		source := samplePythonSource("import os", "", "SUBMISSION_LIFETIME_SECONDS: int = 480")
		_, err := ReadPythonIntegerConstant(samplePythonSourceName, samplePythonConstantName, []byte(source))
		requireErrorContains(t, err, "第 3 行 `SUBMISSION_LIFETIME_SECONDS: int = 480`")
	})
	t.Run("不只一行在設定", func(t *testing.T) {
		source := samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "", "SUBMISSION_LIFETIME_SECONDS += 30")
		_, err := ReadPythonIntegerConstant(samplePythonSourceName, samplePythonConstantName, []byte(source))
		requireErrorContains(t, err, "2 行", "第 1 行 `SUBMISSION_LIFETIME_SECONDS = 480`", "第 3 行 `SUBMISSION_LIFETIME_SECONDS += 30`")
	})
	t.Run("多行字串沒有關閉", func(t *testing.T) {
		source := samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480", "TEXT = \"\"\"說明", "還是說明")
		_, err := ReadPythonIntegerConstant(samplePythonSourceName, samplePythonConstantName, []byte(source))
		requireErrorContains(t, err, "第 2 行開始的多行字串", "沒有關閉")
	})
	t.Run("數字太大", func(t *testing.T) {
		source := samplePythonSource("", "SUBMISSION_LIFETIME_SECONDS = 99999999999999999999999999")
		_, err := ReadPythonIntegerConstant(samplePythonSourceName, samplePythonConstantName, []byte(source))
		requireErrorContains(t, err, "第 2 行", "數字太大")
	})
}

// TestReadPythonIntegerConstantRejectsInvalidNames 確認傳入的常數名稱不是合法的 Python 識別字時直接回傳錯誤，
// 不拿它組比對規則：空字串、數字開頭、含空格或含正規表示式的特殊字元都要失敗，錯誤訊息寫出檔案與那個名稱。
func TestReadPythonIntegerConstantRejectsInvalidNames(t *testing.T) {
	source := []byte(samplePythonSource("SUBMISSION_LIFETIME_SECONDS = 480"))
	for _, name := range []string{"", "1_LIFETIME", "SUBMISSION LIFETIME", "SUBMISSION_LIFETIME_.*", "SUBMISSION-LIFETIME"} {
		t.Run(name, func(t *testing.T) {
			got, err := ReadPythonIntegerConstant(samplePythonSourceName, name, source)
			if got != 0 {
				t.Errorf("名稱不合法時應回傳 0，實際是 %d", got)
			}
			requireErrorContains(t, err, samplePythonSourceName, "不是合法的 Python 識別字")
		})
	}
}

// spectra-scenario: infrastructure-environments / Keep the maximum event age equal to the work lifetime
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
//
// TestReadRepoPythonIntegerConstant 確認 ReadRepoPythonIntegerConstant 讀得到真實檔案裡的任務期限；
// 檔案不存在時 (搬了位置或改了名) 回傳 0 與錯誤，錯誤訊息寫出檔案、常數名稱與改法。
func TestReadRepoPythonIntegerConstant(t *testing.T) {
	seconds, err := ReadRepoPythonIntegerConstant(SubmissionLifetimeSourceFile, SubmissionLifetimeConstantName)
	if err != nil || seconds <= 0 {
		t.Errorf("應該讀到正的秒數，實際是 %d，錯誤：%v", seconds, err)
	}
	seconds, err = ReadRepoPythonIntegerConstant("apps/backend/src/jobs/moved.py", SubmissionLifetimeConstantName)
	if seconds != 0 {
		t.Errorf("檔案不存在時應回傳 0，實際是 %d", seconds)
	}
	requireErrorContains(t, err, "apps/backend/src/jobs/moved.py", SubmissionLifetimeConstantName, "請同步修改")
}
