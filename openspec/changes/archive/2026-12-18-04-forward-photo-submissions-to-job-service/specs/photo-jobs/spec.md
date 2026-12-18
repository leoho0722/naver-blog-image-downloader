## ADDED Requirements

### Requirement: Both kinds of photo jobs use the same routes and deadline

A photo job SHALL be created, queried, and packaged through the same routes whichever parser extracts it, and the job service SHALL decide every one of these requests. A regular job SHALL be submitted with `POST /api/photos` and an AI job with `POST /api/photos/agent`; each submission SHALL call the job service's `create` with the request's `Idempotency-Key` as `job_id` and the job's `parser`, `"regular"` or `"ai"`, so that every new job stores `expires_at` equal to its `created_at` plus 480 seconds. Every photo job SHALL be read with `GET /api/jobs/{job_id}` and packaged with `POST /api/packages` and `GET /api/packages/{package_id}`. No API route SHALL select an operation from an `action` field of the request body; a `POST /api/photos` body that carries `action` SHALL receive HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}` without reading or writing any job.

#### Scenario: Follow both kinds of jobs through the same routes

- **GIVEN** an empty photo bucket and the current time 1900000000
- **WHEN** a client submits the listed article with the listed `Idempotency-Key` to the listed route and then sends `GET /api/jobs/{job_id}` for that key
- **THEN** the stored job has the listed `parser` and `expires_at`, and the status response is HTTP 200 with `status: "processing"`

##### Example: submissions of both kinds

| Route | `Idempotency-Key` | Article URL | Stored `parser` | Stored `expires_at` |
| --- | --- | --- | --- | --- |
| `POST /api/photos` | `00000000-0000-4000-8000-000000000044` | `https://blog.naver.com/user/44` | `regular` | 1900000480 |
| `POST /api/photos/agent` | `00000000-0000-4000-8000-000000000045` | `https://blog.naver.com/user/45` | `ai` | 1900000480 |

#### Scenario: Refuse a body that selects an operation

- **GIVEN** a stored `completed` regular job `00000000-0000-4000-8000-000000000044`
- **WHEN** a client posts `{"action": "status", "job_id": "00000000-0000-4000-8000-000000000044"}` to `/api/photos` without an `Idempotency-Key`
- **THEN** the response is HTTP 400 with `{"error": "這次送出的內容無法處理，請重新整理頁面後再試一次。"}`, and the stored job is unchanged
