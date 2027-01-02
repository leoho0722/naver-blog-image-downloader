# infrastructure-environments Specification

## Purpose

Define the test and production AWS environments with version-controlled CloudFormation templates, adopt the existing production resources without replacing them, keep the Go AI parser compute resources in their own template, keep the values that configure each environment reviewable in version control, deploy each environment through short-lived GitHub OIDC role credentials, and run release workflows only for commits pushed to `main` of this repository.

## Requirements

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


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - CLAUDE.md
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend-go/go.mod
  - apps/backend-go/go.sum
  - apps/backend-go/http.go
  - apps/backend-go/job_service_client.go
  - apps/backend-go/job_store.go
  - apps/backend-go/main.go
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - apps/backend-go/worker.go
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/client.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/request_body.py
  - apps/backend/src/response_builder.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/dispatch_test.go
  - apps/backend-go/helpers_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend-go/job_state_test.go
  - apps/backend-go/observability_test.go
  - apps/backend-go/parser_test.go
  - apps/backend-go/secret_test.go
  - apps/backend-go/submission_test.go
  - apps/backend-go/worker_claim_test.go
  - apps/backend/tests/api.http
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_route_table_template.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/route_tables_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Production resources are adopted without replacement

The production API Gateway, Python Lambda function, its execution role and managed policy, S3 bucket, and log group SHALL be managed by the production stacks, and the production ECR repository by the account bootstrap stack, all adopted through resource import rather than recreated, and through the production CloudFormation execution role. The production bucket SHALL be managed by the production photo storage stack. Moving the bucket there from the production photo resources stack SHALL keep the same bucket: the production photo resources stack SHALL release the bucket without deleting it, and the production photo storage stack SHALL adopt it through resource import. The production API base URL, function name, bucket name, and objects stored in the bucket SHALL stay the same. The templates SHALL reproduce every production property that differs from its default, so that drift detection on the production stacks reports no differences, and the API Gateway integrations, which drift detection does not cover, SHALL match the recorded inventory. After adoption, a reviewed stack update SHALL remove the entry points that no client uses: the production function SHALL NOT have a function URL or a permission that lets any principal invoke it, and the production API SHALL NOT have the `ANY /naver-blog-image-downloader` route created by the Lambda console. The production stacks and the account bootstrap stack SHALL have termination protection enabled, and no deployment role or execution role SHALL be allowed to delete a stack.

#### Scenario: Keep the production API after adoption

- **GIVEN** the production resources are adopted and the reviewed update has been applied
- **WHEN** a user submits an article, polls its status, and packages photos through the existing production API base URL
- **THEN** every request succeeds and acts on the same function and bucket as before the import

#### Scenario: Move the production bucket to the photo storage stack

- **GIVEN** the production bucket is managed by the production photo resources stack and holds objects
- **WHEN** the production photo resources stack releases the bucket and the production photo storage stack imports it
- **THEN** the bucket keeps its name, objects, encryption, lifecycle rules, and versioning, drift detection on the production photo storage stack reports it in sync, the production photo resources stack contains no bucket, and the production photo storage stack has termination protection enabled

##### Example: Production bucket after the move

- **GIVEN** the bucket `naver-blog-download-jobs` with objects under `jobs/` and `packages/`, managed by `prod-photo-resources`
- **WHEN** the bucket has been released by `prod-photo-resources` and imported into `prod-photo-storage`
- **THEN** `naver-blog-download-jobs` still exists with the same objects, `prod-photo-storage` lists it as the resource `PhotoBucket`, and `prod-photo-resources` lists no `AWS::S3::Bucket`

#### Scenario: Remove unused public entry points after adoption

- **GIVEN** the production function URL, its two public invoke permissions, and the `ANY /naver-blog-image-downloader` route were adopted unchanged
- **WHEN** the reviewed update that removes them is applied to the production stacks
- **THEN** the production function has no function URL, its resource policy grants invocation to no principal `*`, the production API has no `ANY /naver-blog-image-downloader` route, and a user can still submit an article through `POST /api/photos`

#### Scenario: Define no public function URL in the templates

- **WHEN** the shared templates are evaluated with the production parameter files
- **THEN** they define no `AWS::Lambda::Url`, no `AWS::Lambda::Permission` whose principal is `*`, no route whose key starts with `ANY `, and no route whose key is `$default`

#### Scenario: Detect no drift after adoption

- **WHEN** drift detection runs on the production stacks after adoption
- **THEN** every resource that drift detection supports is reported as in sync

#### Scenario: Block deletion of a production stack

- **WHEN** a deployment role, or an operator who has not first disabled termination protection, tries to delete a production stack
- **THEN** the deletion is refused and every resource of the stack remains

#### Scenario: Keep production data when a stack is deleted

