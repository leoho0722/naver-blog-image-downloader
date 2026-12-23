package main

// 這個檔案定義提交照片任務被拒絕（HTTP 400）時的錯誤代碼。
// 代碼會出現在回應訊息的「（錯誤代碼：N）」與 submit_rejected 紀錄裡，所以已經發布的數值不能改，也不能改成別的意思。
// 代碼表與判斷順序以 photo-jobs spec 為準；contracts/job/submission_request_errors.json 是 Go 與 Python 兩個後端的測試共用的機器可讀版本，
// 名稱、數值與說明都要和它逐一相同。
// 每個常數都明寫型別與整數字面值、不用 iota，測試會直接讀這些字面值來比對共用檔。

// SubmissionRequestErrorCode 是提交照片任務被拒絕（HTTP 400）時的錯誤代碼，底層是整數，數值就是寫在回應與紀錄裡的代碼。
type SubmissionRequestErrorCode int

// 代碼依十位數分組：200x 是請求本文、201x 是 JSON 內容、202x 是文章網址、203x 是 Idempotency-Key、204x 是事件。
// 每組都留了空號，之後新增代碼時不必改動既有的數值。
const (
	// SubmissionRequestErrorCodeBodyMissing 代表請求沒有本文，或本文是空的。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBodyMissing SubmissionRequestErrorCode = 2001
	// SubmissionRequestErrorCodeBodyTooLarge 代表請求本文超過 16384 位元組（約 16 KiB），太大所以不處理。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBodyTooLarge SubmissionRequestErrorCode = 2002
	// SubmissionRequestErrorCodeBodyBase64Unusable 代表請求本文是以 base64 編碼送來的，但無法使用。兩邊都會產生，但條件不同：Go 是 base64 解不開才產生；Python 是只要標成 base64 就產生。
	SubmissionRequestErrorCodeBodyBase64Unusable SubmissionRequestErrorCode = 2003
	// SubmissionRequestErrorCodeBodyNotJSON 代表請求本文不是合法的 JSON，例如括號或引號沒有成對。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBodyNotJSON SubmissionRequestErrorCode = 2011
	// SubmissionRequestErrorCodeBodyTrailingData 代表 JSON 後面還有多餘的資料，例如 JSON 結束之後又接了其他文字。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBodyTrailingData SubmissionRequestErrorCode = 2012
	// SubmissionRequestErrorCodeBodyNotObject 代表請求本文最外層不是 JSON 物件（大括號包起來的那種），例如是陣列、字串、數字或 null。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBodyNotObject SubmissionRequestErrorCode = 2013
	// SubmissionRequestErrorCodeMemberNameRepeated 代表同一個 JSON 物件裡有兩個以上相同名稱的成員。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeMemberNameRepeated SubmissionRequestErrorCode = 2014
	// SubmissionRequestErrorCodeMemberNotAllowed 代表 JSON 物件裡有 blog_url 以外的成員。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeMemberNotAllowed SubmissionRequestErrorCode = 2015
	// SubmissionRequestErrorCodeBlogURLNotString 代表 blog_url 的值既不是字串，也不是 null。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBlogURLNotString SubmissionRequestErrorCode = 2016
	// SubmissionRequestErrorCodeTextNotEncodable 代表請求本文含有無法以 UTF-8 表示的文字，例如殘缺不全、只剩半個的字元。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeTextNotEncodable SubmissionRequestErrorCode = 2017
	// SubmissionRequestErrorCodeBlogURLMissing 代表沒有帶文章網址：物件裡沒有 blog_url，或它的值是 null。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBlogURLMissing SubmissionRequestErrorCode = 2021
	// SubmissionRequestErrorCodeBlogURLInvalid 代表有帶文章網址，但它不是單篇 Naver 部落格文章的網址，例如空字串，或只是部落格首頁。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeBlogURLInvalid SubmissionRequestErrorCode = 2022
	// SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated 代表 Idempotency-Key 標頭沒有剛好一個：完全沒帶，或同一個標頭帶了兩次。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated SubmissionRequestErrorCode = 2031
	// SubmissionRequestErrorCodeIdempotencyKeyNotUUID 代表 Idempotency-Key 標頭有帶，但內容不是標準寫法的 UUID，例如格式錯誤或版本號不合規定。Go 與 Python 兩邊都會產生。
	SubmissionRequestErrorCodeIdempotencyKeyNotUUID SubmissionRequestErrorCode = 2032
	// SubmissionRequestErrorCodeEventVersionUnsupported 代表 API Gateway 傳來的事件版本不是 2.0。只有 Go 會產生，Python 不檢查事件版本。
	SubmissionRequestErrorCodeEventVersionUnsupported SubmissionRequestErrorCode = 2041
	// SubmissionRequestErrorCodeEventUnreadable 代表事件讀不成 API Gateway 的請求格式，例如標頭不是物件；經 API Gateway 不會發生，只有直接呼叫函式才會。只有 Go 會產生。
	SubmissionRequestErrorCodeEventUnreadable SubmissionRequestErrorCode = 2042
)

