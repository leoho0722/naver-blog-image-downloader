package shared

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

const (
	// packageLifetimeSourceFile 是 Python 打包規則的原始碼檔案，以 repo 根目錄起算，測試用 contract.RepoPath 組出實際的檔案位置；
	// 它屬於 Python 後端發版線，不在這個套件的檢查範圍，這個套件只以文字讀它的 packageLifetimeConstantName 那一行，不執行 Python。
	packageLifetimeSourceFile = "apps/backend/src/packager/service.py"
	// packageLifetimeConstantName 是 packageLifetimeSourceFile 裡存放「打包從建立起算的期限 (秒)」的常數名稱。
	packageLifetimeConstantName = "PACKAGE_LIFETIME_SECONDS"
	// minimumLifetimeMarginSeconds 是期限至少要比打包服務函式的 Timeout 多出的秒數，
	// 留給 Lambda 非同步呼叫的排隊與冷啟動，讓正常完成的打包不會被狀態查詢誤判成逾期。
	minimumLifetimeMarginSeconds = 60
)

var (
	// packageLifetimeLinePattern 比對「寫法正確」的設定行：從行首開始 (不縮排)、等號兩邊各一個空格、值是沒有前導零的十進位整數、行尾沒有任何東西。
	// 括號裡抓到的是整數的文字。這是 Python 打包規則與這個測試約定好的唯一寫法。
	packageLifetimeLinePattern = regexp.MustCompile("^" + regexp.QuoteMeta(packageLifetimeConstantName) + ` = (0|[1-9][0-9]*)$`)
	// packageLifetimeAssignmentPattern 比對「看起來在設定這個常數」的行，不論寫法對不對：
	// 可以有縮排，接著是常數名稱，再接型別註記的冒號、等號或增量指定 (例如 +=)；兩個等號 (比較) 與名稱只是開頭相同的其他常數都不算。
	// 它用來在讀不到正確設定行時指出是哪一行寫錯，也用來發現同一個常數被設定了不只一次。
	packageLifetimeAssignmentPattern = regexp.MustCompile(`^\s*` + regexp.QuoteMeta(packageLifetimeConstantName) + `\s*(?::|(?:\*\*|//|<<|>>|[-+*/%@&|^])?=(?:[^=]|$))`)
)

// sourceLine 是原始碼檔案裡的一行，錯誤訊息用它指出是哪一行。
type sourceLine struct {
	// Number 是這一行在檔案裡的行號 (從 1 開始)。
	Number int
	// Text 是這一行的文字 (已去掉行尾的換行字元)。
	Text string
}

// describeSourceLines 把幾行原始碼整理成一句話 (例如「第 3 行 `...`、第 9 行 `...`」)，只用在失敗訊息。
func describeSourceLines(lines []sourceLine) string {
	descriptions := make([]string, 0, len(lines))
	for _, line := range lines {
		descriptions = append(descriptions, fmt.Sprintf("第 %d 行 `%s`", line.Number, line.Text))
	}
	return strings.Join(descriptions, "、")
}

