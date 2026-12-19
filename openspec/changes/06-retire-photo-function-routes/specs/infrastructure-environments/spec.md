## MODIFIED Requirements

### Requirement: Environments are defined by shared templates

The repository SHALL define the photo bucket, the photo resources, and the HTTP API of both environments with the same three CloudFormation templates, namely the photo storage template and the API Gateway template of the platform release line and the photo resources template, selected by an `Environment` parameter that accepts only `test` and `prod`, and SHALL define the Go AI parser function, its role, its log group, and access to the Anthropic secret only in a separate AI parser template. The photo storage template SHALL define the photo bucket, SHALL contain only Amazon S3 resources, and SHALL export the bucket name as `<environment>-PhotoBucketName`; the photo resources template SHALL NOT define an S3 bucket and SHALL obtain the bucket name only by importing that export, so the photo storage stack of an environment SHALL exist before its photo resources stack is created or updated; the AI parser template SHALL NOT define or reference any S3 bucket and SHALL reach jobs only through the import of `<environment>-JobServiceFunctionArn`, so the photo resources stack of an environment SHALL exist before its AI parser stack is created or updated. The API Gateway template SHALL own every route of its API: the `/api/photos/agent` route, its integration, and its invoke permission SHALL exist in every environment without a parameter that turns them off, and SHALL reach the Go function through the AI parser stack's export, so the AI parser stack of an environment SHALL exist before its API Gateway stack is created or updated. The API Gateway template SHALL also define, in every environment without a parameter that turns them off, the job submission route `POST /api/photos` and the job status route `GET /api/jobs/{job_id}`, which SHALL both reach the job service function through the import of `<environment>-JobServiceFunctionArn`, and the package routes `POST /api/packages` and `GET /api/packages/{package_id}`, which SHALL reach the packaging service function through the import of `<environment>-PackagerFunctionArn`, so the photo resources stack of an environment SHALL exist before its API Gateway stack is created or updated. Every route of the API SHALL use the method `GET` or `POST`, never `ANY`, and SHALL have its own integration and its own invoke permission; the source ARN of an invoke permission SHALL end with the route's path in which every path parameter is replaced by `*`. The photo resources template SHALL NOT contain any Go resource, and the Backend CD workflow SHALL NOT deploy the AI parser template. The photo resources template SHALL define, in every environment, the photo function that runs the extraction worker, a packaging service function, and a job service function that serves `POST /api/photos` and `GET /api/jobs/{job_id}`, all three running the same Python container image given by the template's single image parameter, the packaging service and the job service each through its own image command, each function with its own execution role and log group; the packaging service function SHALL be named after the stack with the suffix `-python-packager`, the job service function SHALL be named after the stack with the suffix `-python-jobs`, and the template SHALL export their ARNs as `<environment>-PackagerFunctionArn` and `<environment>-JobServiceFunctionArn` and SHALL NOT export the photo function's ARN, because no API route invokes the photo function. In every environment, the packaging service function and the photo function SHALL each receive the name of the job service function of the same stack as `JOB_SERVICE_FUNCTION_NAME`, and the job service function SHALL NOT receive that variable. In every environment, the packaging service function SHALL receive the same approved image hosts as the Go function, and the photo function SHALL NOT receive the approved image hosts, `S3_BUCKET_NAME`, or `PACKAGER_FUNCTION_NAME`, because it reads and writes jobs only through the job service and invokes no other function. Values fixed by design, namely the model, the approved image hosts, throttling limits, memory, and timeout, SHALL be written in the templates rather than passed as parameters. The public parameters of each stack SHALL be kept in a version-controlled parameter file that every deployment passes explicitly, and only values that embed an account ID or must stay private SHALL be kept from the previous deployment of a stack. The templates and parameter files SHALL NOT contain an AWS account ID or an ARN that embeds an account ID. Resources that hold data or carry an external identifier SHALL be kept when their stack is deleted or they are replaced, except that a newly created resource SHALL be removed when the stack operation that created it rolls back; routes, integrations, and invoke permissions SHALL be deleted together with their template definition.

#### Scenario: Deploy the test environment from the templates