- **GIVEN** an operator has disabled termination protection on a production stack that manages adopted resources
- **WHEN** the stack is deleted
- **THEN** the API, function, role, managed policy, bucket with its objects, and log group still exist


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/packager/archive.py
  - apps/backend/src/packager/error_codes.py
  - apps/backend/src/packager/fetcher.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
tests:
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Deployments use short-lived role credentials

GitHub Actions SHALL obtain AWS credentials for deployments only by assuming an environment-specific deployment role through GitHub OIDC. The deployment roles SHALL trust the account's existing GitHub OIDC provider without the repository's stacks managing that provider, SHALL require the `sts.amazonaws.com` audience, and SHALL identify this repository by the immutable owner and repository IDs in the OIDC subject. The production deployment role SHALL trust only workflow runs that use the `production` GitHub environment of this repository, and the test deployment role SHALL trust only runs that use the `test` environment. Both GitHub environments SHALL allow deployments only from `main`. Each deployment role SHALL be limited to stacks whose names start with its environment prefix (`prod-` or `test-`) and to its environment's repositories, SHALL NOT be able to delete a stack, and SHALL pass its environment's CloudFormation execution role for resource changes. Each execution role SHALL be limited to its environment's resources and SHALL NOT be able to modify deployment roles, execution roles, or the permissions boundary policy. The test execution role SHALL be limited to functions, roles, policies, and buckets named with the `test-` prefix, log groups under `/aws/lambda/test-`, secrets under `test/`, HTTP APIs and stages tagged for the test environment, and routes and integrations of any API except the production API; it SHALL NOT be able to modify production resources, SHALL create roles only with the test permissions boundary, and SHALL NOT be able to remove that boundary or replace it with another. The shared templates SHALL attach every route, integration, and stage only to the HTTP API defined in the same template. Deployment workflows SHALL NOT read long-lived AWS access keys. A job that builds images or installs third-party packages SHALL NOT have permission to request an OIDC token, and the job that holds that permission SHALL NOT run code from the deployed revision other than loading its built images.

#### Scenario: Deploy production with the production role

- **WHEN** the Backend CD workflow runs for `main` with the `production` environment
- **THEN** it assumes the production deployment role through OIDC without any long-lived access key

#### Scenario: Trust this repository by its immutable IDs

- **WHEN** the account bootstrap template is evaluated with its parameter file
- **THEN** it defines no OIDC provider, and each deployment role's trust policy refers to the provider through an ARN built from `AWS::AccountId` and requires the `sts.amazonaws.com` audience

##### Example: Subjects accepted by the deployment roles

- **GIVEN** the GitHub owner `leoho0722` with ID `73574800` and the repository `naver-blog-image-downloader` with ID `1207857578`
- **WHEN** the trust conditions of the two deployment roles are read
- **THEN** the production role accepts only the subject `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578:environment:production`, the test role accepts only `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578:environment:test`, and neither accepts `repo:leoho0722/naver-blog-image-downloader:environment:production`

#### Scenario: Block production deployments from a feature branch

- **WHEN** a workflow job on a feature branch declares the `production` environment
- **THEN** GitHub blocks the job before it can request an OIDC token, and the run makes no AWS changes

#### Scenario: Keep the test execution role away from production

- **WHEN** the account bootstrap template is checked
- **THEN** the test execution role is limited to test-named and test-path resources, HTTP APIs and stages tagged for the test environment, and routes and integrations outside the production API, requires the test permissions boundary when it creates a role, cannot delete or replace that boundary, and explicitly denies changes to production resources, the production API, deployment roles, execution roles, and the permissions boundary policy

#### Scenario: Attach API resources only to the template's own API

- **WHEN** the shared API Gateway template is checked
- **THEN** the `ApiId` of every `AWS::ApiGatewayV2::Route`, `AWS::ApiGatewayV2::Integration`, and `AWS::ApiGatewayV2::Stage` is a `Ref` to an `AWS::ApiGatewayV2::Api` resource defined in the same template

#### Scenario: Build images without deployment credentials

- **WHEN** the Backend CD and test deployment workflows are checked
- **THEN** the jobs that build images have no `id-token` permission, and the jobs with `id-token` permission load the built images instead of installing packages or running scripts from the deployed revision