// readPackageLifetimeSeconds 逐行讀 Python 原始碼 source，取出常數 packageLifetimeConstantName 的整數值 (不執行 Python)。
// sourceName 只用在錯誤訊息 (例如 apps/backend/src/packager/service.py)，不會去讀這個檔案。
// 檔案裡必須剛好有一行寫成 `PACKAGE_LIFETIME_SECONDS = <整數>` (見 packageLifetimeLinePattern)，而且沒有任何其他行也在設定這個常數；
// 這樣測試讀到的值才一定就是 Python 實際使用的值。
// 以下情況都回傳錯誤，錯誤訊息一定寫出檔案 (sourceName) 與常數名稱，並說明要怎麼改：
// 沒有寫法正確的那一行 (含值是運算式、字串、小數、帶底線或前導零的數字、行首有縮排、帶型別註記或行尾註解)、
// 有不只一行在設定這個常數 (含其中一行寫法不對)，以及數字大到放不進整數。
//
// 這個函式不接 testing.T、也不讀檔，樣本測試可以直接用內嵌的字串檢查它。
// 讀得到時回傳期限秒數；讀不到時回傳 0 與說明原因的錯誤。
func readPackageLifetimeSeconds(sourceName string, source []byte) (int, error) {
	// settingLines 是所有看起來在設定這個常數的行 (依檔案順序)，exactLines 是其中寫法正確的行。
	var settingLines []sourceLine
	var exactLines []sourceLine
	for index, rawLine := range strings.Split(string(source), "\n") {
		line := sourceLine{Number: index + 1, Text: strings.TrimSuffix(rawLine, "\r")}
		switch {
		case packageLifetimeLinePattern.MatchString(line.Text):
			settingLines = append(settingLines, line)
			exactLines = append(exactLines, line)
		case packageLifetimeAssignmentPattern.MatchString(line.Text):
			settingLines = append(settingLines, line)
		}
	}

	fix := fmt.Sprintf("請在 %s 寫一行 `%s = <秒數>` (例如 `%s = 180`)，常數要獨立一行、行首不縮排、值是單純的整數 (不加型別註記與行尾註解，也不寫運算式)；"+
		"真的要改常數名稱，請同步修改 infra/contract/shared/package_lifetime_test.go 的 packageLifetimeConstantName",
		sourceName, packageLifetimeConstantName, packageLifetimeConstantName)

	if len(exactLines) == 0 {
		detail := ""
		if len(settingLines) > 0 {
			detail = "檔案裡有這些行看起來在設定它，但寫法不符：" + describeSourceLines(settingLines) + "。"
		}
		return 0, fmt.Errorf("%s 讀不到常數 %s：打包期限是從這個檔案裡的 %s 這一行讀出來的，卻找不到寫法正確的那一行。%s%s",
			sourceName, packageLifetimeConstantName, packageLifetimeConstantName, detail, fix)
	}
	if len(settingLines) > 1 {
		return 0, fmt.Errorf("%s 有 %d 行都在設定常數 %s：%s。無法確定哪一行才是 Python 實際使用的期限，請只留下一行設定。%s",
			sourceName, len(settingLines), packageLifetimeConstantName, describeSourceLines(settingLines), fix)
	}

	seconds, err := strconv.Atoi(packageLifetimeLinePattern.FindStringSubmatch(exactLines[0].Text)[1])
	if err != nil {
		return 0, fmt.Errorf("%s 的常數 %s (第 %d 行 `%s`) 的數字太大，無法當成期限秒數讀取 (%w)。%s",
			sourceName, packageLifetimeConstantName, exactLines[0].Number, exactLines[0].Text, err, fix)
	}
	return seconds, nil
}

// parsePackagerTimeoutSeconds 把打包服務函式的 Timeout (模板化簡後是字串，例如 "120") 轉成整數秒數。
// 值不是字串、不是整數，或不是正數時回傳 0 與說明原因的錯誤 (Lambda 的 Timeout 至少 1 秒)，這樣模板被改成奇怪的寫法時測試會明確失敗，而不是拿錯的數字去比較。
func parsePackagerTimeoutSeconds(value any) (int, error) {
	text, isText := value.(string)
	if !isText {
		return 0, fmt.Errorf("Timeout 化簡後應為字串形式的整數秒數，實際是 %s", contract.DescribeValue(value))
	}
	seconds, err := strconv.Atoi(text)
	if err != nil {
		return 0, fmt.Errorf("Timeout 應為整數秒數，實際是 %q", text)
	}
	if seconds <= 0 {
		return 0, fmt.Errorf("Timeout 應為正的整數秒數，實際是 %d", seconds)
	}
	return seconds, nil
}

