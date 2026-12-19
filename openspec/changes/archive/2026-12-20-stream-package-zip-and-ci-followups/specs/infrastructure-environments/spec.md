## MODIFIED Requirements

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
