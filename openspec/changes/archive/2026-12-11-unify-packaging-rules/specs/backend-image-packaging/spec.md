## RENAMED Requirements

FROM: `### Requirement: Python validates downloads from AI extraction jobs`
TO: `### Requirement: Python validates downloads for every job`

FROM: `### Requirement: Regular jobs are packaged without a status check`
TO: `### Requirement: Package worker reports why a job cannot be packaged`

## MODIFIED Requirements

### Requirement: Package action accepts job_id and optional indices

The `/api/photos` endpoint SHALL accept `action: "package"` requests with a `job_id` (required) and an optional `indices` array of integers. When `indices` is omitted, all images from the original job SHALL be packaged. The endpoint SHALL return HTTP 202 with a `package_id` and `status: "processing"` for a new package job. In the test environment, both completed Go extraction jobs and completed Python extraction jobs SHALL be eligible for this same packaging action. Selection indexes SHALL refer to the published `image_urls` order of the supplied job. Python SHALL check that the job, whether an AI job or a regular job, has a stored `completed` status before cache lookup, dispatch, or worker downloads. The package action SHALL reject a job without persisted completion with HTTP 409. The rejection message SHALL depend on whether the job is an AI job, SHALL state that extraction failed for a `failed` job, and SHALL state that extraction is still running for any other status; the package worker SHALL record the same message when the job it receives is not completed. When an AI job document has malformed AI fields, such as an `expires_at` that cannot be parsed, the package action SHALL return HTTP 500 with an `error` message and no package status, the package worker SHALL mark the package as failed with an `error` message, and neither condition SHALL escape as an unhandled Lambda error. When `indices` is present but is not an array of integers, the package action SHALL return HTTP 400 with an `error` message and SHALL NOT create a package. The package worker SHALL ignore each index outside the range from `0` to `N - 1`, where `N` is the number of published images, including every negative index, and SHALL package the remaining images.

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

#### Scenario: Reject packaging for an incomplete job

- **GIVEN** an AI job or a regular job has the listed persisted status
- **WHEN** a client requests a ZIP for the job
- **THEN** the package action returns HTTP 409 with the listed message, without returning a cached package, creating a package, or starting a package worker

##### Example: Rejection message by job kind and status

| Job kind | Persisted status | HTTP status | `error` |
| --- | --- | --- | --- |
| AI | `processing` | 409 | `AI 解析尚未完成，請稍後再試。` |
| AI | `failed` | 409 | `AI 解析已失敗，無法打包，請重新提交文章。` |
| regular | `processing` | 409 | `照片擷取尚未完成，請稍後再試。` |
| regular | `failed` | 409 | `照片擷取已失敗，無法打包，請重新提交文章。` |

#### Scenario: Report malformed AI job data when packaging

- **GIVEN** an AI job document whose `expires_at` cannot be parsed
- **WHEN** a client requests a ZIP for the job, or a package worker receives that job
- **THEN** the package action returns HTTP 500 with an `error` message and no package status, and the package worker marks the package as failed with an `error` message

#### Scenario: Reject indices that are not integers

- **WHEN** a client sends `{ "action": "package", "job_id": "<valid-job-id>", "indices": [0, "2"] }`
- **THEN** the endpoint returns HTTP 400 with an `error` message and creates no package

#### Scenario: Skip indices outside the published range

- **GIVEN** a completed job with 3 published images
- **WHEN** the package worker processes `indices: [0, -100, 2, 7]`
- **THEN** the ZIP contains the first and third images and the package completes

#### Scenario: Skip negative indices

- **GIVEN** a completed job with 3 published images
- **WHEN** the package worker processes `indices: [-1, 1]`
- **THEN** the ZIP contains only the second image and the package completes

### Requirement: Python validates downloads for every job

For every job, whether an AI job or a regular job, Python SHALL validate each selected image URL and every redirect destination against the approved image hosts before requesting it. Python SHALL read the approved image hosts from the `IMAGE_HOSTS` environment variable as a comma-separated list. The list SHALL be non-empty, SHALL contain only hosts among `postfiles.pstatic.net`, `mblogthumb-phinf.pstatic.net`, and `blogfiles.pstatic.net`, and SHALL NOT repeat a host; when the variable is missing or invalid, the package worker SHALL mark the package `failed` with an `error` message without downloading any image. A URL or redirect destination SHALL be accepted only when it uses HTTPS, its host is an approved host, and it has no user information and no explicit port. Python SHALL follow at most 4 redirects for one photo and SHALL NOT request a destination that fails validation. A photo whose URL or redirect destination is rejected, or that needs more than 4 redirects, SHALL count as a failed download. When a URL or redirect destination can be parsed but fails this validation, Python SHALL write one JSON log line to standard output, regardless of debug mode, containing `event: "image_host_blocked"`, `package_id`, `job_id`, `parser` (`ai` or `regular`), `stage` (`url` or `redirect`), `scheme`, and `host`, and SHALL NOT include the user information, path, or query of the URL; the package log SHALL receive the same entry. Each downloaded photo SHALL have a safe, unique file name in the ZIP. The file name SHALL keep Unicode letters, digits, `_`, `.`, and `-` from the decoded source file name and SHALL replace every other character with `_`. A source name that is empty, `.`, `..`, undecodable, or contains a path separator or control character SHALL become `photo_<position>.jpg`, where `<position>` is the photo's 1-based position in the job's published `image_urls`. Leading and trailing `.`, `_`, and `-` SHALL be removed from the name before its extension, and a name whose extension is missing or is not 1 to 12 ASCII letters or digits SHALL end with `.jpg`. When a name repeats another name in the same ZIP without regard to letter case, or equals `images.zip`, the later photo SHALL receive `_2`, `_3`, and so on before its extension. The file name SHALL be at most 255 UTF-8 bytes and truncation SHALL NOT split a multi-byte character. Existing package status and partial-download behavior SHALL apply.

