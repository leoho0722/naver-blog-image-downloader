package platform

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leoho0722/naver-blog-image-downloader/infra/contract"
)

// routeTableRewrittenHint 是讀不出路由對照表時，錯誤訊息結尾提醒的那句話：
// 這個測試是逐行讀 Python 原始碼，對照表的寫法一改，就要回來同步它。
const routeTableRewrittenHint = "對照表的寫法改了，要同步這個測試"

// routeTableStartPattern 比對路由對照表開頭的那一行：一開頭就是 _ROUTES (後面不能再接識別字的字元，所以 _ROUTES_OTHER 不算)，而且以 { 結尾 (結尾可以有空白)。
// 型別標註與等號怎麼寫都可以，例如「_ROUTES: dict[str, _RouteHandler] = {」。
var routeTableStartPattern = regexp.MustCompile(`^_ROUTES\b.*\{\s*$`)

// routeTableEntryPattern 比對路由對照表裡「"<路由鍵>": <處理函式名稱>,」的那一行：
// 前面可以有縮排，路由鍵放在雙引號裡 (不含雙引號與反斜線)，處理函式是單純的識別字，後面一定要有逗號，行尾可以再接 # 開頭的註解。
// 第一個括號取出的就是路由鍵。
var routeTableEntryPattern = regexp.MustCompile(`^\s*"([^"\\]+)"\s*:\s*[A-Za-z_][A-Za-z0-9_]*\s*,\s*(#.*)?$`)

// readRouteTableKeys 讀 Python 路由檔的文字 source，取出 _ROUTES 路由對照表的全部路由鍵，依出現的順序回傳。
// path 只用在錯誤訊息，說明是哪一支檔案。
// 從開頭是 _ROUTES、以 { 結尾的那一行，讀到單獨一行 } 為止；區塊裡每一行只能是空白行、# 開頭的註解 (可以有縮排)，
// 或「"<路由鍵>": <處理函式名稱>,」(行尾可以接 # 註解) 三種之一。
// 找不到區塊、沒有以單獨一行 } 結束、區塊裡沒有任何路由鍵，或有一行不是上面三種 (例如拿常數當鍵) 時回傳錯誤，錯誤訊息說明檔案與讀不出來的行號。
// 這個函式不接 testing.T、也不讀檔，樣本測試可以直接用內嵌的字串檢查它。
func readRouteTableKeys(source, path string) ([]string, error) {
	lines := strings.Split(source, "\n")
	start := slices.IndexFunc(lines, routeTableStartPattern.MatchString)
	if start < 0 {
		return nil, fmt.Errorf("%s 找不到 _ROUTES 對照表 (開頭是 _ROUTES、結尾是 { 的那一行)：%s", path, routeTableRewrittenHint)
	}

	var keys []string
	for index := start + 1; index < len(lines); index++ {
		line := lines[index]
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.TrimRight(line, " \t\r") == "}":
			if len(keys) == 0 {
				return nil, fmt.Errorf("%s 第 %d 行開始的 _ROUTES 對照表裡沒有讀到任何路由鍵：%s", path, start+1, routeTableRewrittenHint)
			}
			return keys, nil
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			// 空白行與註解行不是路由鍵，略過。
		default:
			match := routeTableEntryPattern.FindStringSubmatch(line)
			if match == nil {
				return nil, fmt.Errorf("%s 第 %d 行讀不出對照表的鍵 (%q)，這一行只能是空白行、# 開頭的註解，或「\"路由鍵\": 處理函式名稱,」(行尾可以接 # 註解)：%s", path, index+1, trimmed, routeTableRewrittenHint)
			}
			keys = append(keys, match[1])
		}
	}
	return nil, fmt.Errorf("%s 第 %d 行開始的 _ROUTES 對照表沒有以單獨一行 } 結束：%s", path, start+1, routeTableRewrittenHint)
}