<!-- @trace
source: 01-manage-all-environments-with-cloudformation
updated: 2026-12-03
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-cd.yml
  - README.md
  - apps/backend-go/README.md
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/Makefile
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/scripts/deploy-image.sh
  - apps/backend/scripts/setup-aws-resources.sh
  - apps/backend/scripts/update-function.sh
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/api-gateway.yaml
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/conditions.go
  - infra/contract/doc.go
  - infra/contract/go.mod
  - infra/contract/go.sum
  - infra/contract/intrinsic.go
  - infra/contract/params.go
  - infra/contract/repo.go
  - infra/contract/resolve.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/template.go
  - infra/contract/testdata/condition-cycle.yaml
  - infra/contract/testdata/duplicate-key-nested.yaml
  - infra/contract/testdata/duplicate-key-top-level.yaml
  - infra/contract/testdata/intrinsics.yaml
  - infra/contract/testdata/params-duplicate-key.json
  - infra/contract/testdata/params-use-previous-value.json
  - infra/contract/testdata/params-valid.json
  - infra/contract/testdata/params-wrong-shape.json
  - infra/contract/testdata/template-anchor-alias.yaml
  - infra/contract/testdata/template-merge-key.yaml
  - infra/contract/testdata/unknown-tag.yaml
  - infra/contract/testdata/workflow-anchor-alias.yml
  - infra/contract/testdata/workflow-duplicate-key.yml
  - infra/contract/testdata/workflow-merge-key.yml
  - infra/contract/testdata/workflow-sample.yml
  - infra/contract/workflow.go
  - infra/contract/workflows/doc.go
  - infra/contract/workflows/paths.go
  - infra/contract/yamlnode.go
  - infra/params/naver-account-bootstrap.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-ai-parser.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
  - infra/test-api-gateway.yaml
  - infra/test-photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/account/policy_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/conditions_test.go
  - infra/contract/helpers_test.go
  - infra/contract/intrinsic_test.go
  - infra/contract/params_test.go
  - infra/contract/repo_test.go
  - infra/contract/resolve_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/template_test.go
  - infra/contract/workflow_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/workflows_test.go
-->

---
### Requirement: Test environment deploys on demand

測試部署 workflow SHALL 只在從 `main` 手動觸發時執行，輸入是要部署的分支或 commit，workflow SHALL 把它解析成 commit SHA。

- **可以部署的 commit**：解析出來的 commit SHALL 能從這個 repository 的某個分支或 tag 到達；只存在於 fork 或 PR 的 commit SHALL 在建置任何映像之前被拒絕。
- **建置與推送**：workflow SHALL 使用 `main` 的模板與參數檔，在沒有部署憑證的 job 裡從那個 commit 建置 Go 與 Python 映像，並以這次 run 獨有的標籤推送到測試 ECR repository。
- **測試 stack 要先存在**：取得 AWS 憑證之後，workflow SHALL 在推送映像與更新任何 stack 之前，逐一確認四個測試 stack 都已經存在。任何一個不存在、只有還沒執行的變更集（狀態是 `REVIEW_IN_PROGRESS`），或讀不到狀態時，SHALL 失敗並指出是哪個 stack，SHALL NOT 推送映像或更新任何 stack。第一次建立這四個測試 stack SHALL 依序在本機進行，因為其中三個建立時要給受保護的參數。
- **更新順序**：SHALL 依序更新測試的 photo storage、photo resources、AI 解析器與 API Gateway stack。
- **測試 API ID**：SHALL NOT 經由 workflow 的環境變數、步驟輸出或 stack 匯出傳遞。run 的摘要 SHALL 說明部署的 commit SHA、映像 digest 與 stack 狀態，SHALL NOT 包含測試 API ID 或 base URL。
- 測試 stage SHALL 設定節流。合併到 `main` SHALL NOT 部署測試環境。

#### Scenario: Deploy a feature branch to the test environment

- **WHEN** 操作者從 `main` 觸發測試部署 workflow，輸入一個功能分支
- **THEN** 測試 stack 使用 `main` 的模板，執行從那個分支的 commit 建置的映像；run 的摘要寫出部署的 commit SHA，不含測試 API ID 或 base URL

##### Example: Order of the test stack updates

- **GIVEN** 四個測試 stack 都存在
- **WHEN** 測試部署 workflow 更新它們
- **THEN** 依序更新 `test-photo-storage`、`test-photo-resources`、`test-ai-parser`、`test-api-gateway`，run 的摘要寫出四個 stack 的狀態

#### Scenario: Reject a commit that exists only on a fork

- **WHEN** 操作者從 `main` 觸發測試部署 workflow，輸入的 commit SHA 不在這個 repository 的任何分支或 tag 上
- **THEN** workflow 在建置映像之前失敗，不更新任何測試 stack

#### Scenario: Block a test deployment started from a feature branch

<!-- 由 GitHub environment 的部署分支規則執行，沒有自動化測試。證據：change 01-manage-all-environments-with-cloudformation 任務 6.2。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **WHEN** 操作者從功能分支觸發測試部署 workflow
- **THEN** GitHub 在部署 job 能要求 OIDC token 之前擋下它

#### Scenario: Leave the test environment unchanged on merge

- **WHEN** 一個 commit 合併到 `main`
- **THEN** 沒有任何 workflow 更新測試 stack

#### Scenario: 測試 stack 不存在時停止

- **GIVEN** 表列的測試 stack 是表列的狀態，其他三個測試 stack 都存在
- **WHEN** 測試部署 workflow 執行部署
- **THEN** 結果如表列；失敗時錯誤訊息指出那個 stack，沒有推送映像，也沒有更新任何測試 stack

