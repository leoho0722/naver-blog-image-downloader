## MODIFIED Requirements

### Requirement: Packaging service owns package storage access

In every environment, the execution role of the packaging service function SHALL allow `s3:GetObject` and `s3:PutObject` on `packages/*` of the environment's photo bucket, and SHALL allow `s3:GetObject` and `s3:PutObject` on `jobs/*` of that bucket until a task service provides job documents to it. In the test environment, that role SHALL also allow `s3:AbortMultipartUpload` on `packages/*`. In every environment, the execution role of the packaging service function and the execution role of the photo function SHALL each allow `s3:ListBucket` on the photo bucket without any condition, so that S3 answers `NoSuchKey` instead of `AccessDenied` when either function reads an object that does not exist. That role SHALL be able to write only to its own log group and SHALL be able to invoke only its own function. The photo function's execution role SHALL NOT allow any S3 action on `packages/*`, and SHALL be able to invoke only its own function and the packaging service function of the same stack. In the test environment, both roles SHALL carry the test permissions boundary.

#### Scenario: Compare the S3 access of the two roles

- **WHEN** the photo resources template is evaluated with the listed parameter file
- **THEN** the two execution roles allow exactly the listed S3 actions

##### Example: S3 access per role

| Environment | Role | `jobs/*` | `packages/*` | Bucket |
| --- | --- | --- | --- | --- |
| prod | packaging service | `s3:GetObject`, `s3:PutObject` | `s3:GetObject`, `s3:PutObject` | `s3:ListBucket` |
| prod | photo function | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |
| test | packaging service | `s3:GetObject`, `s3:PutObject` | `s3:GetObject`, `s3:PutObject`, `s3:AbortMultipartUpload` | `s3:ListBucket` |
| test | photo function | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |

#### Scenario: Grant bucket listing in production without a condition

- **WHEN** the photo resources template is evaluated with the production parameter file
- **THEN** the photo function's managed access policy and the packaging service's inline policy each contain a statement `S3BucketObjectCheck` that allows `s3:ListBucket` on the photo bucket ARN with no `Condition`, and the template defines no condition that limits this statement to one environment
