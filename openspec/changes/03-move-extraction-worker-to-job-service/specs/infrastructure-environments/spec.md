## MODIFIED Requirements

### Requirement: Environments are defined by shared templates

The repository SHALL define the photo bucket, the photo resources, and the HTTP API of both environments with the same three CloudFormation templates, namely the photo storage template and the API Gateway template of the platform release line and the photo resources template, selected by an `Environment` parameter that accepts only `test` and `prod`, and SHALL define the Go AI parser function, its role, its log group, and access to the Anthropic secret only in a separate AI parser template. The photo storage template SHALL define the photo bucket, SHALL contain only Amazon S3 resources, and SHALL export the bucket name as `<environment>-PhotoBucketName`; the photo resources template SHALL NOT define an S3 bucket and SHALL obtain the bucket name only by importing that export, so the photo storage stack of an environment SHALL exist before its photo resources stack is created or updated; the AI parser template SHALL NOT define or reference any S3 bucket and SHALL reach jobs only through the import of `<environment>-JobServiceFunctionArn`, so the photo resources stack of an environment SHALL exist before its AI parser stack is created or updated. The API Gateway template SHALL own every route of its API: the `/api/photos/agent` route, its integration, and its invoke permission SHALL exist in every environment without a parameter that turns them off, and SHALL reach the Go function through the AI parser stack's export, so the AI parser stack of an environment SHALL exist before its API Gateway stack is created or updated. The API Gateway template SHALL also define, in every environment without a parameter that turns them off, the job status route `GET /api/jobs/{job_id}`, which SHALL reach the job service function through the import of `<environment>-JobServiceFunctionArn`, and the package routes `POST /api/packages` and `GET /api/packages/{package_id}`, which SHALL reach the packaging service function through the import of `<environment>-PackagerFunctionArn`, so the photo resources stack of an environment SHALL exist before its API Gateway stack is created or updated. Every route of the API SHALL use the method `GET` or `POST`, never `ANY`, and SHALL have its own integration and its own invoke permission; the source ARN of an invoke permission SHALL end with the route's path in which every path parameter is replaced by `*`. The photo resources template SHALL NOT contain any Go resource, and the Backend CD workflow SHALL NOT deploy the AI parser template. The photo resources template SHALL define, in every environment, the photo function that serves `POST /api/photos`, a packaging service function, and a job service function, all three running the same Python container image given by the template's single image parameter, the packaging service and the job service each through its own image command, each function with its own execution role and log group; the packaging service function SHALL be named after the stack with the suffix `-python-packager`, the job service function SHALL be named after the stack with the suffix `-python-jobs`, and the template SHALL export their ARNs as `<environment>-PackagerFunctionArn` and `<environment>-JobServiceFunctionArn`. In every environment, the packaging service function and the photo function SHALL each receive the name of the job service function of the same stack as `JOB_SERVICE_FUNCTION_NAME`, and the job service function SHALL NOT receive that variable. In every environment, the packaging service function SHALL receive the same approved image hosts as the Go function, and the photo function SHALL NOT receive the approved image hosts. Values fixed by design, namely the model, the approved image hosts, throttling limits, memory, and timeout, SHALL be written in the templates rather than passed as parameters. The public parameters of each stack SHALL be kept in a version-controlled parameter file that every deployment passes explicitly, and only values that embed an account ID or must stay private SHALL be kept from the previous deployment of a stack. The templates and parameter files SHALL NOT contain an AWS account ID or an ARN that embeds an account ID. Resources that hold data or carry an external identifier SHALL be kept when their stack is deleted or they are replaced, except that a newly created resource SHALL be removed when the stack operation that created it rolls back; routes, integrations, and invoke permissions SHALL be deleted together with their template definition.

#### Scenario: Deploy the test environment from the templates

- **GIVEN** test container images and the test parameter files
- **WHEN** an operator deploys the photo storage template, then the shared photo resources template, then the AI parser template, then the API Gateway template with `Environment` set to `test`
- **THEN** the test API routes `POST /api/photos/agent` to the Go function, `POST /api/photos` to the Python photo function, `GET /api/jobs/{job_id}` to the job service function, and `POST /api/packages` and `GET /api/packages/{package_id}` to the packaging service function, the photo function, the packaging service function, and the job service function use the bucket of the test photo storage stack, the Go function reads and writes jobs through the test job service, and a ZIP of an AI job's photos can be packaged by the packaging service and downloaded

#### Scenario: Keep the bucket in the photo storage template

- **WHEN** the photo storage, photo resources, and AI parser templates are checked with the parameter files of both environments
- **THEN** the photo storage template defines the photo bucket and no resource outside Amazon S3, and exports the bucket name as `<environment>-PhotoBucketName`, the photo resources template defines no S3 bucket and builds every bucket name and bucket ARN it uses from an import of `<environment>-PhotoBucketName`, and the AI parser template contains no S3 bucket, bucket name, or S3 ARN

##### Example: Bucket name in the production function settings