##### Example: 測試 stack 的狀態

| stack | 狀態 | 結果 |
| --- | --- | --- |
| `test-photo-storage` | `UPDATE_COMPLETE` | 照常部署 |
| `test-photo-storage` | 不存在 | 失敗 |
| `test-photo-storage` | `REVIEW_IN_PROGRESS` | 失敗 |
| `test-photo-resources` | 不存在 | 失敗 |
| `test-ai-parser` | 不存在 | 失敗 |
| `test-api-gateway` | 不存在 | 失敗 |


<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - apps/backend-go/VERSION
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/aiparser/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/params/prod-ai-parser.json
  - infra/params/prod-photo-resources.json
  - infra/params/prod-photo-storage.json
  - infra/params/test-photo-storage.json
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/photo-storage.yaml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/deploy-component.yml
  - README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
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


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/jobs/submission.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/client.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/backend-go/job_service_client_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_operation_contracts.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_regular_job_submission.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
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


<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/extraction/naver.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/repository.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/client.py
  - apps/backend/src/packager/repository.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/storage/s3.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_ai_packaging.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_deadline.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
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

<!-- @trace
source: prod-photo-bucket-retention
updated: 2026-12-13
code:
  - apps/backend-go/selection.go
  - apps/backend/CLAUDE.md
  - infra/photo-resources.yaml
  - apps/backend/src/storage/s3.py
  - .github/workflows/deploy-component.yml
  - infra/platform/VERSION
  - apps/backend-go/dispatch.go
  - contracts/job/README.md
  - .devcontainer/devcontainer-lock.json
  - infra/platform/photo-storage.yaml
  - apps/backend-go/VERSION
  - apps/backend-go/README.md
  - apps/backend-go/parser.go
  - apps/backend-go/submission.go
  - .github/workflows/backend-cd.yml
  - apps/backend/uv.lock
  - apps/backend-go/verify.go
  - apps/backend-go/worker.go
  - apps/backend/src/packager/repository.py
  - infra/README.md
  - apps/backend-go/article.go
  - .github/workflows/backend-go-cd.yml
  - apps/backend/pyproject.toml
  - .github/workflows/platform-cd.yml
  - apps/backend-go/http.go
  - CLAUDE.md
  - apps/backend-go/submit.go
tests:
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/backend_cd_test.go
  - apps/backend-go/article_test.go
  - apps/backend-go/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - apps/backend-go/parser_test.go
  - infra/contract/platform/photo_storage_test.go
  - apps/backend-go/verify_test.go
  - apps/backend-go/submission_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - apps/backend-go/http_test.go
  - apps/backend-go/submit_test.go
  - apps/backend-go/selection_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - apps/backend-go/dispatch_test.go
-->

---
### Requirement: Job service owns job storage access

In every environment, the execution role of the job service function SHALL allow `s3:GetObject` and `s3:PutObject` on `jobs/*` of the environment's photo bucket and `s3:ListBucket` on that bucket without any condition, so that S3 answers `NoSuchKey` instead of `AccessDenied` when the job service reads a job that does not exist. That role SHALL NOT allow any other S3 action and SHALL NOT allow any S3 action on `packages/*`. Its permissions SHALL come only from one inline policy, it SHALL be able to write only to its own log group without creating log groups, and in the test environment it SHALL carry the test permissions boundary.

#### Scenario: Compare the S3 access of the job service role

- **WHEN** the photo resources template is evaluated with the listed parameter file
- **THEN** the job service role allows exactly the listed S3 actions

##### Example: S3 access of the job service role

| Environment | `jobs/*` | `packages/*` | Bucket |
| --- | --- | --- | --- |
| prod | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |
| test | `s3:GetObject`, `s3:PutObject` | none | `s3:ListBucket` |

#### Scenario: Limit the job service role to its own logs

- **WHEN** the photo resources template is evaluated with the test and with the production parameter file
- **THEN** the job service role has no managed policy, its inline policy allows `logs:CreateLogStream` and `logs:PutLogEvents` only on `/aws/lambda/<stack>-python-jobs`, and only the test result sets the permissions boundary `naver-test-boundary`

<!-- @trace
source: split-job-service
updated: 2026-12-15
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/client.py
  - apps/backend/src/jobs/errors.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager/worker.py
  - apps/backend/src/routes/photos.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_package_forwarding.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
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