#### Scenario: Reject an image URL or redirect outside the approved hosts

- **GIVEN** a job result includes a URL outside the approved hosts or a URL that redirects outside the approved hosts
- **WHEN** the Python worker packages that job
- **THEN** the worker does not issue a request to the disallowed destination, counts that photo as a failed download, and writes one `image_host_blocked` log line for it

##### Example: Blocked destinations

| Job kind | Requested URL | Redirect `Location` | Logged `stage` | Logged `scheme` | Logged `host` |
| --- | --- | --- | --- | --- | --- |
| regular | `https://images.example/a.jpg` | none | `url` | `https` | `images.example` |
| regular | `http://postfiles.pstatic.net/a.jpg` | none | `url` | `http` | `postfiles.pstatic.net` |
| AI | `https://postfiles.pstatic.net/a.jpg` | `https://images.example/b.jpg` | `redirect` | `https` | `images.example` |

#### Scenario: Download photos from every approved host

- **GIVEN** `IMAGE_HOSTS` is `postfiles.pstatic.net,mblogthumb-phinf.pstatic.net,blogfiles.pstatic.net` and a stored completed regular job whose `image_urls` are the listed HTTPS URLs, none of which redirects
- **WHEN** the package worker packages them without `indices`
- **THEN** the worker requests each listed URL, the package becomes `completed` with `file_count` 3, and no `image_host_blocked` log line is written

##### Example: Approved image hosts

| Image URL |
| --- |
| `https://postfiles.pstatic.net/a/first.jpg?type=w3840` |
| `https://mblogthumb-phinf.pstatic.net/b/second.jpg?type=w3840` |
| `https://blogfiles.pstatic.net/c/third.gif?type=w3840` |

#### Scenario: Limit the number of redirects

- **GIVEN** a photo URL on an approved host that redirects the listed number of times, every destination being on an approved host
- **WHEN** the Python worker packages a regular job containing that photo
- **THEN** the photo has the listed outcome, and no request is issued after the fourth redirect

##### Example: Redirect count

| Redirects before the image | Outcome |
| --- | --- |
| 4 | downloaded |
| 5 | failed download |

#### Scenario: Fail the package when the approved hosts are not configured

- **GIVEN** `IMAGE_HOSTS` is missing, or lists a host other than `postfiles.pstatic.net`, `mblogthumb-phinf.pstatic.net`, and `blogfiles.pstatic.net`
- **WHEN** the Python worker packages a completed regular job
- **THEN** the package becomes `failed` with an `error` message and no image is requested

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

#### Scenario: Name regular-job photos in the ZIP

- **GIVEN** a stored completed regular job whose `image_urls` are the listed URLs, in the listed order
- **WHEN** the package worker packages them without `indices`
- **THEN** the ZIP entries carry the listed names

##### Example: regular-job ZIP entry names

| Image URL | ZIP entry name |
| --- | --- |
| `https://postfiles.pstatic.net/a/IMG%201234%20(1).jpg?type=w3840` | `IMG_1234__1.jpg` |
| `https://postfiles.pstatic.net/b/IMG%201234%20(1).jpg?type=w3840` | `IMG_1234__1_2.jpg` |
| `https://postfiles.pstatic.net/a/photo?type=w3840&ext=.png` | `photo.jpg` |
| `https://postfiles.pstatic.net/a/..%2F..%2Fx.jpg?type=w3840` | `photo_4.jpg` |

### Requirement: Package worker reports why a job cannot be packaged

The package worker SHALL decide from the stored job. It SHALL mark the package `failed` with `{"error": "原始任務不存在或無結果"}` when the job does not exist or is `completed` without a stored result, with the rejection message of the package action when the job is not `completed`, and with `{"error": "沒有可打包的圖片"}` when no image URL remains after applying `indices`; in each of these cases it SHALL NOT download any image or store a ZIP. When the package state document does not exist, the package worker SHALL NOT create it.

#### Scenario: Report why a job cannot be packaged

- **GIVEN** a stored `processing` package for the listed job state
- **WHEN** the package worker runs
- **THEN** the package becomes `failed` with the listed error and no ZIP is stored

##### Example: failure reasons

| Job state | `indices` | Stored error |
| --------- | --------- | ------------ |
| job document missing | `null` | `原始任務不存在或無結果` |
| regular, `processing` with `result: null` | `null` | `照片擷取尚未完成，請稍後再試。` |
| regular, `completed` with `result: null` | `null` | `原始任務不存在或無結果` |
| `completed` with 2 image URLs | `[]` | `沒有可打包的圖片` |
| `completed` with 2 image URLs | `[5, -1]` | `沒有可打包的圖片` |

#### Scenario: Leave a missing package state uncreated

- **GIVEN** a stored completed regular job and no package state for `gone-package`
- **WHEN** Lambda receives the package worker event for `gone-package`
- **THEN** no object exists at `packages/gone-package/gone-package_results.json`, and `jobs/gone-package/gone-package_logs.json` holds the worker log
