## MODIFIED Requirements

### Requirement: Environments are defined by shared templates

The repository SHALL define the photo bucket, the photo resources, and the HTTP API of both environments with the same three CloudFormation templates, namely the photo storage template and the API Gateway template of the platform release line and the photo resources template, selected by an `Environment` parameter that accepts only `test` and `prod`, and SHALL define the Go AI parser function, its role, its log group, and access to the Anthropic secret only in a separate AI parser template. The photo storage template SHALL define the photo bucket, SHALL contain only Amazon S3 resources, and SHALL export the bucket name as `<environment>-PhotoBucketName`; the photo resources template and the AI parser template SHALL NOT define an S3 bucket and SHALL obtain the bucket name only by importing that export, so the photo storage stack of an environment SHALL exist before its photo resources and AI parser stacks are created or updated. The API Gateway template SHALL own every route of its API: the `/api/photos/agent` route, its integration, and its invoke permission SHALL exist in every environment without a parameter that turns them off, and SHALL reach the Go function through the AI parser stack's export, so the AI parser stack of an environment SHALL exist before its API Gateway stack is created or updated. The photo resources template SHALL NOT contain any Go resource, and the Backend CD workflow SHALL NOT deploy the AI parser template. In every environment, the Python function SHALL receive the same approved image hosts as the Go function. Values fixed by design, namely the model, the approved image hosts, throttling limits, memory, and timeout, SHALL be written in the templates rather than passed as parameters. The public parameters of each stack SHALL be kept in a version-controlled parameter file that every deployment passes explicitly, and only values that embed an account ID or must stay private SHALL be kept from the previous deployment of a stack. The templates and parameter files SHALL NOT contain an AWS account ID or an ARN that embeds an account ID. Resources that hold data or carry an external identifier SHALL be kept when their stack is deleted or they are replaced, except that a newly created resource SHALL be removed when the stack operation that created it rolls back; routes, integrations, and invoke permissions SHALL be deleted together with their template definition.

#### Scenario: Deploy the test environment from the templates

- **GIVEN** test container images and the test parameter files
- **WHEN** an operator deploys the photo storage template, then the shared photo resources template, then the AI parser template, then the API Gateway template with `Environment` set to `test`
- **THEN** the test API routes `POST /api/photos/agent` to the Go function and `POST /api/photos` to the Python function, both functions use the bucket of the test photo storage stack, and a ZIP of an AI job's photos can be packaged and downloaded

#### Scenario: Keep the bucket in the photo storage template

- **WHEN** the photo storage, photo resources, and AI parser templates are checked with the parameter files of both environments
- **THEN** the photo storage template defines the photo bucket and no resource outside Amazon S3, and exports the bucket name as `<environment>-PhotoBucketName`, and the photo resources and AI parser templates define no S3 bucket and build every bucket name and bucket ARN they use from an import of `<environment>-PhotoBucketName`

##### Example: Bucket name in the production function settings

- **GIVEN** the production photo storage stack exports `prod-PhotoBucketName` with the value `naver-blog-download-jobs`
- **WHEN** the production photo resources and AI parser templates are evaluated with their production parameter files
- **THEN** `S3_BUCKET_NAME` of the Python function and of the Go function is the import of `prod-PhotoBucketName`, and neither production parameter file contains `PhotoBucketName`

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
- **THEN** they define no `AWS::Lambda::Url`, no `AWS::Lambda::Permission` whose principal is `*`, and no route whose key starts with `ANY `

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

### Requirement: Test environment deploys on demand

A test deployment workflow SHALL run only when triggered manually from `main` with a branch or commit to deploy, which it SHALL resolve to a commit SHA. The resolved commit SHALL be reachable from a branch or tag of this repository; a commit that exists only on a fork or a pull request SHALL be rejected before any image is built. It SHALL use the templates and parameter files from `main`, build the Go and Python images from that commit in a job without deployment credentials, push them to the test ECR repositories with tags unique to the run, and update the test photo storage, test photo resources, test AI parser, and test API Gateway stacks in that order. The test API ID SHALL NOT be passed through workflow environment variables, step outputs, or stack exports. The run summary SHALL report the deployed commit SHA, image digests, and stack states, and SHALL NOT include the test API ID or base URL. The test stage SHALL be throttled. Merging to `main` SHALL NOT deploy the test environment.

#### Scenario: Deploy a feature branch to the test environment

- **WHEN** an operator triggers the test deployment workflow from `main` with a feature branch as input
- **THEN** the test stacks run images built from that branch's commit with templates from `main`, and the run summary shows the deployed commit SHA without the test API ID or base URL

##### Example: Order of the test stack updates

- **GIVEN** the four test stacks exist
- **WHEN** the test deployment workflow updates them
- **THEN** it updates `test-photo-storage`, then `test-photo-resources`, then `test-ai-parser`, then `test-api-gateway`, and the run summary reports the state of all four

#### Scenario: Reject a commit that exists only on a fork

- **WHEN** an operator triggers the test deployment workflow from `main` with the SHA of a commit that is not on any branch or tag of this repository
- **THEN** the workflow fails before building an image and no test stack is updated

#### Scenario: Block a test deployment started from a feature branch

- **WHEN** an operator triggers the test deployment workflow from a feature branch
- **THEN** GitHub blocks the deployment job before it can request an OIDC token

#### Scenario: Leave the test environment unchanged on merge

- **WHEN** a commit is merged to `main`
- **THEN** no workflow updates the test stacks