<!-- @trace
source: 06-retire-photo-function-routes
updated: 2026-12-19
code:
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/app.py
  - apps/backend/src/data_models.py
  - apps/backend/src/job_service_app.py
  - apps/backend/src/jobs/__init__.py
  - apps/backend/src/packager/api.py
  - apps/backend/src/packager/service.py
  - apps/backend/src/packager_app.py
  - apps/backend/src/router.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/src/routes/job_responses.py
  - apps/backend/src/routes/jobs.py
  - apps/backend/src/routes/package_responses.py
  - apps/backend/src/routes/packages.py
  - apps/backend/src/routes/photos.py
  - apps/backend/src/workers.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/photo-resources.yaml
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_debug_output_scope.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_flow_fakes_lambda.py
  - apps/backend/tests/test_http_helpers.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service_client_calls.py
  - apps/backend/tests/test_job_service_packaging.py
  - apps/backend/tests/test_packager_service.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_photo_job_routes.py
  - apps/backend/tests/test_photo_submission_forward.py
  - apps/backend/tests/test_resource_routes.py
  - apps/backend/tests/test_route_table_template.py
  - apps/backend/tests/test_routes.py
  - apps/backend/tests/test_workers.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/route_tables_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Functions that receive asynchronous events declare their asynchronous invocation settings

In every environment, the photo resources template SHALL define exactly one `AWS::Lambda::EventInvokeConfig` for each of its three functions, namely the photo function, the packaging service function, and the job service function, and the AI parser template SHALL define exactly one for the Go function. Each of these settings SHALL refer to its function by reference with the qualifier `$LATEST`, SHALL set `MaximumRetryAttempts` to 2, SHALL set `MaximumEventAgeInSeconds` to the lifetime of the work that the function's asynchronous events process, and SHALL NOT define a destination. The lifetime of the packaging service function's events SHALL be the package lifetime `PACKAGE_LIFETIME_SECONDS` in `apps/backend/src/packager/service.py`, and the lifetime of the events of the photo function, the job service function, and the Go function SHALL be the job lifetime `SUBMISSION_LIFETIME_SECONDS` in `apps/backend/src/jobs/service.py`. Because an event is queued no earlier than the job or package it processes is created, Lambda SHALL discard an event for exceeding its maximum age only after that job or package has passed its deadline. The templates SHALL NOT define an `AWS::Lambda::EventInvokeConfig` for any other function, and these settings SHALL be deleted together with their template definition. The production execution role SHALL allow `lambda:PutFunctionEventInvokeConfig`, `lambda:UpdateFunctionEventInvokeConfig`, and `lambda:DeleteFunctionEventInvokeConfig` on the production photo function and on the functions whose names start with `prod-ai-parser-` or `prod-photo-resources-`, and the test execution role SHALL allow the same actions on the functions whose names start with `test-`, in both cases also for the qualified ARNs of those functions; neither execution role SHALL allow these actions on a function of the other environment.

#### Scenario: Declare the settings for every function that receives asynchronous events

- **WHEN** the photo resources template and the AI parser template are evaluated with the test and with the production parameter file
- **THEN** each listed function has exactly one `AWS::Lambda::EventInvokeConfig` whose `FunctionName` refers to that function and whose `Qualifier` is `$LATEST`, each of them has `MaximumRetryAttempts` 2, the listed `MaximumEventAgeInSeconds`, and no `DestinationConfig`, and no other `AWS::Lambda::EventInvokeConfig` exists in either template

##### Example: Settings per function

