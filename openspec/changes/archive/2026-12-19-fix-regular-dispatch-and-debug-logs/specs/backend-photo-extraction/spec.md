## ADDED Requirements

### Requirement: The extraction worker does not record the article URL

The entries that the extraction worker records itself, with `helper.debug_print`, `helper.log_entry`, or `helper.log_event`, from the moment it claims a job until it stores its collected log, SHALL NOT contain the `blog_url` of the claimed job, neither as stored nor in its normalized form, whatever the value of `DEBUG_MODE`. So the extraction log that the worker sends with `save_extraction_log`, and the lines that the worker prints, SHALL NOT contain that URL. This SHALL hold for the step that opens the article page in the browser, which SHALL record a fixed message without the URL. The worker SHALL keep recording the image URLs that it extracts. Messages of errors raised by the browser library, which the worker records as they are, SHALL be outside this requirement; the job document SHALL remain the place where the article URL of a job is kept.

#### Scenario: Open the article without recording its URL

- **GIVEN** `DEBUG_MODE` is set and the browser is replaced by a stand-in whose article page holds two images
- **WHEN** the extraction opens the normalized URL `https://blog.naver.com/urlmarkeruser/225000000011`
- **THEN** the collected log holds an entry saying that the article page is being opened, no entry contains `urlmarkeruser`, standard output does not contain `urlmarkeruser`, and the collected log still names the two image URLs

#### Scenario: Store an extraction log without the article URL

- **GIVEN** `DEBUG_MODE` is set and a stored `processing` regular job `00000000-0000-4000-8000-000000000011` whose `blog_url` is `https://blog.naver.com/urlmarkeruser/225000000011` and whose deadline is later than the end of the invocation
- **WHEN** the photo function runs the extraction worker for an event with that `job_id` and the extraction returns one image URL
- **THEN** the job is `completed`, and neither the stored extraction log `jobs/00000000-0000-4000-8000-000000000011/00000000-0000-4000-8000-000000000011_logs.json` nor standard output contains `urlmarkeruser`