// unknownSubmissionRequestErrorMeaning 是查不到代碼時回傳的說明，例如數值沒有定義（像 2000 或 1001），或是零值。
const unknownSubmissionRequestErrorMeaning = "未知的錯誤代碼"

// submissionRequestErrorMeanings 是代碼的說明對照表，鍵是代碼、值是說明文字；說明文字要和共用檔的 meaning 逐字相同。
var submissionRequestErrorMeanings = map[SubmissionRequestErrorCode]string{
	SubmissionRequestErrorCodeBodyMissing:                     "沒有請求本文，或本文是空的",
	SubmissionRequestErrorCodeBodyTooLarge:                    "請求本文超過 16384 位元組",
	SubmissionRequestErrorCodeBodyBase64Unusable:              "請求本文以 base64 送來，無法使用",
	SubmissionRequestErrorCodeBodyNotJSON:                     "請求本文不是合法的 JSON",
	SubmissionRequestErrorCodeBodyTrailingData:                "JSON 後面還有多餘的資料",
	SubmissionRequestErrorCodeBodyNotObject:                   "請求本文最外層不是 JSON 物件",
	SubmissionRequestErrorCodeMemberNameRepeated:              "同一個物件裡有重複的成員名稱",
	SubmissionRequestErrorCodeMemberNotAllowed:                "有 blog_url 以外的成員",
	SubmissionRequestErrorCodeBlogURLNotString:                "blog_url 不是字串也不是 null",
	SubmissionRequestErrorCodeTextNotEncodable:                "請求本文含有無法以 UTF-8 表示的文字",
	SubmissionRequestErrorCodeBlogURLMissing:                  "沒有帶文章網址",
	SubmissionRequestErrorCodeBlogURLInvalid:                  "文章網址不是單篇 Naver 部落格文章",
	SubmissionRequestErrorCodeIdempotencyKeyMissingOrRepeated: "沒有剛好一個 Idempotency-Key 標頭",
	SubmissionRequestErrorCodeIdempotencyKeyNotUUID:           "Idempotency-Key 不是標準寫法的 UUID",
	SubmissionRequestErrorCodeEventVersionUnsupported:         "API Gateway 的事件版本不是 2.0",
	SubmissionRequestErrorCodeEventUnreadable:                 "事件不是 API Gateway 的請求格式",
}

// SubmissionRequestErrorMeaning 回傳代碼的白話說明。查不到的數值（包括零值）回傳「未知的錯誤代碼」，不會當機。
func SubmissionRequestErrorMeaning(value SubmissionRequestErrorCode) string {
	meaning, found := submissionRequestErrorMeanings[value]
	if !found {
		return unknownSubmissionRequestErrorMeaning
	}
	return meaning
}