| Template | Function | Lifetime constant | `MaximumRetryAttempts` | `MaximumEventAgeInSeconds` |
| --- | --- | --- | --- | --- |
| photo resources | photo function (`PythonFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |
| photo resources | packaging service function (`PackagerFunction`) | `PACKAGE_LIFETIME_SECONDS` = 180 | 2 | 180 |
| photo resources | job service function (`JobServiceFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |
| AI parser | Go function (`GoFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |

#### Scenario: Keep the maximum event age equal to the work lifetime

- **GIVEN** the lifetime constant that the contract tests read as text from the Python source file, without running Python
- **WHEN** the contract tests compare it with `MaximumEventAgeInSeconds` of each function that processes that kind of work
- **THEN** the check passes only when the two values are equal, and otherwise fails with a message that names the Python file, the constant, the template, and the function

##### Example: lifetime and event age

| Lifetime constant in the Python source | `MaximumEventAgeInSeconds` | Result |
| --- | --- | --- |
| `SUBMISSION_LIFETIME_SECONDS = 480` | 480 | passes |
| `SUBMISSION_LIFETIME_SECONDS = 600` | 480 | fails: events of jobs that have not expired would be discarded |
| `SUBMISSION_LIFETIME_SECONDS = 300` | 480 | fails: events of expired jobs would be kept |
| no line that sets `SUBMISSION_LIFETIME_SECONDS` | 480 | fails: the constant cannot be read, and nothing is compared |

#### Scenario: Delete the settings with their template definition

- **WHEN** the deletion policies of the photo resources template and the AI parser template are checked
- **THEN** every `AWS::Lambda::EventInvokeConfig` uses the default deletion behavior, so removing its definition from a template and updating the stack removes the setting from the function

#### Scenario: Let each execution role manage the settings of its own environment

- **WHEN** the policies of the two execution roles in the account bootstrap template are evaluated for creating, updating, and deleting the asynchronous invocation settings of the listed function ARN
- **THEN** each request is allowed or denied as listed

##### Example: Requests per execution role

| Execution role | Function ARN | Result |
| --- | --- | --- |
| production | production photo function `naver-blog-image-downloader` | allowed |
| production | `prod-photo-resources-python-packager:$LATEST` | allowed |
| production | `prod-ai-parser-go-photo-parser` | allowed |
| production | `test-photo-resources-python-jobs` | denied |
| test | `test-photo-resources-python-jobs:$LATEST` | allowed |
| test | `prod-photo-resources-python-jobs` | denied |

<!-- @trace
source: set-event-invoke-config
updated: 2026-12-20
code:
  - apps/backend-go/CLAUDE.md
  - apps/backend-go/VERSION
  - apps/backend/CLAUDE.md
  - apps/backend/pyproject.toml
  - apps/backend/src/jobs/api.py
  - apps/backend/src/jobs/service.py
  - apps/backend/src/packager/service.py
  - apps/backend/uv.lock
  - infra/README.md
  - infra/account-bootstrap.yaml
  - infra/ai-parser.yaml
  - infra/contract/aiparser/doc.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/event_age.go
  - infra/contract/python_constant.go
  - infra/contract/shared/doc.go
  - infra/photo-resources.yaml
tests:
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/event_invoke_config_test.go
  - infra/contract/deletion_test.go
  - infra/contract/event_age_test.go
  - infra/contract/python_constant_test.go
  - infra/contract/shared/event_invoke_config_test.go
  - infra/contract/shared/package_lifetime_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: 函式沒有並行名額時由 API Gateway 回 503

任務服務與打包服務的 API 路由，因為函式沒有並行名額而被 Lambda 拒絕時，函式不會執行，用戶端 SHALL 收到 API Gateway 回的 HTTP 503。這個回應的本文不是函式的 `{"error": <訊息>}`，所以用戶端 SHALL 以狀態碼 503 判斷，SHALL NOT 依賴本文的內容。這次請求 SHALL NOT 建立或改變任何任務與打包。照片任務的提交（`POST /api/photos`）以同一把 `Idempotency-Key` 重送是安全的；`POST /api/packages` 沒有 `Idempotency-Key`，用戶端只看狀態碼分不出 503 是不是這種情況，所以 SHALL NOT 自動重送。

#### Scenario: 函式被節流時收到 API Gateway 的 503

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change switch-web-to-resource-routes 任務 2.3 實測了三條資源路由；`POST /api/photos` 依同一種整合推論，沒有實測。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** 表列路由的函式沒有並行名額
- **WHEN** 允許的網站來源對這條路由送出請求
- **THEN** 回應是 HTTP 503，帶 `access-control-allow-origin`，函式沒有執行，它的日誌群組沒有這次請求的紀錄

##### Example: 各路由的函式

| 路由 | 函式 |
| --- | --- |
| `POST /api/photos` | 任務服務 |
| `GET /api/jobs/{job_id}` | 任務服務 |
| `POST /api/packages` | 打包服務 |
| `GET /api/packages/{package_id}` | 打包服務 |

<!-- @trace
source: tighten-ci-and-deploy-guards
updated: 2026-12-24
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-ci.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - README.md
  - infra/README.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/web/CLAUDE.md
tests:
  - infra/contract/workflows/autofix_rules_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/push_verification_rules_test.go
  - infra/contract/workflows/required_checks_rules_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/autofix_scope_behavior_test.go
  - infra/contract/workflows/web_version_cross_check_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
  - infra/contract/workflows/web_release_gate_behavior_test.go
-->

---
### Requirement: 網站與 API 由同一個 CloudFront distribution 提供

正式網站主機 SHALL 定義在 `infra/platform/web-hosting.yaml`，只有正式環境，`Environment` 參數只接受 `prod`。模板 SHALL 定義一個放網站檔案的 S3 bucket 與一個 CloudFront distribution，distribution 的網域別名 SHALL 只有 `naver-blog.leoho.app`。

- **網站檔案**：bucket SHALL 封鎖所有公開存取，bucket 政策 SHALL 只允許這個 distribution 讀取（發布角色的權限見需求「網站的部署權限以最小範圍授予」）。最後一段沒有副檔名的路徑 SHALL 提供 `index.html`；有副檔名但不存在的檔案 SHALL 回 404。
- **API**：`/api/*` SHALL 轉到正式 API Gateway 的 `default` stage 的相同路徑。瀏覽器送出的方法、內容、查詢字串與 `Host` 以外的標頭 SHALL 照樣轉送。成功與錯誤的回應都 SHALL NOT 快取，API 的狀態碼與內容 SHALL 原樣送回，SHALL NOT 換成網頁。
- **連線**：`http://` 的請求 SHALL 轉到 `https://`，TLS 最低版本 SHALL 是 1.2。

參數檔的 `ApiId` SHALL 和帳戶基礎參數檔的 `ProdApiId` 相同。bucket 與 distribution 在 stack 刪除或資源被取代時 SHALL 保留，建立失敗回滾時 SHALL 刪除。

#### Scenario: 依路徑分流

- **WHEN** 以 `infra/params/prod-web-hosting.json` 檢查網站主機模板
- **THEN** `/api/*` 的來源是正式 API Gateway，而且停用快取；其他路徑的來源是網站 bucket

#### Scenario: 不公開網站 bucket

- **WHEN** 檢查網站主機模板
- **THEN** bucket 封鎖所有公開存取，bucket 政策只允許同一份模板的 distribution 讀取

#### Scenario: 錯誤回應不快取也不替換

- **WHEN** 檢查 distribution 的錯誤回應設定
- **THEN** CloudFront 支援設定的每個 4xx 與 5xx 狀態碼，快取時間都是 0，而且沒有替代頁面

#### Scenario: 切換網域之前的實際回應

<!-- 只能在真實環境驗證，沒有自動化測試；範例表的組合也是。證據：change 01-add-web-hosting-on-cloudfront 任務 2.4。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `prod-web-hosting` 已建立，bucket 裡只有測試用的 `index.html`
- **WHEN** 以 `naver-blog.leoho.app` 為主機名稱直接連到 distribution
- **THEN** 憑證有效，而且回應如表列

##### Example: 各種路徑的回應

| 請求 | 回應 |
| --- | --- |
| `GET /` | 200，`index.html` |
| `GET /gallery/abc123def456` | 200，`index.html` |
| `GET /missing.js` | 404 |
| `POST /api/photos`，內容 `{}` | 和直接呼叫 API Gateway 相同的狀態碼與內容 |
| `GET /api/not-a-route` | API Gateway 的 404，不是網頁 |


<!-- @trace
source: 01-add-web-hosting-on-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - AGENTS.md
  - README.md
  - infra/README.md
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/params/naver-web-account-bootstrap.json
  - infra/params/prod-web-certificate.json
  - infra/params/prod-web-hosting.json
  - infra/platform/VERSION
  - infra/platform/web-hosting.yaml
  - infra/web-account-bootstrap.yaml
  - infra/web-certificate.yaml
tests:
  - infra/contract/account/policy_test.go
  - infra/contract/account/web_account_bootstrap_test.go
  - infra/contract/account/web_certificate_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/web_hosting_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
-->

---
### Requirement: CloudFront 憑證在切換網域之前簽發

CloudFront 使用的憑證 SHALL 定義在 `infra/web-certificate.yaml`，部署在 `us-east-1`，網域 SHALL 是 `*.leoho.app`，以 DNS 驗證。憑證 stack SHALL 由本機部署，SHALL NOT 由任何 CD workflow 部署。憑證的 ARN SHALL 以 `NoEcho` 參數傳給網站主機模板，SHALL NOT 寫進 repository。

#### Scenario: 憑證模板與 CD 分開

- **WHEN** 檢查憑證模板、參數檔與所有 CD workflow
- **THEN** 憑證的網域是 `*.leoho.app`、驗證方式是 DNS，沒有任何 CD workflow 部署 `prod-web-certificate`，repository 裡沒有憑證 ARN

#### Scenario: 網域仍指向 GitHub Pages 時簽發憑證

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change 01-add-web-hosting-on-cloudfront 任務 2.3。delta spec 帶到這個情境時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `naver-blog.leoho.app` 的 CNAME 仍是 `leoho0722.github.io`
- **WHEN** 擁有者在 Cloudflare 新增 ACM 給的驗證記錄
- **THEN** 憑證的狀態變成 `ISSUED`


<!-- @trace
source: 01-add-web-hosting-on-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - AGENTS.md
  - README.md
  - infra/README.md
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/params/naver-web-account-bootstrap.json
  - infra/params/prod-web-certificate.json
  - infra/params/prod-web-hosting.json
  - infra/platform/VERSION
  - infra/platform/web-hosting.yaml
  - infra/web-account-bootstrap.yaml
  - infra/web-certificate.yaml
tests:
  - infra/contract/account/policy_test.go
  - infra/contract/account/web_account_bootstrap_test.go
  - infra/contract/account/web_certificate_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/web_hosting_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
-->

---
### Requirement: 網站的部署權限以最小範圍授予

網站主機的部署權限 SHALL 定義在 `infra/web-account-bootstrap.yaml`，由本機部署，SHALL NOT 由任何 CD workflow 部署。

- 附加到正式執行角色的網站政策 SHALL 只允許管理名稱是 `prod-web-hosting-` 開頭的 bucket 本身、同樣前綴的 CloudFront Function，以及網站主機的其他 CloudFront 資源；SHALL NOT 允許讀寫 bucket 裡的物件。AWS 無法再縮小的例外有兩個：存取控制（origin access control）涵蓋帳戶內全部；替 distribution 加標籤時只能檢查標籤值，所以擋不住替其他 distribution 加上網站標籤。
- 發布角色 `naver-publish-prod-web` SHALL 只信任這個 repository 的 `production` environment，條件和正式部署角色相同。它只用來上傳網站檔案，不是需求「Deployments use short-lived role credentials」所說的 deployment role，不傳遞執行角色；該需求對短期憑證與持有 OIDC 權限的 job 的限制仍然適用。它 SHALL 只能讀取 `prod-web-hosting` stack，以及列出、讀取與寫入網站 bucket 的物件；SHALL NOT 能刪除物件、修改 bucket 設定、修改 CloudFront 或更新任何 stack。

#### Scenario: 發布角色只能寫入網站檔案

- **WHEN** 檢查發布角色的信任條件與政策
- **THEN** 只接受 subject `repo:leoho0722@73574800/naver-blog-image-downloader@1207857578:environment:production` 與 audience `sts.amazonaws.com`，允許的動作只有讀取 `prod-web-hosting` stack 與列出、讀取、寫入網站 bucket 的物件

#### Scenario: 執行角色不能讀寫網站檔案

- **WHEN** 檢查附加到正式執行角色的網站政策
- **THEN** S3 的資源只有 `prod-web-hosting-` 開頭的 bucket 本身，不含物件；每個使用 `*` 的 CloudFront 動作，都有標籤條件或寫明不支援限定範圍的原因

<!-- @trace
source: 01-add-web-hosting-on-cloudfront
updated: 2026-12-25
code:
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - AGENTS.md
  - README.md
  - infra/README.md
  - infra/contract/account/doc.go
  - infra/contract/account/paths.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/params/naver-web-account-bootstrap.json
  - infra/params/prod-web-certificate.json
  - infra/params/prod-web-hosting.json
  - infra/platform/VERSION
  - infra/platform/web-hosting.yaml
  - infra/web-account-bootstrap.yaml
  - infra/web-certificate.yaml
tests:
  - infra/contract/account/policy_test.go
  - infra/contract/account/web_account_bootstrap_test.go
  - infra/contract/account/web_certificate_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/photo_storage_test.go
  - infra/contract/platform/web_hosting_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/stack_exists_behavior_test.go
-->

---
### Requirement: 讀寫照片 bucket 的函式沒有設定 bucket 名稱時不啟動

任務服務與打包服務 SHALL 只使用環境變數 `S3_BUCKET_NAME` 指定的 bucket。這個變數沒有設定或是空字串時，這兩支函式 SHALL 在載入時就以錯誤結束，錯誤訊息 SHALL 寫明缺少的是 `S3_BUCKET_NAME`，並且 SHALL NOT 讀寫任何 bucket。這時處理函式沒有執行，所以 SHALL NOT 印出任何事件紀錄，包括 `backend-job-service` 規定 `complete` 與 `fail` 以函式錯誤結束時要印的 `job_result_failed`。後端程式 SHALL NOT 含有任何 bucket 名稱當作預設值。

照片函式不讀寫照片 bucket，它在沒有 `S3_BUCKET_NAME` 時 SHALL 照常載入。

#### Scenario: 沒有設定 bucket 名稱時服務不啟動

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 沒有設定或是空字串
- **WHEN** 載入任務服務或打包服務的入口
- **THEN** 載入在建立 S3 用戶端之前就以錯誤結束，訊息含 `S3_BUCKET_NAME`，不含任何 bucket 名稱，也沒有印出任何事件紀錄

##### Example: 兩支服務與兩種缺少的情況

| 入口 | `S3_BUCKET_NAME` | 結果 |
| --- | --- | --- |
| `job_service_app` | 沒有設定 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `job_service_app` | 空字串 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `packager_app` | 沒有設定 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |
| `packager_app` | 空字串 | 載入失敗，`RuntimeError: S3_BUCKET_NAME 未設定` |

#### Scenario: 使用設定的 bucket

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 是 `example-photo-bucket`
- **WHEN** 載入任務服務或打包服務的入口
- **THEN** 載入成功，函式使用的 bucket 名稱是 `example-photo-bucket`

#### Scenario: 照片函式不需要 bucket 名稱

- **GIVEN** 環境變數 `S3_BUCKET_NAME` 沒有設定或是空字串
- **WHEN** 載入照片函式的入口 `app`
- **THEN** 載入成功

<!-- @trace
source: require-s3-bucket-name
updated: 2027-01-02
code:
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/pyproject.toml
  - apps/backend/src/storage/keys.py
  - apps/backend/src/storage/s3.py
  - apps/backend/uv.lock
  - infra/README.md
tests:
  - apps/backend/tests/flow_fakes.py
  - apps/backend/tests/flow_wiring.py
  - apps/backend/tests/test_architecture_boundaries.py
  - apps/backend/tests/test_extraction_flow.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_s3_bucket_name.py
-->
