package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

// 任務文件相關常數：任務存放的位置、大小上限、內容格式與三種狀態字串，沿用 Python 的既有寫法。
const (
	// jobKeyPrefix 是任務在 S3 儲存桶裡的最上層目錄名稱，所有任務文件都放在這個 jobs 目錄下。
	jobKeyPrefix = "jobs"
	// maxStoredJobBytes 是任務文件的大小上限 (1 MiB，單位是位元組)，超過就拒絕寫入與讀取，避免結果太大造成之後讀不回來。
	maxStoredJobBytes = 1 << 20
	// contentTypeJSON 是寫入任務文件時，S3 物件的內容類型，固定是 UTF-8 編碼的 JSON。
	contentTypeJSON = "application/json; charset=utf-8"
	// jobParserAI 是 AI 任務在 parser 欄位的標記，Python 靠它分辨任務來源。
	jobParserAI = "ai"
	// jobStatusProcessing 是任務的「處理中」狀態，代表任務已受理，但還沒有最後結果。
	jobStatusProcessing = "processing"
	// jobStatusCompleted 是任務的「已完成」狀態，代表解析成功，照片清單已保存在結果裡。
	jobStatusCompleted = "completed"
	// jobStatusFailed 是任務的「已失敗」狀態，代表解析失敗、派送被確定拒絕，或任務逾期，原因寫在結果的錯誤說明裡。
	jobStatusFailed = "failed"
)

// S3 任務儲存的錯誤種類，呼叫端用 errors.Is 判斷是哪一種。
var (
	// ErrS3BucketRequired 代表建立任務儲存時沒有提供儲存桶名稱 (只有空白也算沒有)。
	ErrS3BucketRequired = errors.New("必須設定 S3_BUCKET_NAME")
	// ErrS3ClientRequired 代表建立任務儲存時沒有提供 S3 用戶端。
	ErrS3ClientRequired = errors.New("必須提供 S3 用戶端")
	// ErrJobNotFound 代表 S3 上找不到指定的任務。
	ErrJobNotFound = errors.New("S3 任務不存在")
	// ErrJobAlreadyExists 代表建立任務時，S3 回報這個任務已存在 (同一把 Idempotency-Key 的任務已經建立過)。
	ErrJobAlreadyExists = errors.New("S3 任務已存在")
	// ErrWriteConflict 代表 S3 回報條件請求正在競爭，稍後重讀任務再試即可。
	ErrWriteConflict = errors.New("S3 條件寫入發生競爭")
	// ErrPrecondition 代表條件寫入帶的 ETag 已不符，也就是別人先改了任務，呼叫端應重讀後再決定。
	ErrPrecondition = errors.New("S3 條件寫入前提不成立")
	// ErrMissingETag 代表沒有可用的 ETag (S3 沒有回傳，或呼叫端沒有提供)，無法做之後的條件更新。
	ErrMissingETag = errors.New("S3 未回傳任務 ETag")
	// ErrStoredJobTooLarge 代表任務內容超過大小上限 (maxStoredJobBytes)，寫入前或讀取時發現都會回傳。
	ErrStoredJobTooLarge = errors.New("S3 任務內容超過允許大小")
)

// JobResult 使用 Python DownloadResult 的既有 JSON 欄位，是任務結束時保存的解析結果。
type JobResult struct {
	// TotalImages 是文章正文裡的照片總數。
	TotalImages int `json:"total_images"`
	// SuccessfulDownloads 是成功擷取的照片數量。
	SuccessfulDownloads int `json:"successful_downloads"`
	// FailureDownloads 是失敗的照片數量，例如無法驗證而被略過的照片。
	FailureDownloads int `json:"failure_downloads"`
	// ImageURLs 是成功擷取的照片網址，依正文中出現的順序排列；沒有照片時固定是空清單，不會是 nil。
	ImageURLs []string `json:"image_urls"`
	// Errors 是給使用者看的白話錯誤說明 (例如被略過的照片、解析失敗、逾時)；沒有錯誤時固定是空清單，不會是 nil。
	Errors []string `json:"errors"`
	// ElapsedTime 是這次解析花費的時間，單位是秒。
	ElapsedTime float64 `json:"elapsed_time"`
}

