## MODIFIED Requirements

### Requirement: Extraction worker publishes the job result

When the photo function, the Python function that serves `POST /api/photos`, receives an event with `_async_worker` and `_worker_type: "photos"`, or with `_async_worker` and no `_worker_type`, Python SHALL extract the photos of the event's `blog_url` and update the stored job. The job SHALL become `completed` when at least one image URL was extracted, `failed` when no image URL was extracted and the extraction reported errors, and `completed` when no image URL was extracted and no error was reported; in these three cases the stored `result` SHALL be the extraction result (`total_images`, `successful_downloads`, `failure_downloads`, `image_urls`, `errors`, and `elapsed_time` rounded to two decimals). When the extraction raises an exception, the job SHALL become `failed` with `result: {"error": <exception message>}`. Each update SHALL set `updated_at` and SHALL keep the other stored fields. When the job document no longer exists, the worker SHALL NOT create it. In every case the worker SHALL store its collected log as `{"job_id": <job_id>, "logs": [...]}` at `jobs/{job_id}/{job_id}_logs.json`.

#### Scenario: Publish the extraction outcome

- **GIVEN** a stored `processing` job
- **WHEN** the extraction worker runs for that job
- **THEN** the stored status and result follow the extraction outcome

##### Example: extraction outcomes

| Extraction outcome | Stored status | Stored result |
| ------------------ | ------------- | ------------- |
| 2 image URLs, no errors | `completed` | the extraction result listing both URLs |
| 0 image URLs, errors `["等待圖片元素超時"]` | `failed` | the extraction result with that error |
| 0 image URLs, no errors | `completed` | the extraction result with an empty `image_urls` |
| raises an exception with message `boom` | `failed` | `{"error": "boom"}` |

#### Scenario: Run the extraction worker for an event without a worker type

- **GIVEN** a stored `processing` job
- **WHEN** the photo function receives `{"_async_worker": true, "job_id": <job_id>, "blog_url": <blog_url>}`
- **THEN** the extraction worker runs and the job leaves `processing`

#### Scenario: Store the extraction log for every outcome

- **GIVEN** a stored `processing` job
- **WHEN** the extraction worker finishes with a completed result or with an exception
- **THEN** `jobs/{job_id}/{job_id}_logs.json` holds `{"job_id": <job_id>, "logs": [...]}` with at least one log entry

#### Scenario: Skip the update for a job that no longer exists

- **GIVEN** no job document for `gone-job`
- **WHEN** the extraction worker runs for `gone-job` and extracts 1 image URL
- **THEN** no object exists at `jobs/gone-job/gone-job_results.json`, and `jobs/gone-job/gone-job_logs.json` holds the worker log
