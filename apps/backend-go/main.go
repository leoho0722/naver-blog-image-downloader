package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"
	lambdaruntime "github.com/aws/aws-lambda-go/lambda"
	"github.com/aws/aws-sdk-go-v2/config"
	lambdaapi "github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// lambdaHandler 是 Lambda 的單一入口：同一個函式同時處理 API Gateway 的提交請求，
// 以及提交入口派送給自己的背景 worker 事件。
type lambdaHandler struct {
	// submitter 是提交入口，處理 API Gateway 的提交請求；nil 代表尚未設定 (例如初始化失敗)，提交請求會回 503。
	submitter *Submitter
	// worker 是背景 worker，處理提交入口派送給自己的背景事件；nil 代表尚未設定，背景事件會回傳 ErrParserUnavailable。
	worker *Worker
}

// Handle 依事件內容分流：帶有 _worker_type 的是背景 worker 事件，交給 worker 處理；
// 其他視為 API Gateway HTTP API v2 請求，交給提交入口。
// 對應的元件沒有設定時：提交請求回 503，worker 事件回傳 ErrParserUnavailable。
func (h *lambdaHandler) Handle(ctx context.Context, raw json.RawMessage) (any, error) {
	event, isWorker, err := workerEventFromJSON(raw)
	if err != nil {
		return nil, errors.New("Lambda 事件格式錯誤")
	}
	if isWorker {
		if h == nil || h.worker == nil {
			return nil, ErrParserUnavailable
		}
		return nil, h.worker.Handle(ctx, event)
	}
	if h == nil || h.submitter == nil {
		return errorResponse(503, serviceBusyMessage), nil
	}
	var request events.APIGatewayV2HTTPRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return errorResponse(400, requestFormatMessage), nil
	}
	return h.submitter.Handle(ctx, request), nil
}

// newRuntimeHandler 讀取環境變數並建立正式環境的處理器：必須設定 JOB_SERVICE_FUNCTION_NAME (提交入口與背景 worker 都經任務服務存取任務)
// 與 S3_BUCKET_NAME (S3 任務儲存已經沒有使用者，設定與儲存的移除另外處理，這裡暫時仍要求並檢查它)，
// 任何一個沒有設定都回傳錯誤，由 main 改以空的處理器啟動；
// AWS 憑證使用 Lambda 執行角色的預設憑證鏈；接著建立任務服務客戶端、Lambda 派送器與 worker (含 AI 解析器，
// 讀取 secret 暫時失敗時由 worker 在冷卻時間過後自行重讀，不必重新啟動 Lambda)。
func newRuntimeHandler(ctx context.Context) (*lambdaHandler, error) {
	jobServiceFunctionName := strings.TrimSpace(os.Getenv(jobServiceFunctionEnvName))
	if jobServiceFunctionName == "" {
		return nil, ErrJobServiceFunctionRequired
	}
	bucket := strings.TrimSpace(os.Getenv("S3_BUCKET_NAME"))
	if bucket == "" {
		return nil, ErrS3BucketRequired
	}
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := NewS3JobStore(s3.NewFromConfig(awsConfig), bucket); err != nil {
		return nil, err
	}
	lambdaClient := lambdaapi.NewFromConfig(awsConfig)
	jobService, err := NewLambdaJobServiceClient(lambdaClient, jobServiceFunctionName)
	if err != nil {
		return nil, err
	}
	dispatcher := NewLambdaDispatcher(lambdaClient)
	clock := systemClock{}
	return assembleHandler(jobService, dispatcher, NewProductionWorker(jobService, clock)), nil
}

// assembleHandler 把提交入口與背景 worker 接在一起。
// 提交入口直接以 worker 的解析器狀態判斷能否受理，兩邊看到同一份解析器狀態：
// 解析器設定有誤、或讀取 secret 暫時失敗還沒恢復時，提交入口回 503，不建立任務也不派送。
// 提交入口的就緒檢查也會在冷卻時間過後觸發重讀 secret，讀取恢復後就能重新受理。
// 提交入口與 worker 各自持有任務服務客戶端，同一個客戶端可以同時交給兩邊。
func assembleHandler(jobService JobServiceClient, dispatcher BackgroundDispatcher, worker *Worker) *lambdaHandler {
	return &lambdaHandler{
		submitter: NewSubmitter(jobService, dispatcher, worker),
		worker:    worker,
	}
}

// main 啟動 Lambda。初始化失敗時只記錄原因，並以空的處理器啟動：
// 之後每個提交請求都回 503，而不是讓函式反覆啟動失敗。
func main() {
	handler, err := newRuntimeHandler(context.Background())
	if err != nil {
		log.Printf("Lambda 初始化失敗：%v", err)
		handler = &lambdaHandler{}
	}
	lambdaruntime.Start(handler.Handle)
}
