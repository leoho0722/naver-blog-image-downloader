## ADDED Requirements

### Requirement: Packaging settles an expired regular job before checking it

Before the packaging service decides whether a regular job can be packaged, for the package action and for the package worker alike, it SHALL apply the `backend-photo-extraction` requirement "Regular jobs end at their deadline": an expired `processing` regular job SHALL be marked `failed` with the timeout result through the same conditional write, and the packaging decision SHALL use the job after that write. The package action SHALL then reject the job with HTTP 409 and `照片擷取已失敗，無法打包，請重新提交文章。`, and the package worker SHALL mark the package `failed` with that message; neither SHALL return a cached package, create a package, start a package worker, or download any image. When 3 conditional write attempts in a row fail and the job read after the last attempt is still expired, the packaging service SHALL read the stored job once more and SHALL reject it with the rejection message for its stored status, as the requirement "Package action accepts job_id and optional indices" lists for regular jobs. A regular job that is not expired SHALL be decided from its stored status without any write to the job document.

#### Scenario: Reject packaging for an expired regular job

- **GIVEN** a stored `processing` regular job whose deadline has passed
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取已失敗，無法打包，請重新提交文章。"}`, the stored job becomes `failed` with the timeout result, and no package document, package worker invocation, or ZIP exists

#### Scenario: Fail a package whose regular job expired after the request

- **GIVEN** a stored `processing` package for a regular job that is `processing` and whose deadline has passed
- **WHEN** the package worker runs for that package
- **THEN** the package becomes `failed` with `照片擷取已失敗，無法打包，請重新提交文章。`, the stored job becomes `failed` with the timeout result, and no image is downloaded

#### Scenario: Keep rejecting a regular job that has not expired

- **GIVEN** a stored `processing` regular job whose deadline is 10 seconds away
- **WHEN** a client posts `{"action": "package", "job_id": <job_id>}`
- **THEN** the response is HTTP 409 with `{"error": "照片擷取尚未完成，請稍後再試。"}`, and the job document is unchanged