// readRouteTableFile 讀 relativePath (以 repo 根目錄起算) 這支 Python 路由檔，回傳它的 _ROUTES 對照表的路由鍵；
// 找不到檔案、讀不了或讀不出對照表時讓測試立刻失敗。
func readRouteTableFile(t *testing.T, relativePath string) []string {
	t.Helper()
	path, err := contract.RepoPath(relativePath)
	if err != nil {
		t.Fatalf("找不到 %s 的位置：%v", relativePath, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取 %s 失敗：%v", relativePath, err)
	}
	keys, err := readRouteTableKeys(string(data), relativePath)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// routeTableService 是一個用路由鍵 (routeKey) 分派請求的 Python 服務：它的函式 ARN 匯出名稱，以及它的路由對照表在哪一支檔案。
type routeTableService struct {
	// Name 是服務的中文名稱，只用在失敗訊息。
	Name string
	// Export 是這個服務的函式 ARN 匯出名稱，接在「<環境>-」之後；整合匯入它的路由，就是要交給這個服務處理的路由。
	Export string
	// Source 是這個服務的 Python 路由檔，以 repo 根目錄起算的路徑 (見 paths.go)，檔案裡的 _ROUTES 是它的路由對照表。
	Source string
}

// routeTableServices 是要和模板比對的服務：任務服務與打包服務各一筆。
// AI 解析器 (GoFunctionArn) 不在裡面，原因寫在 TestAPIGatewayRoutesMatchServiceRouteTables；照片函式 (PythonFunctionArn) 不接任何路由，匯入它的路由會讓測試失敗。
var routeTableServices = []routeTableService{
	{"任務服務", jobServiceArnExport, JobServiceRoutesFile},
	{"打包服務", packagerArnExport, PackagerRoutesFile},
}

// integrationIDFromTarget 從路由化簡後的 Target 取出整合的邏輯名稱；Target 不是剛好「integrations/${整合名稱}」時回傳錯誤。
func integrationIDFromTarget(target string) (string, error) {
	integrationID, ok := strings.CutPrefix(target, "integrations/${")
	if ok {
		integrationID, ok = strings.CutSuffix(integrationID, "}")
	}
	if !ok || integrationID == "" {
		return "", fmt.Errorf("Target %q 不是「integrations/${整合名稱}」的寫法", target)
	}
	return integrationID, nil
}

// exportFromIntegrationURI 從整合化簡後的 IntegrationUri 取出匯入的函式 ARN 匯出名稱 (已去掉「<環境>-」前綴)；
// 不是剛好「Fn::ImportValue 加上 <環境>-<名稱>」的寫法時回傳錯誤。environment 是這個環境的名稱。
func exportFromIntegrationURI(value any, environment string) (string, error) {
	uri, isObject := value.(map[string]any)
	imported, isString := uri["Fn::ImportValue"].(string)
	if !isObject || len(uri) != 1 || !isString {
		return "", errors.New("IntegrationUri 不是「Fn::ImportValue 加上字串」的寫法")
	}
	exportName, hasEnvironment := strings.CutPrefix(imported, environment+"-")
	if !hasEnvironment || exportName == "" {
		return "", fmt.Errorf("IntegrationUri 匯入的名稱 %q 不是「%s-<名稱>」的寫法", imported, environment)
	}
	return exportName, nil
}

// readRouteImport 讀出路由 routeID 的路由鍵，以及它的整合匯入的函式 ARN 匯出名稱 (已去掉「<環境>-」前綴)，依序回傳這兩個字串與錯誤。
// environment 是這個環境的名稱 (Environment 參數的值)。
// 任何一步讀不出來都回傳錯誤，並說明是哪一步：路由的 RouteKey 不是字串、Target 不是「integrations/${整合名稱}」、
// 指向的整合不是這個環境實際建立的整合，或整合的 IntegrationUri 不是「Fn::ImportValue 加上 <環境>-<名稱>」的寫法。
func readRouteImport(view *environmentView, environment, routeID string) (string, string, error) {
	route, err := view.Properties(routeID)
	if err != nil {
		return "", "", err
	}
	routeKey, _ := route["RouteKey"].(string)
	if routeKey == "" {
		return "", "", errors.New("RouteKey 不是字串或是空的")
	}

	target, _ := route["Target"].(string)
	integrationID, err := integrationIDFromTarget(target)
	if err != nil {
		return "", "", err
	}
	if integration, found := view.Active[integrationID]; !found || integration.Type != integrationResourceType {
		return "", "", fmt.Errorf("Target %q 指向的 %s 不是這個環境實際建立的整合", target, integrationID)
	}

	integration, err := view.Properties(integrationID)
	if err != nil {
		return "", "", err
	}
	exportName, err := exportFromIntegrationURI(integration["IntegrationUri"], environment)
	if err != nil {
		return "", "", fmt.Errorf("整合 %s 的 %w", integrationID, err)
	}
	return routeKey, exportName, nil
}

// TestReadRouteTableKeys 用內嵌的 Python 文字確認 readRouteTableKeys 讀得出什麼、讀不出什麼：
// 一般寫法與帶行尾註解、空白行、註解行的寫法都要取出正確的路由鍵 (依出現順序)；
// 找不到區塊、區塊沒有鍵、沒有結束的 }、拿常數當鍵都要回傳錯誤，錯誤訊息要寫出檔案、行號 (讀不出來的那一行)，並提醒要同步這個測試。
func TestReadRouteTableKeys(t *testing.T) {
	// path 是假的檔案路徑，只用在讀取結果與失敗訊息裡標示來源。
	const path = "apps/backend/src/routes/sample.py"
	cases := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// source 是整支 Python 檔的文字。
		source string
		// wantKeys 是預期取出的路由鍵 (依出現順序)，預期讀取失敗的案例是 nil。
		wantKeys []string
		// wantError 是預期錯誤訊息要含有的片段，預期讀取成功的案例是空字串。
		wantError string
	}{
		{
			"一般寫法",
			`from typing import Any

# 打包服務的路由表
_ROUTES: dict[str, _RouteHandler] = {
    "POST /api/packages": _handle_package_create,
    "GET /api/packages/{package_id}": _handle_package_status,
}


def handle_http_event(event: dict, context: Any) -> dict:
    handler = _ROUTES.get(event.get("routeKey"))
    return handler(event, context)
`,
			[]string{"POST /api/packages", "GET /api/packages/{package_id}"},
			"",
		},
		{
			"鍵那一行有行尾註解",
			`_ROUTES: dict[str, _RouteHandler] = {
    "GET /api/jobs/{job_id}": _handle_job_status,  # 查任務狀態
}
`,
			[]string{"GET /api/jobs/{job_id}"},
			"",
		},
		{
			"區塊裡有空白行與註解行",
			`_ROUTES: dict[str, _RouteHandler] = {
    # 建立打包任務

    "POST /api/packages": _handle_package_create,
        # 縮排很深的註解也可以
    "GET /api/packages/{package_id}": _handle_package_status,

}
`,
			[]string{"POST /api/packages", "GET /api/packages/{package_id}"},
			"",
		},
		{
			"找不到對照表的區塊",
			`def handle_http_event(event, context):
    return _ROUTES.get(event.get("routeKey"))
`,
			nil,
			"找不到 _ROUTES 對照表",
		},
		{
			"對照表沒有任何鍵",
			`_ROUTES: dict[str, _RouteHandler] = {
    # 還沒有路由
}
`,
			nil,
			"第 1 行開始的 _ROUTES 對照表裡沒有讀到任何路由鍵",
		},
		{
			"以常數當鍵",
			`_ROUTES: dict[str, _RouteHandler] = {
    "GET /api/jobs/{job_id}": _handle_job_status,
    SOME_KEY: _handle_job_status,
}
`,
			nil,
			"第 3 行讀不出對照表的鍵",
		},
		{
			"項目拆成多行",
			`_ROUTES = {
    "GET /api/jobs/{job_id}": partial(
        _handle_job_status,
    ),
}
`,
			nil,
			"第 2 行讀不出對照表的鍵",
		},
		{
			"值是呼叫，不是單純的名稱",
			`_ROUTES = {
    "GET /api/jobs/{job_id}": functools.partial(_handle_job_status, name="job_id"),
}
`,
			nil,
			"第 2 行讀不出對照表的鍵",
		},
		{
			"結尾的 } 有縮排",
			`_ROUTES = {
    "GET /api/jobs/{job_id}": _handle_job_status,
    }
`,
			nil,
			"第 3 行讀不出對照表的鍵",
		},
		{
			"只有名稱相近的 _ROUTES_OTHER",
			`_ROUTES_OTHER = {
    "GET /api/other": _handle_other,
}
`,
			nil,
			"找不到 _ROUTES 對照表",
		},
		{
			"前面有名稱相近的 _ROUTES_OTHER，只讀 _ROUTES",
			`_ROUTES_OTHER = {
    "GET /api/other": _handle_other,
}
_ROUTES = {
    "GET /api/jobs/{job_id}": _handle_job_status,
}
`,
			[]string{"GET /api/jobs/{job_id}"},
			"",
		},
		{
			"開頭那一行的結尾是全形空白，不算空白",
			"_ROUTES = {\u3000\n    \"GET /api/jobs/{job_id}\": _handle_job_status,\n}\n",
			nil,
			"找不到 _ROUTES 對照表",
		},
		{
			"沒有以單獨一行 } 結束",
			`_ROUTES: dict[str, _RouteHandler] = {
    "GET /api/jobs/{job_id}": _handle_job_status,
`,
			nil,
			"沒有以單獨一行 } 結束",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			keys, err := readRouteTableKeys(tc.source, path)
			if tc.wantError != "" {
				if err == nil {
					t.Fatalf("應該讀取失敗 (錯誤訊息要含有 %q)，實際取出的路由鍵是 %q", tc.wantError, keys)
				}
				for _, want := range []string{path, tc.wantError, routeTableRewrittenHint} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("錯誤訊息應該含有 %q，實際是：%v", want, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("應該讀得出路由鍵，實際失敗：%v", err)
			}
			if !slices.Equal(keys, tc.wantKeys) {
				t.Errorf("取出的路由鍵應為 %q，實際是 %q", tc.wantKeys, keys)
			}
		})
	}
}

// templateRoute 是模板在某個環境實際建立的一條路由，已讀出它接到哪個函式。
type templateRoute struct {
	// ID 是路由資源的邏輯名稱，只用在失敗訊息。
	ID string
	// RouteKey 是路由鍵，例如 GET /api/jobs/{job_id}。
	RouteKey string
	// Export 是整合匯入的函式 ARN 匯出名稱，已去掉「<環境>-」前綴。
	Export string
}

// routeTableProblems 比對模板的路由 routes 與各服務的路由對照表 tableKeys (鍵是函式 ARN 的匯出名稱，值是對照表的路由鍵)，
// 回傳找到的所有問題，每一則都是完整的失敗訊息；沒有問題時回傳空清單。environment 是環境名稱，只用在訊息。
// 檢查三件事：匯入的名稱必須是已知的三個函式 ARN 匯出之一、每個要比對的服務至少有一條路由 (否則比對會空轉)、
// 接到服務的每個路由鍵都在它的對照表裡 (對照表多出來的鍵允許)。
func routeTableProblems(environment string, routes []templateRoute, tableKeys map[string][]string) []string {
	var problems []string
	routeKeysByExport := make(map[string][]string)
	for _, route := range routes {
		known := slices.ContainsFunc(routeTableServices, func(service routeTableService) bool { return service.Export == route.Export })
		switch {
		case route.Export == goArnExport:
			// AI 解析器 (Go 函式) 的路由由 apps/backend-go/infra_contract_test.go 比對，這裡不重複檢查。
		case route.Export == pythonArnExport:
			problems = append(problems, fmt.Sprintf("環境 %s：路由 %s 匯入了照片函式的 %s：照片函式不接任何 API 路由，路由不能匯入它", environment, route.ID, pythonArnExport))
		case !known:
			problems = append(problems, fmt.Sprintf("環境 %s：路由 %s 匯入的名稱是 %s，不是已知的三個函式 ARN 匯出 (%s、%s、%s) 之一：新函式的路由要決定納不納入對照表比對，納入就在 routeTableServices 加一筆，不納入就在 routeTableProblems 的 switch 寫明原因", environment, route.ID, route.Export, goArnExport, jobServiceArnExport, packagerArnExport))
		default:
			routeKeysByExport[route.Export] = append(routeKeysByExport[route.Export], route.RouteKey)
		}
	}

	for _, service := range routeTableServices {
		// 不是空轉的檢查：每個要比對的服務在這個環境都至少要有一條路由，否則整合的寫法一變、某個服務的路由全部被歸到別的類別時，比對會直接通過而看不出來；
		// 若某個服務的路由真的全部從模板移除了，要一併更新 routeTableServices。
		if len(routeKeysByExport[service.Export]) == 0 {
			problems = append(problems, fmt.Sprintf("環境 %s：模板裡沒有任何一條路由接到%s (匯入 %s-%s)，比對會空轉：若這個服務的路由真的全部移除了，要一併更新 routeTableServices", environment, service.Name, environment, service.Export))
			continue
		}
		var missing []string
		for _, routeKey := range routeKeysByExport[service.Export] {
			if !slices.Contains(tableKeys[service.Export], routeKey) {
				missing = append(missing, routeKey)
			}
		}
		if len(missing) == 0 {
			continue
		}
		slices.Sort(missing)
		missing = slices.Compact(missing)
		problems = append(problems, fmt.Sprintf("環境 %s：%s 的路由對照表 (%s 的 _ROUTES) 缺少模板已經接過來的路由鍵 %q：新增路由要先合併後端 (在對照表加上路由鍵與處理函式)、再合併平台 (在模板加上路由)，移除路由則是先合併平台、再合併後端", environment, service.Name, service.Source, missing))
	}
	return problems
}

// TestRouteTableProblems 以固定的路由與對照表確認 routeTableProblems 抓得到每一種問題，沒有問題時不回報。
// 真實模板與對照表都正確時，這些分支不會執行到，所以要用固定案例確認。
func TestRouteTableProblems(t *testing.T) {
	// 兩個服務的對照表：任務服務多一個模板還沒接的鍵，允許
	tableKeys := map[string][]string{
		jobServiceArnExport: {"GET /api/jobs/{job_id}", "GET /api/new"},
		packagerArnExport:   {"POST /api/packages"},
	}
	// 三條正確的路由：任務服務、打包服務與 AI 解析器各一條
	job := templateRoute{"JobRoute", "GET /api/jobs/{job_id}", jobServiceArnExport}
	packager := templateRoute{"PackageRoute", "POST /api/packages", packagerArnExport}
	ai := templateRoute{"AiRoute", "POST /api/ai", goArnExport}
	cases := []struct {
		// name 是案例的說明，也是子測試的名稱。
		name string
		// routes 是模板實際建立的路由。
		routes []templateRoute
		// want 是每一則問題依序要含有的文字，外層一項對一則；nil 代表沒有問題。
		want [][]string
	}{
		{"全部正確，對照表多的鍵允許", []templateRoute{job, packager, ai}, nil},
		{
			"對照表缺少路由鍵",
			[]templateRoute{job, packager, {"RenamedRoute", "POST /api/packs", packagerArnExport}},
			[][]string{{"打包服務", PackagerRoutesFile, `["POST /api/packs"]`}},
		},
		{
			"匯入不認得的名稱",
			[]templateRoute{job, packager, {"NewRoute", "GET /api/x", "NewFunctionArn"}},
			[][]string{{"NewRoute", "NewFunctionArn", "不是已知的三個函式 ARN 匯出"}},
		},
		{
			"匯入照片函式",
			[]templateRoute{job, packager, {"PhotoRoute", "GET /api/x", pythonArnExport}},
			[][]string{{"PhotoRoute", pythonArnExport, "不接任何 API 路由"}},
		},
		{"打包服務沒有任何路由", []templateRoute{job, ai}, [][]string{{"打包服務", "比對會空轉"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problems := routeTableProblems("test", tc.routes, tableKeys)
			if len(problems) != len(tc.want) {
				t.Fatalf("應該回報 %d 個問題，實際是 %d 個：%q", len(tc.want), len(problems), problems)
			}
			for index, keywords := range tc.want {
				for _, keyword := range keywords {
					if !strings.Contains(problems[index], keyword) {
						t.Errorf("第 %d 個問題應該含有 %q，實際是：%s", index+1, keyword, problems[index])
					}
				}
			}
			// 只有照片函式的訊息才附「不接任何 API 路由」，其他名稱的訊息不能附，才不會讓人以為新函式就是照片函式
			if tc.name == "匯入不認得的名稱" && strings.Contains(problems[0], "不接任何 API 路由") {
				t.Errorf("不認得的名稱的訊息不能附照片函式的說明，實際是：%s", problems[0])
			}
		})
	}
}

// TestIntegrationIDFromTarget 確認只有「integrations/${整合名稱}」讀得出整合名稱，其他寫法都回傳錯誤。
func TestIntegrationIDFromTarget(t *testing.T) {
	if got, err := integrationIDFromTarget("integrations/${JobIntegration}"); err != nil || got != "JobIntegration" {
		t.Errorf("應該讀出 JobIntegration，實際是 %q (錯誤：%v)", got, err)
	}
	for _, target := range []string{"", "JobIntegration", "integrations/JobIntegration", "integrations/${JobIntegration", "integrations/${}", "authorizers/${JobIntegration}"} {
		if got, err := integrationIDFromTarget(target); err == nil {
			t.Errorf("Target %q 應該讀不出整合名稱，實際讀出 %q", target, got)
		}
	}
}

// TestExportFromIntegrationURI 確認只有「Fn::ImportValue 加上 <環境>-<名稱>」讀得出匯出名稱，其他寫法都回傳錯誤。
func TestExportFromIntegrationURI(t *testing.T) {
	valid := map[string]any{"Fn::ImportValue": "test-" + jobServiceArnExport}
	if got, err := exportFromIntegrationURI(valid, "test"); err != nil || got != jobServiceArnExport {
		t.Errorf("應該讀出 %s，實際是 %q (錯誤：%v)", jobServiceArnExport, got, err)
	}
	invalid := map[string]any{
		"直接寫 ARN": "arn:aws:lambda:ap-northeast-1::function:job-service",
		"別的環境":    map[string]any{"Fn::ImportValue": "prod-" + jobServiceArnExport},
		"沒有名稱":    map[string]any{"Fn::ImportValue": "test-"},
		"匯入的不是字串": map[string]any{"Fn::ImportValue": 1},
		"多了別的鍵":   map[string]any{"Fn::ImportValue": "test-" + jobServiceArnExport, "Extra": "x"},
		"沒有給任何值":  nil,
	}
	for name, value := range invalid {
		if got, err := exportFromIntegrationURI(value, "test"); err == nil {
			t.Errorf("案例「%s」應該讀不出匯出名稱，實際讀出 %q", name, got)
		}
	}
}

// spectra-scenario: infrastructure-environments / Reject a template route that the service route table does not handle
// spectra-scenario: infrastructure-environments / Accept matching templates and route tables / Route tables compared per service
// spectra-scenario: infrastructure-environments / Reject a template route that imports an unknown function export
//
// TestAPIGatewayRoutesMatchServiceRouteTables 對測試與正式兩個環境，確認模板裡接到任務服務與打包服務的每條路由，路由鍵都在該服務的 Python 路由對照表裡：
// 先讀兩支路由檔 (見 routeTableServices) 的 _ROUTES 區塊，再逐一檢查模板在這個環境實際建立的每條路由。
// 每條路由都必須讀得出 RouteKey，以及 Target 指向的整合；整合的 IntegrationUri 必須是 Fn::ImportValue 加上「<環境>-<名稱>」，
// 而且名稱必須是三個已知的函式 ARN 匯出 (任務服務、打包服務與 AI 解析器) 之一：讀不出來，或匯入其他名稱 (模板新增了別的函式)，都算失敗，提醒要決定新函式要不要納入比對。
// 照片函式 (PythonFunctionArn) 不接任何 API 路由，匯入它和匯入其他不認得的名稱一樣算失敗。
// 匯入任務服務或打包服務匯出名稱的路由，路由鍵必須在對應那支檔案的對照表裡；對照表多出來的路由鍵允許 (路由要先在後端加上、再讓平台接進來)。
func TestAPIGatewayRoutesMatchServiceRouteTables(t *testing.T) {
	tableKeys := make(map[string][]string, len(routeTableServices))
	for _, service := range routeTableServices {
		tableKeys[service.Export] = readRouteTableFile(t, service.Source)
	}

	for _, stack := range apiGatewayStacks {
		t.Run(stack, func(t *testing.T) {
			view := loadAPIGateway(t, stack, nil)
			environment := view.Effective["Environment"]
			if environment == "" {
				t.Fatalf("%s 的參數檔與模板預設值都沒有給 Environment 參數的值，無法判斷整合匯入的名稱帶哪個環境前綴", stack)
			}

			var routes []templateRoute
			for _, routeID := range slices.Sorted(maps.Keys(view.Active)) {
				if view.Active[routeID].Type != routeResourceType {
					continue
				}
				routeKey, exportName, err := readRouteImport(view, environment, routeID)
				if err != nil {
					t.Errorf("環境 %s：路由 %s 讀不出它接到哪個函式 (%v)：新函式的路由要決定納不納入對照表比對，路由要照既有寫法 (RouteKey、Target 指向整合、IntegrationUri 匯入「%s-<名稱>」)", environment, routeID, err, environment)
					continue
				}
				routes = append(routes, templateRoute{routeID, routeKey, exportName})
			}
			for _, problem := range routeTableProblems(environment, routes, tableKeys) {
				t.Error(problem)
			}
		})
	}
}