- **GIVEN** test container images and the test parameter files
- **WHEN** an operator deploys the photo storage template, then the shared photo resources template, then the AI parser template, then the API Gateway template with `Environment` set to `test`
- **THEN** the test API routes `POST /api/photos/agent` to the Go function, `POST /api/photos` and `GET /api/jobs/{job_id}` to the job service function, and `POST /api/packages` and `GET /api/packages/{package_id}` to the packaging service function, the packaging service function and the job service function use the bucket of the test photo storage stack, the Go function reads and writes jobs through the test job service, and a ZIP of an AI job's photos can be packaged by the packaging service and downloaded

#### Scenario: Keep the bucket in the photo storage template

- **WHEN** the photo storage, photo resources, and AI parser templates are checked with the parameter files of both environments
- **THEN** the photo storage template defines the photo bucket and no resource outside Amazon S3, and exports the bucket name as `<environment>-PhotoBucketName`, the photo resources template defines no S3 bucket and builds every bucket name and bucket ARN it uses from an import of `<environment>-PhotoBucketName`, and the AI parser template contains no S3 bucket, bucket name, or S3 ARN

##### Example: Bucket name in the production function settings

- **GIVEN** the production photo storage stack exports `prod-PhotoBucketName` with the value `naver-blog-download-jobs`
- **WHEN** the production photo resources and AI parser templates are evaluated with their production parameter files
- **THEN** `S3_BUCKET_NAME` of the packaging service function and of the job service function is the import of `prod-PhotoBucketName`, the photo function and the Go function have no `S3_BUCKET_NAME`, and neither production parameter file contains `PhotoBucketName`

#### Scenario: Keep Go resources out of the shared templates

- **WHEN** the shared photo resources and API Gateway templates are checked
- **THEN** the photo resources template contains no Go function, Go role, Go log group, or Anthropic secret access, the AI route, AI integration, and AI invoke permission in the API Gateway template exist in both environments without a condition, and no step of the Backend CD workflow deploys the AI parser template

#### Scenario: Keep account identifiers out of the templates

- **WHEN** the repository's CloudFormation templates and parameter files are checked
- **THEN** they contain no 12-digit account ID and no ARN that embeds an account ID, and refer to the account only through `AWS::AccountId`

#### Scenario: Change a fixed value through the template

- **WHEN** a commit changes the model written in the AI parser template and the stack is deployed
- **THEN** the deployed Go function uses the new model without any parameter being changed by hand

#### Scenario: Remove a route with its template definition

- **GIVEN** a route defined in the API Gateway template of a deployed stack
- **WHEN** its definition is removed from the template and the stack is updated
- **THEN** the route and its integration no longer exist on the API

#### Scenario: Clean up after a failed creation

- **WHEN** a stack operation that creates a new function fails and rolls back
- **THEN** that function no longer exists, and the next deployment can create it again

#### Scenario: Keep account resources when the account stack is deleted

- **GIVEN** the account bootstrap stack manages the deployment and execution roles, the permissions boundary, and the ECR repositories
- **WHEN** the stack is deleted
- **THEN** all of those resources and the images in the repositories still exist

#### Scenario: Define the packaging service in the photo resources template

- **WHEN** the photo resources template is evaluated with the test and with the production parameter file
- **THEN** each result defines exactly three Lambda functions, all using the `PythonImageUri` image, the packaging service function overrides the image command with the packaging service entry, only the packaging service function has `IMAGE_HOSTS`, and the outputs export `<environment>-PackagerFunctionArn`

##### Example: Packaging service names per environment

| Stack | Packaging service function | Export |
| --- | --- | --- |
| `test-photo-resources` | `test-photo-resources-python-packager` | `test-PackagerFunctionArn` |
| `prod-photo-resources` | `prod-photo-resources-python-packager` | `prod-PackagerFunctionArn` |

#### Scenario: Define the job service in the photo resources template