// Job 是 Go 與 Python 共用的 S3 任務文件。
type Job struct {
	// JobID 是任務 ID，直接使用提交時的 Idempotency-Key (小寫 UUID)。
	JobID string `json:"job_id"`
	// Status 是任務狀態，只會是 processing (處理中)、completed (已完成) 或 failed (已失敗)。
	Status string `json:"status"`
	// BlogURL 是正規化後的文章網址，格式是 https://blog.naver.com/{blogId}/{logNo}。
	BlogURL string `json:"blog_url"`
	// Result 是解析結果；nil (寫成 JSON 是 null) 代表還沒有結果，也就是任務仍在處理中。
	Result *JobResult `json:"result"`
	// CreatedAt 是任務建立時間，單位是 UTC Unix 秒。
	CreatedAt int64 `json:"created_at"`
	// UpdatedAt 是任務最後一次更新的時間，單位是 UTC Unix 秒；nil 代表任務建立後還沒有更新過，此時 JSON 會省略這個欄位。
	UpdatedAt *int64 `json:"updated_at,omitempty"`
	// Parser 是解析器標記，AI 任務固定是 jobParserAI ("ai")，Python 靠它分辨任務來源。
	Parser string `json:"parser"`
	// ExpiresAt 是任務期限，單位是 UTC Unix 秒；超過這個時間仍在處理中的任務會被改為 failed。
	ExpiresAt int64 `json:"expires_at"`
	// DispatchConfirmedAt 是背景派送被確認的時間，單位是 UTC Unix 秒；nil 代表尚未確認派送。
	DispatchConfirmedAt *int64 `json:"dispatch_confirmed_at"`
	// WorkerClaimedAt 是 worker 認領任務的時間，單位是 UTC Unix 秒；nil 代表還沒有 worker 認領，尚未開始解析。
	WorkerClaimedAt *int64 `json:"worker_claimed_at"`
}

// JobRepository 將 S3 操作隔離，讓提交與 worker 可用記憶體替身測試。
type JobRepository interface {
	// CreateIfAbsent 只在任務不存在時建立任務，並回傳新任務的 ETag；
	// 任務已存在回傳 ErrJobAlreadyExists，S3 回報正在競爭回傳 ErrWriteConflict。
	CreateIfAbsent(context.Context, Job) (string, error)
	// Get 讀回指定 ID 的任務與目前的 ETag，之後的條件更新要帶這個 ETag；任務不存在回傳 ErrJobNotFound。
	Get(context.Context, string) (Job, string, error)
	// UpdateIfMatch 只在儲存裡的 ETag 仍等於傳入的 ETag 時才覆寫任務；
	// ETag 已不符 (別人先改了任務) 回傳 ErrPrecondition，S3 回報正在競爭回傳 ErrWriteConflict，呼叫端應重讀任務後再決定。
	UpdateIfMatch(context.Context, Job, string) error
}

// s3API 是任務儲存需要的最小 S3 用戶端介面，只用到 PutObject 與 GetObject，測試可換成替身。
type s3API interface {
	// PutObject 寫入一個 S3 物件 (任務文件)，可帶 If-None-Match 或 If-Match 條件；條件不成立時回傳帶有 S3 錯誤代碼的錯誤。
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	// GetObject 讀取一個 S3 物件 (任務文件)，連同它的 ETag；找不到物件時回傳帶有 NoSuchKey 等 S3 錯誤代碼的錯誤。
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
}

// S3JobStore 只允許透過條件請求建立或更新任務。
type S3JobStore struct {
	// client 是呼叫 S3 的用戶端，抽成介面讓測試可以換成替身。
	client s3API
	// bucket 是存放任務文件的 S3 儲存桶名稱，已去除前後空白且不是空字串。
	bucket string
}

// NewS3JobStore 建立任務儲存。儲存桶名稱必須明確提供 (不使用預設儲存桶)，S3 用戶端也不可為空，否則回傳錯誤。
func NewS3JobStore(client s3API, bucket string) (*S3JobStore, error) {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return nil, ErrS3BucketRequired
	}
	if client == nil {
		return nil, ErrS3ClientRequired
	}
	return &S3JobStore{client: client, bucket: bucket}, nil
}

