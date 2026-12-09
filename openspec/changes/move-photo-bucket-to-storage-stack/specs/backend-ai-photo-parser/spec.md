## MODIFIED Requirements

### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision a shared private S3 bucket from the photo storage template, the Python test Lambda function and its execution role from the shared photo resources template, and the Go test Lambda function and its distinct execution role from the AI parser template, all with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure both functions to use the test bucket by importing its name from the test photo storage stack, and output the two function ARNs and the bucket name. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The roles SHALL limit asynchronous invocation to their respective function and data access to the test bucket. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the photo storage template, the shared photo resources template, the AI parser template, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the two routes invoke the dedicated test functions, and each function runs under its own test role and uses the bucket of the test photo storage stack for task handoff

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update

### Requirement: Production AI extraction runs on dedicated production resources

CloudFormation SHALL provision the production Go Lambda function, its execution role, and its log group from the AI parser template with the production parameter file, in a stack separate from the production photo storage, photo resources, and API Gateway stacks, with resource names derived from that stack's name. The production AI parser stack SHALL read the production bucket name from the export of the production photo storage stack, so that the Go function uses the bucket that the production Python function uses. The production API Gateway stack SHALL add the `POST /api/photos/agent` route, its integration with the Go function exported by the production AI parser stack, and the invoke permission. Neither API Gateway stack SHALL define an `OPTIONS` route. The Go function SHALL receive the Anthropic credential only as the ARN of a production Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, its role SHALL allow `secretsmanager:GetSecretValue` only on that secret, and the function configuration SHALL NOT contain the API key. The production stage SHALL throttle `POST /api/photos/agent` to 2 requests per second with a burst of 5 and SHALL keep the existing throttling of every other route. Setting the reserved concurrency of the production Go function to 0 SHALL stop AI extraction without affecting the Python routes.

#### Scenario: Package an AI job in production

- **GIVEN** the production AI parser stack is deployed and a production AI job has completed
- **WHEN** a user requests a ZIP of that job's photos
- **THEN** the production Python function packages the photos from the production bucket and returns a signed URL for the ZIP

#### Scenario: Read the production bucket name from the photo storage stack

- **GIVEN** the production photo storage stack exports `prod-PhotoBucketName` with the value `naver-blog-download-jobs`
- **WHEN** the production AI parser stack is deployed with `infra/params/prod-ai-parser.json`
- **THEN** the Go function's `S3_BUCKET_NAME` is `naver-blog-download-jobs`, its role's object permissions cover only that bucket, and `infra/params/prod-ai-parser.json` contains no bucket name

#### Scenario: Throttle only the AI route

- **WHEN** a client sends more than 5 requests to `POST /api/photos/agent` of the production API within one second while another client submits to `POST /api/photos`
- **THEN** the requests to the AI route beyond the limit receive HTTP 429, and the request to `POST /api/photos` is not rejected by that limit

#### Scenario: Keep the API key out of the production function configuration

- **GIVEN** the production AI parser stack is deployed with a production secret ARN
- **WHEN** an operator reads the production Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Stop AI extraction in an emergency

- **GIVEN** the production AI route is deployed
- **WHEN** an operator sets the reserved concurrency of the production Go function to 0 and a client submits an article to the AI endpoint
- **THEN** the submission fails without a model request, and a submission to `POST /api/photos` still succeeds