- **WHEN** the photo resources template is evaluated with the test and with the production parameter file
- **THEN** the job service function overrides the image command with `job_service_app.lambda_handler`, has no `IMAGE_HOSTS` and no `PACKAGER_FUNCTION_NAME`, has `S3_BUCKET_NAME` from the import of `<environment>-PhotoBucketName`, uses 1024 MB of memory and a 10-second timeout, writes to the log group `/aws/lambda/<stack>-python-jobs`, the `JOB_SERVICE_FUNCTION_NAME` of the packaging service function and of the photo function names it, and the outputs export `<environment>-JobServiceFunctionArn`

##### Example: Job service names per environment

| Stack | Job service function | Role | Export |
| --- | --- | --- | --- |
| `test-photo-resources` | `test-photo-resources-python-jobs` | `test-photo-resources-python-jobs-role` | `test-JobServiceFunctionArn` |
| `prod-photo-resources` | `prod-photo-resources-python-jobs` | `prod-photo-resources-python-jobs-role` | `prod-JobServiceFunctionArn` |

#### Scenario: Route the resource routes to their services

- **WHEN** the API Gateway template is rendered for the listed stack
- **THEN** each listed route has its own integration that targets the import of the listed export and its own invoke permission for that function whose source ARN ends with the listed path

##### Example: Resource routes per environment

| Stack | Route | Function export | Source ARN path |
| --- | --- | --- | --- |
| `test-api-gateway` | `POST /api/photos` | `test-JobServiceFunctionArn` | `/*/*/api/photos` |
| `test-api-gateway` | `GET /api/jobs/{job_id}` | `test-JobServiceFunctionArn` | `/*/*/api/jobs/*` |
| `test-api-gateway` | `POST /api/packages` | `test-PackagerFunctionArn` | `/*/*/api/packages` |
| `test-api-gateway` | `GET /api/packages/{package_id}` | `test-PackagerFunctionArn` | `/*/*/api/packages/*` |
| `prod-api-gateway` | `POST /api/photos` | `prod-JobServiceFunctionArn` | `/*/*/api/photos` |
| `prod-api-gateway` | `GET /api/jobs/{job_id}` | `prod-JobServiceFunctionArn` | `/*/*/api/jobs/*` |
| `prod-api-gateway` | `POST /api/packages` | `prod-PackagerFunctionArn` | `/*/*/api/packages` |
| `prod-api-gateway` | `GET /api/packages/{package_id}` | `prod-PackagerFunctionArn` | `/*/*/api/packages/*` |

### Requirement: Python self-invocation accepts qualified function ARNs

The production and test execution roles of the packaging service function SHALL allow asynchronous invocation of its own function both by its unqualified ARN and by any qualified ARN of that function. The execution role of the photo function SHALL allow invocation of the job service function of the same stack, synchronously and asynchronously, by its unqualified ARN and by any qualified ARN of it, so that the extraction worker can claim jobs, publish results, and store its log, and SHALL NOT allow invoking any other function, including the photo function itself and the packaging service function, because the job service dispatches the extraction worker. The execution role of the packaging service function SHALL also allow synchronous invocation of the job service function of the same stack by its unqualified ARN and by any qualified ARN of it. The execution role of the job service function SHALL allow invoking only the photo function of the same stack, by its unqualified ARN and by any qualified ARN of it, so that the job service can dispatch the extraction worker asynchronously. Each of those ARNs, and the job service function's `EXTRACTION_FUNCTION_NAME` environment variable, SHALL be built from the photo function's name, which is the `PythonFunctionName` parameter when it is not empty and `<stack>-python-photo-parser` otherwise, and SHALL NOT refer to the photo function resource with `Ref` or `Fn::GetAtt`, so that the photo function's reference to the job service does not create a circular dependency in the template.

#### Scenario: Self-invoke through a qualified ARN

- **GIVEN** the packaging service function was invoked through a qualified ARN of itself, such as an alias
- **WHEN** the function submits its background worker with `context.invoked_function_arn`
- **THEN** the invocation is allowed and the worker runs

#### Scenario: Refuse other invocations from the photo function

- **GIVEN** the deployed photo function
- **WHEN** it invokes its own function, the packaging service function, or the Go function
- **THEN** the invocation is refused

#### Scenario: Call the job service from the photo function

