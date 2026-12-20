package shared

import (
	"fmt"
	"os"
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
	lifetimeSeconds, err := contract.ReadPythonIntegerConstant(packageLifetimeSourceFile, packageLifetimeConstantName, source)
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
			wantMessageParts: []string{"apps/backend/src/packager/service.py", "PACKAGE_LIFETIME_SECONDS", "`PACKAGE_LIFETIME_SECONDS = <整數>`"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lifetimeSeconds, err := contract.ReadPythonIntegerConstant(packageLifetimeSourceFile, packageLifetimeConstantName, []byte(tc.source))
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