// checkPackageLifetime 確認打包期限 lifetimeSeconds 至少比打包服務函式的 Timeout (timeoutSeconds) 長 minimumLifetimeMarginSeconds 秒；
// 剛好等於 Timeout 加上這個差距算通過，少一秒就失敗。
// 失敗時的錯誤訊息寫明兩個數字、差距要求、常數所在的檔案與名稱，以及改法 (調高常數，或調低模板的 Timeout)。
// lifetimeSeconds 是從 Python 原始碼讀到的期限秒數，timeoutSeconds 是模板裡打包服務函式的 Timeout 秒數；期限夠長時回傳 nil。
func checkPackageLifetime(lifetimeSeconds, timeoutSeconds int) error {
	requiredSeconds := timeoutSeconds + minimumLifetimeMarginSeconds
	if lifetimeSeconds >= requiredSeconds {
		return nil
	}
	return fmt.Errorf("打包期限 %d 秒 (%s 的 %s) 不夠長：它至少要比打包服務函式的 Timeout (%d 秒) 長 %d 秒，也就是至少 %d 秒，"+
		"這 %d 秒是留給 Lambda 非同步呼叫的排隊與冷啟動，不然正常完成的打包也可能被狀態查詢誤判成逾期；"+
		"請調高 %s 的 %s，或調低 %s 裡 PackagerFunction 的 Timeout",
		lifetimeSeconds, packageLifetimeSourceFile, packageLifetimeConstantName, timeoutSeconds, minimumLifetimeMarginSeconds, requiredSeconds,
		minimumLifetimeMarginSeconds, packageLifetimeSourceFile, packageLifetimeConstantName, PhotoResourcesTemplate)
}

// pythonSource 把幾行文字接成一份 Python 原始碼 (每行以換行結尾)，讓樣本測試不必寫很長的字串。
func pythonSource(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout / lifetime and timeout
//
// TestPackageLifetimeOutlastsPackagerTimeout 讀真實的 Python 打包規則原始碼 (apps/backend/src/packager/service.py) 裡的 PACKAGE_LIFETIME_SECONDS，
// 再以正式與測試兩個環境的參數檔求出打包服務函式 (PackagerFunction) 的 Timeout，要求期限至少比 Timeout 長 60 秒。
// 讀不到那一行常數時，測試以寫明檔案、常數與改法的錯誤失敗。
func TestPackageLifetimeOutlastsPackagerTimeout(t *testing.T) {
	path, err := contract.RepoPath(packageLifetimeSourceFile)
	if err != nil {
		t.Fatalf("找不到 %s 的位置 (要從裡面讀常數 %s)：%v；請確認檔案還在，搬位置或改名時請同步修改 infra/contract/shared/package_lifetime_test.go 的 packageLifetimeSourceFile",
			packageLifetimeSourceFile, packageLifetimeConstantName, err)
	}
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取 %s 失敗 (要從裡面讀常數 %s)：%v；請確認檔案還在，搬位置或改名時請同步修改 infra/contract/shared/package_lifetime_test.go 的 packageLifetimeSourceFile",
			packageLifetimeSourceFile, packageLifetimeConstantName, err)
	}
	lifetimeSeconds, err := readPackageLifetimeSeconds(packageLifetimeSourceFile, source)
	if err != nil {
		t.Fatal(err)
	}

	for _, stack := range photoResourcesStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadPhotoResources(t, stack, nil)
			properties := view.properties(t, packagerFunctionID)
			timeoutSeconds, err := parsePackagerTimeoutSeconds(properties["Timeout"])
			if err != nil {
				t.Fatalf("%s 的打包服務函式 (%s)：%v", stack, packagerFunctionID, err)
			}
			if err := checkPackageLifetime(lifetimeSeconds, timeoutSeconds); err != nil {
				t.Errorf("%s：%v", stack, err)
			}
		})
	}
}

// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout / lifetime and timeout
//
// TestPackageLifetimeExamples 以內嵌的 Python 原始碼與 Timeout 數字，確認 spec 範例表 (lifetime and timeout) 的四列，不必改真正的檔案：
// 180 秒對 120 秒通過、150 秒對 120 秒失敗、180 秒對 130 秒失敗、Python 原始碼缺少那一行則讀取失敗，而且失敗訊息要寫出檔案與常數名稱；
// 另外補上差一秒、剛好多 60 秒與期限寫成運算式 (讀不到，不拿來比較) 的樣本。
// 每個樣本都走和 TestPackageLifetimeOutlastsPackagerTimeout 相同的順序：先讀常數，讀得到才比較期限與 Timeout。
func TestPackageLifetimeExamples(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// source 是樣本的 Python 原始碼。
		source string
		// timeoutSeconds 是樣本的打包服務函式 Timeout 秒數。
		timeoutSeconds int
		// wantFailure 代表這個樣本預期失敗 (讀不到常數，或期限不夠長)。
		wantFailure bool
		// wantMessageParts 是預期失敗時，錯誤訊息必須包含的文字；預期通過時不使用。
		wantMessageParts []string
	}{
		// 以下四列對應 spec 範例表 (lifetime and timeout) 的四列。
		{
			name:             "期限 180、Timeout 120 (範例表第一列)：通過",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 180"),
			timeoutSeconds:   120,
			wantFailure:      false,
			wantMessageParts: nil,
		},
		{
			name:             "期限 150、Timeout 120 (範例表第二列)：失敗",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 150"),
			timeoutSeconds:   120,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "150", "120", "180"},
		},
		{
			name:             "期限 180、Timeout 130 (範例表第三列)：失敗",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 180"),
			timeoutSeconds:   130,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "180", "130", "190"},
		},
		{
			name:             "Python 原始碼缺少那一行、Timeout 120 (範例表第四列)：失敗並指出檔案與常數",
			source:           pythonSource("PACKAGE_BUSY_MESSAGE = \"打包服務忙碌中，請稍後再試。\"", "_DEFAULT_FAILED_MESSAGE = \"打包失敗\""),
			timeoutSeconds:   120,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS"},
		},

		// 以下是補充的樣本。
		{
			name:             "期限 179、Timeout 120：差一秒，失敗",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 179"),
			timeoutSeconds:   120,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "179", "120", "180"},
		},
		{
			name:             "期限 190、Timeout 130：剛好多 60 秒，通過",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 190"),
			timeoutSeconds:   130,
			wantFailure:      false,
			wantMessageParts: nil,
		},
		{
			name:             "期限 181、Timeout 120：多一秒，通過",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 181"),
			timeoutSeconds:   120,
			wantFailure:      false,
			wantMessageParts: nil,
		},
		{
			name:             "期限 0、Timeout 120：失敗",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 0"),
			timeoutSeconds:   120,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "120", "180"},
		},
		{
			name:             "期限寫成運算式 3 * 60：讀不到，失敗並指出檔案與常數",
			source:           pythonSource("PACKAGE_LIFETIME_SECONDS = 3 * 60"),
			timeoutSeconds:   120,
			wantFailure:      true,
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "PACKAGE_LIFETIME_SECONDS = <秒數>"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lifetimeSeconds, err := readPackageLifetimeSeconds(packageLifetimeSourceFile, []byte(tc.source))
			if err == nil {
				err = checkPackageLifetime(lifetimeSeconds, tc.timeoutSeconds)
			}
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該通過，卻失敗：%v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("應該失敗，卻通過 (讀到的期限是 %d 秒，Timeout 是 %d 秒)", lifetimeSeconds, tc.timeoutSeconds)
			}
			for _, part := range tc.wantMessageParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("失敗訊息應該寫出 %q，實際是：%v", part, err)
				}
			}
		})
	}
}

// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout / lifetime and timeout
//
// TestReadPackageLifetimeSeconds 以內嵌的 Python 原始碼樣本確認 readPackageLifetimeSeconds：
// 寫法正確的那一行 (含夾在註解與其他程式之間、Windows 換行、沒有結尾換行、名稱只是開頭相同的其他常數、用兩個等號的比較) 讀得到整數值；
// 沒有那一行、被註解掉、只有使用處、有不只一行在設定、值不是單純的整數 (運算式、字串、小數、帶底線或前導零、負數、十六進位、函式呼叫、數字太大)、
// 行首有縮排、帶型別註記、帶行尾註解、等號旁沒有空格、增量指定都讀不到，而且失敗訊息要寫出檔案、常數名稱與改法；
// 最後一個子測試讀真實的 apps/backend/src/packager/service.py，確認讀到的期限是正數，所以 service.py 被改壞時，這個測試會指出是哪裡壞了。
func TestReadPackageLifetimeSeconds(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// source 是樣本的 Python 原始碼。
		source string
		// want 是預期讀到的期限秒數；預期讀取失敗時是 0 (失敗時要回傳 0)。
		want int
		// wantFailure 代表這個樣本預期讀取失敗。
		wantFailure bool
	}{
		// 以下是讀得到的樣本。
		{
			name:        "單獨一行，值是 180",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180"),
			want:        180,
			wantFailure: false,
		},
		{
			name:        "夾在註解與其他程式之間，註解與使用處提到的常數名稱不算設定",
			source:      pythonSource("# 打包從建立起算的期限（秒）", "PACKAGE_LIFETIME_SECONDS = 180", "", "    # PACKAGE_LIFETIME_SECONDS = 999 只是註解", "    expires_at = created_at + PACKAGE_LIFETIME_SECONDS"),
			want:        180,
			wantFailure: false,
		},
		{
			name:        "Windows 換行 (行尾是 \\r\\n)",
			source:      "PACKAGE_LIFETIME_SECONDS = 180\r\n",
			want:        180,
			wantFailure: false,
		},
		{
			name:        "檔案最後一行沒有結尾換行",
			source:      "PACKAGE_LIFETIME_SECONDS = 180",
			want:        180,
			wantFailure: false,
		},
		{
			name:        "名稱只是開頭相同的另一個常數不算設定",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS_LIMIT = 300", "PACKAGE_LIFETIME_SECONDS = 180"),
			want:        180,
			wantFailure: false,
		},
		{
			name:        "用兩個等號的比較不算設定",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180", "PACKAGE_LIFETIME_SECONDS == 180"),
			want:        180,
			wantFailure: false,
		},
		{
			name:        "值是 0 (讀得到，是不是夠長由期限的比較判斷)",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 0"),
			want:        0,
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
			name:        "沒有那一行 (範例表第四列的原始碼)",
			source:      pythonSource("PACKAGE_BUSY_MESSAGE = \"打包服務忙碌中，請稍後再試。\"", "_DEFAULT_FAILED_MESSAGE = \"打包失敗\""),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有被註解掉的設定",
			source:      pythonSource("# PACKAGE_LIFETIME_SECONDS = 180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有使用處，沒有設定",
			source:      pythonSource("expires_at = created_at + PACKAGE_LIFETIME_SECONDS"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "只有名稱開頭相同的另一個常數",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS_LIMIT = 180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "兩行都寫法正確",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180", "PACKAGE_LIFETIME_SECONDS = 180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "一行寫法正確，另一行的值是運算式",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180", "PACKAGE_LIFETIME_SECONDS = 3 * 60"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "一行寫法正確，另一行是增量指定",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180", "PACKAGE_LIFETIME_SECONDS += 30"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是運算式 3 * 60",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 3 * 60"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是字串 \"180\"",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = \"180\""),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是函式呼叫",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = int(os.environ[\"PACKAGE_LIFETIME\"])"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "行首有縮排",
			source:      pythonSource("    PACKAGE_LIFETIME_SECONDS = 180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "帶型別註記",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS: int = 180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "帶行尾註解",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180  # 秒"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "等號旁沒有空格",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS=180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字帶底線",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 1_80"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字有前導零",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 0180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是小數",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 180.0"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是負數",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = -180"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "值是十六進位",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 0xB4"),
			want:        0,
			wantFailure: true,
		},
		{
			name:        "數字大到放不進整數",
			source:      pythonSource("PACKAGE_LIFETIME_SECONDS = 99999999999999999999999999"),
			want:        0,
			wantFailure: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readPackageLifetimeSeconds(packageLifetimeSourceFile, []byte(tc.source))
			if got != tc.want {
				t.Errorf("讀到的期限應為 %d，實際是 %d", tc.want, got)
			}
			if !tc.wantFailure {
				if err != nil {
					t.Fatalf("應該讀到 %d，卻失敗：%v", tc.want, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("應該讀取失敗，卻讀到 %d", got)
			}
			// 失敗訊息要讓人知道是哪個檔案的哪個常數出了問題，以及該怎麼改。
			for _, part := range []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "`PACKAGE_LIFETIME_SECONDS = <秒數>`"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("失敗訊息應該寫出 %q，實際是：%v", part, err)
				}
			}
		})
	}

	t.Run("真實的 apps/backend/src/packager/service.py", func(t *testing.T) {
		source := readRepoText(t, packageLifetimeSourceFile)
		seconds, err := readPackageLifetimeSeconds(packageLifetimeSourceFile, []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if seconds <= 0 {
			t.Errorf("%s 的 %s 應該是正數，實際是 %d", packageLifetimeSourceFile, packageLifetimeConstantName, seconds)
		}
	})
}

// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout
// spectra-scenario: backend-image-packaging / Compare the package lifetime with the function timeout / lifetime and timeout
//
// TestParsePackagerTimeoutSeconds 確認 parsePackagerTimeoutSeconds：化簡後是整數文字的 Timeout 轉得成整數；
// 不是字串 (沒有這個屬性或型別不對)、空字串、不是整數、小數、0 與負數都要明確失敗，不能默默拿錯的數字去比較期限。
func TestParsePackagerTimeoutSeconds(t *testing.T) {
	cases := []struct {
		// name 是子測試的名稱，失敗時用來分辨是哪一個樣本。
		name string
		// value 是樣本的 Timeout 值 (模板化簡後的樣子)。
		value any
		// want 是預期轉出的秒數；預期失敗時是 0 (失敗時要回傳 0)。
		want int
		// wantFailure 代表這個樣本預期轉換失敗。
		wantFailure bool
	}{
		{
			name:        "字串 120",
			value:       "120",
			want:        120,
			wantFailure: false,
		},
		{
			name:        "字串 130",
			value:       "130",
			want:        130,
			wantFailure: false,
		},
		{
			name:        "沒有這個屬性 (nil)",
			value:       nil,
			want:        0,
			wantFailure: true,
		},
		{
			name:        "型別是整數而不是字串",
			value:       120,
			want:        0,
			wantFailure: true,
		},
		{
			name:        "型別是 mapping",
			value:       map[string]any{"Ref": "TimeoutSeconds"},
			want:        0,
			wantFailure: true,
		},
		{
			name:        "空字串",
			value:       "",
			want:        0,
			wantFailure: true,
		},
		{
			name:        "不是數字的字串",
			value:       "abc",
			want:        0,
			wantFailure: true,
		},
		{
			name:        "小數",
			value:       "12.5",
			want:        0,
			wantFailure: true,
		},
		{
			name:        "0 秒",
			value:       "0",
			want:        0,
			wantFailure: true,
		},
		{
			name:        "負數",
			value:       "-5",
			want:        0,
			wantFailure: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parsePackagerTimeoutSeconds(tc.value)
			if got != tc.want {
				t.Errorf("轉出的秒數應為 %d，實際是 %d", tc.want, got)
			}
			if !tc.wantFailure && err != nil {
				t.Errorf("應該轉得出 %d，卻失敗：%v", tc.want, err)
			}
			if tc.wantFailure && err == nil {
				t.Errorf("應該轉換失敗，卻轉出 %d", got)
			}
		})
	}
}
