## MODIFIED Requirements

### Requirement: Python accepts regular extraction jobs asynchronously

The rules in this requirement SHALL apply only to a request whose body passes the request body check of the `backend-api-routes` requirement "The photo function rejects malformed request bodies"; a request whose body fails that check SHALL receive that requirement's HTTP 400 instead, including a request whose `action` would otherwise be unknown. The `/api/photos` endpoint SHALL treat a request without `action`, or with `action: "download"`, as an extraction submission. When `blog_url` is present, Python SHALL store a new job at `jobs/{job_id}/{job_id}_results.json` with `job_id`, `status: "processing"`, the `blog_url`, `result: null`, and `created_at` in UTC Unix seconds, and SHALL store it before invoking the worker. Python SHALL then invoke its own function at the invoked function ARN with `InvocationType: "Event"` and the payload `{"_async_worker": true, "_worker_type": "photos", "job_id": <job_id>, "blog_url": <blog_url>}`, and SHALL return HTTP 202 with `job_id` and `status: "processing"`. A submission without `blog_url` SHALL return HTTP 400 with `{"error": "缺少 blog_url 參數"}` and SHALL NOT write to S3 or invoke a worker. A request with an `action` outside `download`, `status`, `package`, and `package_status` SHALL return HTTP 400 with `{"error": "未知的 action: <action>"}`.

#### Scenario: Submit a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"blog_url": "https://blog.naver.com/user/1"}` to `/api/photos`
- **THEN** the response is HTTP 202 with a new `job_id` and `status: "processing"`, the job document at `jobs/{job_id}/{job_id}_results.json` has `status: "processing"` and `result: null`, the document is written before the invocation, and the function is invoked once with `InvocationType: "Event"` and the `photos` worker payload for that job

#### Scenario: Reject a submission without a blog URL

- **GIVEN** an empty photo bucket
- **WHEN** a client posts `{"action": "download"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "缺少 blog_url 參數"}`, nothing is written to S3, and no worker is invoked

#### Scenario: Reject an unknown action

- **GIVEN** any stored jobs
- **WHEN** a client posts `{"action": "zip"}` to `/api/photos`
- **THEN** the response is HTTP 400 with `{"error": "未知的 action: zip"}`