// CreateIfAbsent 只在任務不存在時才建立 (S3 If-None-Match: *)，並回傳新任務的 ETag。
// S3 會原子地判斷是否已存在，所以同一把 Idempotency-Key 同時送達多次，也只有一個請求能建立成功，
// 其餘會得到 ErrJobAlreadyExists。
func (s *S3JobStore) CreateIfAbsent(ctx context.Context, job Job) (string, error) {
	if err := validateAIJob(job); err != nil {
		return "", err
	}
	body, err := marshalStoredJob(job)
	if err != nil {
		return "", fmt.Errorf("編碼 S3 任務失敗：%w", err)
	}

	output, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(jobObjectKey(job.JobID)),
		Body:        bytes.NewReader(body),
		ContentType: aws.String(contentTypeJSON),
		IfNoneMatch: aws.String("*"),
	})
	if err != nil {
		return "", classifyS3CreateError(err)
	}
	if output == nil || output.ETag == nil || strings.TrimSpace(*output.ETag) == "" {
		return "", ErrMissingETag
	}
	return *output.ETag, nil
}

// Get 讀回任務與目前的 ETag，之後的條件更新要帶這個 ETag。任務 ID 必須是小寫 UUID；
// 找不到回傳 ErrJobNotFound，內容超過大小上限、格式或識別碼不符、缺少 ETag 也會回傳錯誤。
func (s *S3JobStore) Get(ctx context.Context, jobID string) (Job, string, error) {
	normalizedID, err := normalizeUUID(jobID)
	if err != nil || normalizedID != jobID {
		return Job{}, "", errors.New("S3 任務 ID 格式錯誤")
	}

	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(jobObjectKey(normalizedID)),
	})
	if err != nil {
		if isS3Code(err, "NoSuchKey", "NotFound", "404") {
			return Job{}, "", ErrJobNotFound
		}
		return Job{}, "", fmt.Errorf("讀取 S3 任務失敗：%w", err)
	}
	if output == nil || output.Body == nil {
		return Job{}, "", errors.New("S3 任務內容不存在")
	}
	defer output.Body.Close()

	body, err := io.ReadAll(io.LimitReader(output.Body, maxStoredJobBytes+1))
	if err != nil {
		return Job{}, "", fmt.Errorf("讀取 S3 任務內容失敗：%w", err)
	}
	if len(body) > maxStoredJobBytes {
		return Job{}, "", ErrStoredJobTooLarge
	}
	var job Job
	if err := json.Unmarshal(body, &job); err != nil {
		return Job{}, "", fmt.Errorf("解析 S3 任務內容失敗：%w", err)
	}
	if job.JobID != normalizedID || !validJobStatus(job.Status) {
		return Job{}, "", errors.New("S3 任務識別碼或狀態不符")
	}
	if output.ETag == nil || strings.TrimSpace(*output.ETag) == "" {
		return Job{}, "", ErrMissingETag
	}
	return job, *output.ETag, nil
}

// UpdateIfMatch 只在 S3 上的 ETag 仍等於傳入的 etag 時才覆寫任務 (S3 If-Match)，
// 避免兩個寫入者互相蓋掉對方的結果 (例如 worker 認領與狀態收斂同時發生)。
// ETag 不符時回傳 ErrPrecondition，呼叫端應重讀任務後再決定。
func (s *S3JobStore) UpdateIfMatch(ctx context.Context, job Job, etag string) error {
	if err := validateAIJob(job); err != nil {
		return err
	}
	if strings.TrimSpace(etag) == "" {
		return ErrMissingETag
	}
	body, err := marshalStoredJob(job)
	if err != nil {
		return fmt.Errorf("編碼 S3 任務失敗：%w", err)
	}
	_, err = s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(jobObjectKey(job.JobID)),
		Body:        bytes.NewReader(body),
		ContentType: aws.String(contentTypeJSON),
		IfMatch:     aws.String(etag),
	})
	if err != nil {
		return classifyS3UpdateError(err)
	}
	return nil
}

// marshalStoredJob 把任務編成 JSON，並在寫入前檢查大小上限，避免寫出之後讀不回來的文件。
func marshalStoredJob(job Job) ([]byte, error) {
	body, err := json.Marshal(job)
	if err != nil {
		return nil, err
	}
	if len(body) > maxStoredJobBytes {
		return nil, ErrStoredJobTooLarge
	}
	return body, nil
}

