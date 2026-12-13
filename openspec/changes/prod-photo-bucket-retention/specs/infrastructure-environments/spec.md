## ADDED Requirements

### Requirement: Photo bucket keeps only temporary data

In every environment, the photo bucket defined by the photo storage template SHALL keep versioning `Suspended`, and its lifecycle configuration SHALL contain exactly three rules in this order: `expire-jobs`, which expires objects under `jobs/` 1 day after creation; `expire-packages`, which expires objects under `packages/` 1 day after creation and aborts incomplete multipart uploads under `packages/` 1 day after initiation; and `clean-up-old-versions`, which applies to the whole bucket, permanently deletes noncurrent object versions 1 day after they become noncurrent, and removes expired object delete markers. The `expire-jobs` rule SHALL abort incomplete multipart uploads under `jobs/` 1 day after initiation in the test environment only. The template SHALL NOT define a mapping or condition that gives the two environments different versioning or different `packages/` and old-version rules.

#### Scenario: Compare the bucket retention of the two environments

- **WHEN** the photo storage template is evaluated with each environment's parameter file
- **THEN** the bucket has the listed versioning status and lifecycle rules

##### Example: Bucket retention per environment

| Environment | Versioning | `expire-jobs` | `expire-packages` | `clean-up-old-versions` |
| --- | --- | --- | --- | --- |
| prod | `Suspended` | `jobs/`, expire after 1 day | `packages/`, expire after 1 day, abort incomplete uploads after 1 day | whole bucket, noncurrent versions deleted after 1 day, expired delete markers removed |
| test | `Suspended` | `jobs/`, expire after 1 day, abort incomplete uploads after 1 day | `packages/`, expire after 1 day, abort incomplete uploads after 1 day | whole bucket, noncurrent versions deleted after 1 day, expired delete markers removed |