- **GIVEN** the photo function's `JOB_SERVICE_FUNCTION_NAME` names the job service function of the same stack
- **WHEN** the photo function invokes it with `InvocationType: "RequestResponse"` and with `InvocationType: "Event"`
- **THEN** both invocations are allowed

#### Scenario: Call the job service from the packaging service

- **GIVEN** the packaging service function's `JOB_SERVICE_FUNCTION_NAME` names the job service function of the same stack
- **WHEN** the packaging service function invokes it with `InvocationType: "RequestResponse"`
- **THEN** the invocation is allowed, and the same role is refused when it invokes the photo function or the Go function

#### Scenario: Let the job service invoke only the extraction worker

- **WHEN** the photo resources template is evaluated with the test and with the production parameter file
- **THEN** the job service function's execution role has exactly one statement that allows `lambda:InvokeFunction`, its resources are exactly the listed photo function ARN and the same ARN followed by `:*`, the job service function's `EXTRACTION_FUNCTION_NAME` is the listed name, and neither refers to the photo function resource with `Ref` or `Fn::GetAtt`

##### Example: Photo function named for the job service

| Parameter file | `EXTRACTION_FUNCTION_NAME` | Unqualified ARN in the job service role |
| --- | --- | --- |
| test | `test-photo-resources-python-photo-parser` | `arn:aws:lambda:<region>:<account>:function:test-photo-resources-python-photo-parser` |
| production | `naver-blog-image-downloader` | `arn:aws:lambda:<region>:<account>:function:naver-blog-image-downloader` |

#### Scenario: Refuse other invocations from the job service

- **GIVEN** the deployed job service function
- **WHEN** it invokes the packaging service function or the Go function
- **THEN** the invocation is refused

### Requirement: Packaging service owns package storage access

In every environment, the execution role of the packaging service function SHALL allow `s3:GetObject` and `s3:PutObject` on `packages/*` of the environment's photo bucket, and SHALL NOT allow any S3 action on `jobs/*` of that bucket, because it obtains job documents only from the job service. In the test environment, that role SHALL also allow `s3:AbortMultipartUpload` on `packages/*`. In every environment, the execution role of the packaging service function SHALL allow `s3:ListBucket` on the photo bucket without any condition, so that S3 answers `NoSuchKey` instead of `AccessDenied` when the function reads an object that does not exist. The packaging service function's execution role SHALL be able to write only to its own log group and SHALL be able to invoke only its own function and the job service function of the same stack. The photo function's execution role SHALL NOT allow any S3 action, and SHALL be able to invoke only the job service function of the same stack. In the test environment, both roles SHALL carry the test permissions boundary.

#### Scenario: Compare the S3 access of the two roles

- **WHEN** the photo resources template is evaluated with the listed parameter file
- **THEN** the two execution roles allow exactly the listed S3 actions

##### Example: S3 access per role

| Environment | Role | `jobs/*` | `packages/*` | Bucket |
| --- | --- | --- | --- | --- |
| prod | packaging service | none | `s3:GetObject`, `s3:PutObject` | `s3:ListBucket` |
| prod | photo function | none | none | none |
| test | packaging service | none | `s3:GetObject`, `s3:PutObject`, `s3:AbortMultipartUpload` | `s3:ListBucket` |
| test | photo function | none | none | none |

#### Scenario: Grant bucket listing in production without a condition

- **WHEN** the photo resources template is evaluated with the production parameter file
- **THEN** the packaging service's inline policy contains a statement `S3BucketObjectCheck` that allows `s3:ListBucket` on the photo bucket ARN with no `Condition`, the template defines no condition that limits this statement to one environment, and the photo function's managed access policy contains no statement with an S3 action

### Requirement: Service routes in the API template have handlers in the service route tables

