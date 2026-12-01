## MODIFIED Requirements

### Requirement: Package action accepts job_id and optional indices

The `/api/photos` endpoint SHALL accept `action: "package"` requests with a `job_id` (required) and an optional `indices` array of integers. When `indices` is omitted, all images from the original job SHALL be packaged. The endpoint SHALL return HTTP 202 with a `package_id` and `status: "processing"` for a new package job. In the test environment, both completed Go extraction jobs and completed Python extraction jobs SHALL be eligible for this same packaging action. Selection indexes SHALL refer to the published `image_urls` order of the supplied job. Python SHALL check that an AI job has a stored `completed` status before cache lookup, dispatch, or worker downloads. The package action SHALL reject an AI job without persisted completion with HTTP 409. The rejection message SHALL state that extraction failed for a `failed` job and that extraction is still running for a `processing` job, and the package worker SHALL record the same distinction. When an AI job document has malformed AI fields, such as an `expires_at` that cannot be parsed, the package action SHALL return HTTP 500 with an `error` message and no package status, the package worker SHALL mark the package as failed with an `error` message, and neither condition SHALL escape as an unhandled Lambda error.

#### Scenario: Package all images from a completed job

- **WHEN** client sends `{ "action": "package", "job_id": "<valid-job-id>" }` and the job status is "completed"
- **THEN** the system returns HTTP 202 with `{ "package_id": "<uuid>", "status": "processing" }`

#### Scenario: Package selected images by indices

- **WHEN** client sends `{ "action": "package", "job_id": "<valid-job-id>", "indices": [0, 2, 4] }`
- **THEN** the system packages only the images at positions 0, 2, and 4 from the job's `image_urls` array

#### Scenario: Package request with invalid job_id

- **WHEN** client sends `{ "action": "package", "job_id": "<non-existent-id>" }`
- **THEN** the system returns HTTP 404 with `{ "error": "任務不存在" }`

#### Scenario: Package request with missing job_id

- **WHEN** client sends `{ "action": "package" }`
- **THEN** the system returns HTTP 400 with `{ "error": "缺少 job_id 參數" }`

#### Scenario: Download the first and third photos of a completed Go job

- **GIVEN** a completed Go job in the test environment publishes an ordered list of 10 valid article photos
- **WHEN** the client requests its first and third photos using `indices: [0, 2]` and polls the package to completion
- **THEN** the existing package interface returns an S3 pre-signed URL whose ZIP contains exactly the first and third photos from the published list

#### Scenario: Reject packaging for an incomplete AI job

- **GIVEN** an AI extraction job has a persisted `processing` or `failed` status
- **WHEN** a client requests a ZIP for the job
- **THEN** the package action returns HTTP 409 with a message for that status, without returning a cached package or starting a package worker

##### Example: Rejection message by AI job status

| Persisted status | HTTP status | `error` |
| --- | --- | --- |
| `processing` | 409 | `AI 解析尚未完成，請稍後再試。` |
| `failed` | 409 | `AI 解析已失敗，無法打包，請重新提交文章。` |

#### Scenario: Report malformed AI job data when packaging

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client requests a ZIP for the job, or a package worker receives that job
- **THEN** the package action returns HTTP 500 with an `error` message and no package status, and the package worker marks the package as failed with an `error` message

## ADDED Requirements

### Requirement: Python validates downloads from AI extraction jobs

For a Go extraction job, Python SHALL validate each selected image URL and every redirect destination against the approved HTTPS image hosts before fetching it. Each downloaded photo SHALL have a safe, unique file name in the ZIP. The file name SHALL keep Unicode letters, digits, `_`, `.`, and `-` from the decoded source file name and SHALL replace every other character with `_`. A source name that is empty, `.`, `..`, undecodable, or contains a path separator or control character SHALL become `photo_<position>.jpg`, where `<position>` is the photo's 1-based position in the job's published `image_urls`. The file name SHALL be at most 255 UTF-8 bytes and truncation SHALL NOT split a multi-byte character. Existing package status and partial-download behavior SHALL apply.

#### Scenario: Reject an image URL or redirect outside the approved hosts

- **GIVEN** an AI extraction result includes a URL outside the approved hosts or a URL that redirects outside the approved hosts
- **WHEN** the Python worker packages that job
- **THEN** the worker does not issue a download to the disallowed destination and counts that photo as a failed download

#### Scenario: Preserve distinct photos with the same source file name

- **GIVEN** two verified selected photos come from distinct image URLs whose file names match
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP contains both photos as separately named file entries

#### Scenario: Keep a Korean source file name

- **GIVEN** a verified photo URL whose path ends with a percent-encoded Korean file name
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry uses the decoded Korean file name

##### Example: Decode a Korean file name

- **GIVEN** the selected image URL path ends with `%EC%82%AC%EC%A7%84_1.jpg`
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry is named `사진_1.jpg`

#### Scenario: Truncate a long Unicode file name by bytes

- **GIVEN** a verified photo URL whose decoded file name has a stem of 100 Korean characters and the extension `.jpg`
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry name is valid UTF-8, ends with `.jpg`, and is at most 255 bytes

#### Scenario: Name an undecodable photo by its album position

- **GIVEN** a client selects `indices: [0, 2]` and the third photo's source file name cannot be decoded
- **WHEN** the Python worker creates the ZIP
- **THEN** the ZIP entry for that photo is named `photo_3.jpg`