- **GIVEN** the production photo storage stack exports `prod-PhotoBucketName` with the value `naver-blog-download-jobs`
- **WHEN** the production photo resources and AI parser templates are evaluated with their production parameter files
- **THEN** `S3_BUCKET_NAME` of the Python function is the import of `prod-PhotoBucketName`, the Go function has no `S3_BUCKET_NAME`, and neither production parameter file contains `PhotoBucketName`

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
| `test-api-gateway` | `GET /api/jobs/{job_id}` | `test-JobServiceFunctionArn` | `/*/*/api/jobs/*` |
| `test-api-gateway` | `POST /api/packages` | `test-PackagerFunctionArn` | `/*/*/api/packages` |
| `test-api-gateway` | `GET /api/packages/{package_id}` | `test-PackagerFunctionArn` | `/*/*/api/packages/*` |
| `prod-api-gateway` | `GET /api/jobs/{job_id}` | `prod-JobServiceFunctionArn` | `/*/*/api/jobs/*` |
| `prod-api-gateway` | `POST /api/packages` | `prod-PackagerFunctionArn` | `/*/*/api/packages` |
| `prod-api-gateway` | `GET /api/packages/{package_id}` | `prod-PackagerFunctionArn` | `/*/*/api/packages/*` |

### Requirement: Python self-invocation accepts qualified function ARNs

The production and test execution roles of the photo function and of the packaging service function SHALL each allow asynchronous invocation of their own function both by its unqualified ARN and by any qualified ARN of that function. The execution role of the photo function SHALL also allow synchronous invocation of the packaging service function of the same stack by its unqualified ARN and by any qualified ARN of it, and SHALL allow invocation of the job service function of the same stack, synchronously and asynchronously, by its unqualified ARN and by any qualified ARN of it, so that the extraction worker can claim jobs, publish results, and store its log. The execution role of the packaging service function SHALL also allow synchronous invocation of the job service function of the same stack by its unqualified ARN and by any qualified ARN of it. The execution role of the job service function SHALL allow invoking only the photo function of the same stack, by its unqualified ARN and by any qualified ARN of it, so that the job service can dispatch the extraction worker asynchronously. Each of those ARNs, and the job service function's `EXTRACTION_FUNCTION_NAME` environment variable, SHALL be built from the photo function's name, which is the `PythonFunctionName` parameter when it is not empty and `<stack>-python-photo-parser` otherwise, and SHALL NOT refer to the photo function resource with `Ref` or `Fn::GetAtt`, so that the photo function can refer to the job service later without a circular dependency in the template.

#### Scenario: Self-invoke through a qualified ARN

- **GIVEN** the photo function or the packaging service function was invoked through a qualified ARN of itself, such as an alias
- **WHEN** the function submits its background worker with `context.invoked_function_arn`
- **THEN** the invocation is allowed and the worker runs

#### Scenario: Call the packaging service from the photo function

- **GIVEN** the photo function's `PACKAGER_FUNCTION_NAME` names the packaging service function of the same stack
- **WHEN** the photo function invokes it with `InvocationType: "RequestResponse"`
- **THEN** the invocation is allowed, and the same role is refused when it invokes any function other than its own function, the packaging service function, and the job service function, such as the Go function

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

In every environment, the execution role of the packaging service function SHALL allow `s3:GetObject` and `s3:PutObject` on `packages/*` of the environment's photo bucket, and SHALL NOT allow any S3 action on `jobs/*` of that bucket, because it obtains job documents only from the job service. In the test environment, that role SHALL also allow `s3:AbortMultipartUpload` on `packages/*`. In every environment, the execution role of the packaging service function and the execution role of the photo function SHALL each allow `s3:ListBucket` on the photo bucket without any condition, so that S3 answers `NoSuchKey` instead of `AccessDenied` when either function reads an object that does not exist. The packaging service function's execution role SHALL be able to write only to its own log group and SHALL be able to invoke only its own function and the job service function of the same stack. The photo function's execution role SHALL NOT allow any S3 action on `packages/*`, and SHALL be able to invoke only its own function, the packaging service function, and the job service function of the same stack. In the test environment, both roles SHALL carry the test permissions boundary.

#### Scenario: Compare the S3 access of the two roles

- **WHEN** the photo resources template is evaluated with the listed parameter file
- **THEN** the two execution roles allow exactly the listed S3 actions

##### Example: S3 access per role

| Environment | Role | `jobs/*` | `packages/*` | Bucket |
| --- | --- | --- | --- | --- |
| prod | packaging service | none | `s3:GetObject`, `s3:PutObject` | `s3:ListBucket` |
| prod | photo function | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |
| test | packaging service | none | `s3:GetObject`, `s3:PutObject`, `s3:AbortMultipartUpload` | `s3:ListBucket` |
| test | photo function | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |

#### Scenario: Grant bucket listing in production without a condition

- **WHEN** the photo resources template is evaluated with the production parameter file
- **THEN** the photo function's managed access policy and the packaging service's inline policy each contain a statement `S3BucketObjectCheck` that allows `s3:ListBucket` on the photo bucket ARN with no `Condition`, and the template defines no condition that limits this statement to one environment