For each Python service function that answers API Gateway requests by `routeKey`, namely the job service (route table in `apps/backend/src/routes/jobs.py`) and the packaging service (route table in `apps/backend/src/routes/packages.py`), every `RouteKey` in `infra/platform/api-gateway.yaml` whose integration imports that function's ARN export (`<environment>-JobServiceFunctionArn` or `<environment>-PackagerFunctionArn`) SHALL be, character for character, a key of that service's route table, in both environments. A route table key that no template route uses yet SHALL NOT fail the check, so that a route is added by merging the backend before the platform and is removed by merging the platform before the backend. For every key of those route tables, the path parameter names that the key's handler reads from `pathParameters` SHALL be exactly the names written in braces in the key, and a key without braces SHALL have a handler that reads no path parameter. Every route in the template SHALL have an integration that imports one of three known function ARN exports: `JobServiceFunctionArn` and `PackagerFunctionArn` are checked by the rules above, while `GoFunctionArn` (whose route is checked by the Go backend's own contract test) is not; `PythonFunctionArn`, which named the photo function before it stopped serving API routes, is no longer exported and SHALL fail the check like any other unknown export; a route that imports any other export, or whose route key, target or imported export cannot be read, SHALL fail the check. A pull request that breaks these rules SHALL fail CI before it is merged: a change to the template fails Platform CI and Infra CI, and a change to a route table or a handler fails Backend CI.

#### Scenario: Accept matching templates and route tables

- **WHEN** CI runs on a commit where every route key that the template sends to the job service or the packaging service is a key of that service's route table, and every handler reads exactly the path parameter names in its key
- **THEN** the backend test passes in Backend CI and the platform contract check passes in Platform CI and Infra CI, for both the `test` and `prod` environments

##### Example: Route tables compared per service

| Service | Export imported by the integration | Route keys in the template and in the route table | Path parameters read by the handler |
| ------- | ---------------------------------- | ------------------------------------------------- | ----------------------------------- |
| Job service | `<environment>-JobServiceFunctionArn` | `POST /api/photos` | none |
| Job service | `<environment>-JobServiceFunctionArn` | `GET /api/jobs/{job_id}` | `job_id` |
| Packaging service | `<environment>-PackagerFunctionArn` | `POST /api/packages` | none |
| Packaging service | `<environment>-PackagerFunctionArn` | `GET /api/packages/{package_id}` | `package_id` |

#### Scenario: Accept a route table key that the template does not route yet

- **WHEN** a pull request adds a key and its handler to the route table of `apps/backend/src/routes/jobs.py` or `apps/backend/src/routes/packages.py`, the handler reads exactly the path parameter names in the key, and `infra/platform/api-gateway.yaml` does not change
- **THEN** the backend test passes in Backend CI

#### Scenario: Reject a template route that the service route table does not handle

- **WHEN** a pull request changes `infra/platform/api-gateway.yaml` so that a route whose integration imports `<environment>-JobServiceFunctionArn` or `<environment>-PackagerFunctionArn` has a route key that is not a key of that service's route table, for example by renaming `GET /api/jobs/{job_id}` to `GET /api/jobs/{jobId}` or by adding a route before the backend adds its key, without changing the Python backend
- **THEN** the platform contract check fails in Platform CI and Infra CI, the failure names the environment, the service and the route keys that the route table does not have, and Backend CI does not run

#### Scenario: Reject removing a route table key that the template still uses

- **WHEN** a pull request removes or renames a key in the route table of `apps/backend/src/routes/jobs.py` or `apps/backend/src/routes/packages.py` while `infra/platform/api-gateway.yaml` still sends that route key to the same service, without changing the template
- **THEN** the backend test fails in Backend CI, the failure names the service and the template route keys that the route table does not have, and Platform CI does not run

#### Scenario: Reject a handler that reads a different path parameter name

- **WHEN** a pull request changes the `pathParameters` key that a route handler reads, for example from `job_id` to `id`, while the route key still reads `GET /api/jobs/{job_id}`
- **THEN** the backend test fails in Backend CI, the failure names the route key, the names in its braces and the names the handler reads, and Platform CI does not run

#### Scenario: Reject a template route that imports an unknown function export

- **WHEN** a pull request adds a route to `infra/platform/api-gateway.yaml` whose integration imports an export other than `GoFunctionArn`, `JobServiceFunctionArn` and `PackagerFunctionArn`, including `PythonFunctionArn`, without changing the Python backend
- **THEN** the platform contract check fails in Platform CI and Infra CI, the failure names the route and the imported export, and Backend CI does not run