// validateAIJob 在寫入前檢查任務欄位 (任務 ID、狀態、parser 標記、已正規化的文章網址、建立與到期時間是否合理)，
// 不合格就拒絕寫入，避免寫壞 Go 與 Python 共用的 S3 文件。
func validateAIJob(job Job) error {
	jobID, err := normalizeUUID(job.JobID)
	if err != nil || jobID != job.JobID {
		return errors.New("S3 任務 ID 格式錯誤")
	}
	if !validJobStatus(job.Status) {
		return errors.New("S3 任務狀態格式錯誤")
	}
	if job.Parser != jobParserAI {
		return errors.New("S3 任務解析器格式錯誤")
	}
	normalizedURL, err := NormalizeBlogURL(job.BlogURL)
	if err != nil || normalizedURL != job.BlogURL {
		return errors.New("S3 任務文章網址格式錯誤")
	}
	if job.CreatedAt <= 0 || job.ExpiresAt <= job.CreatedAt {
		return errors.New("S3 任務期限格式錯誤")
	}
	return nil
}

// validJobStatus 判斷狀態字串是否為已知的三種狀態之一。
func validJobStatus(status string) bool {
	switch status {
	case jobStatusProcessing, jobStatusCompleted, jobStatusFailed:
		return true
	default:
		return false
	}
}

// jobObjectKey 回傳任務在 S3 的位置 jobs/{job_id}/{job_id}_results.json，沿用 Python 的格式，兩邊才能讀同一份文件。
func jobObjectKey(jobID string) string {
	return fmt.Sprintf("%s/%s/%s_results.json", jobKeyPrefix, jobID, jobID)
}

// classifyS3CreateError 把建立任務時的 S3 錯誤轉成可判斷的種類：
// PreconditionFailed 代表任務已存在，ConditionalRequestConflict 代表正在競爭；其他錯誤原樣包起來回報。
func classifyS3CreateError(err error) error {
	switch {
	case isS3Code(err, "PreconditionFailed"):
		return fmt.Errorf("%w: %s", ErrJobAlreadyExists, safeAPIErrorMessage(err))
	case isS3Code(err, "ConditionalRequestConflict"):
		return fmt.Errorf("%w: %s", ErrWriteConflict, safeAPIErrorMessage(err))
	default:
		return fmt.Errorf("S3 條件寫入失敗：%w", err)
	}
}

// classifyS3UpdateError 把更新任務時的 S3 錯誤轉成可判斷的種類：
// PreconditionFailed 代表 ETag 不符 (別人先改了任務)，ConditionalRequestConflict 代表正在競爭；其他錯誤原樣包起來回報。
func classifyS3UpdateError(err error) error {
	switch {
	case isS3Code(err, "PreconditionFailed"):
		return fmt.Errorf("%w: %s", ErrPrecondition, safeAPIErrorMessage(err))
	case isS3Code(err, "ConditionalRequestConflict"):
		return fmt.Errorf("%w: %s", ErrWriteConflict, safeAPIErrorMessage(err))
	default:
		return fmt.Errorf("S3 條件寫入失敗：%w", err)
	}
}

// isS3Code 判斷錯誤是否為指定的 S3 錯誤代碼之一，只看代碼，不看訊息文字。
func isS3Code(err error, codes ...string) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	for _, code := range codes {
		if apiErr.ErrorCode() == code {
			return true
		}
	}
	return false
}

// safeAPIErrorMessage 只取出 S3 的錯誤代碼放進錯誤訊息，不帶入 S3 回傳的完整訊息，讓錯誤訊息可以放心記錄。
func safeAPIErrorMessage(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return "未知 S3 錯誤"
}

// Clock 提供目前時間。抽成介面，讓測試可以固定或快轉時間，驗證 8 分鐘期限等和時間有關的行為。
type Clock interface {
	// Now 回傳目前時間。正式環境是系統的 UTC 時間，測試可以回傳固定或快轉後的時間。
	Now() time.Time
}

// systemClock 是正式環境使用的時鐘，回傳系統目前的 UTC 時間。
type systemClock struct{}

// Now 回傳系統目前的 UTC 時間。
func (systemClock) Now() time.Time {
	return time.Now().UTC()
}
