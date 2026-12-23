package contract

import "strings"

// ActionMatchesService 判斷 IAM 政策的動作 action 會不會涵蓋服務 service (例如 s3) 的任何動作。
// IAM 比對動作時不分大小寫，也接受 * 與 ? 兩種萬用字元，所以 S3:GetObject、s3*、s* 與單獨一個 * 都算涵蓋 s3。
// 含萬用字元時只比對第一個萬用字元之前的文字，寧可多報：這個函式用來確認「角色沒有某個服務的權限」，漏報才危險。
func ActionMatchesService(action, service string) bool {
	prefix := strings.ToLower(service) + ":"
	literal := strings.ToLower(action)
	if index := strings.IndexAny(literal, "*?"); index >= 0 {
		literal = literal[:index]
		if strings.HasPrefix(prefix, literal) {
			return true
		}
	}
	return strings.HasPrefix(literal, prefix)
}
