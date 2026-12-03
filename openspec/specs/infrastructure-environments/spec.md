# infrastructure-environments Specification

## Purpose

Define the test and production AWS environments with version-controlled CloudFormation templates, adopt the existing production resources without replacing them, keep the Go AI parser compute resources in their own template, keep the values that configure each environment reviewable in version control, deploy each environment through short-lived GitHub OIDC role credentials, and run release workflows only for commits pushed to `main` of this repository.

## Requirements

### Requirement: Environments are defined by shared templates

The repository SHALL define the photo resources and the HTTP API of both environments with the same two CloudFormation templates, selected by an `Environment` parameter that accepts only `test` and `prod`, and SHALL define the Go AI parser function, its role, its log group, and access to the Anthropic secret only in a separate AI parser template. The API Gateway template SHALL own every route of its API: the `/api/photos/agent` route, its integration, and its invoke permission SHALL exist in every environment without a parameter that turns them off, and SHALL reach the Go function through the AI parser stack's export, so the AI parser stack of an environment SHALL exist before its API Gateway stack is created or updated. The photo resources template SHALL NOT contain any Go resource, and the Backend CD workflow SHALL NOT deploy the AI parser template. In every environment, the Python function SHALL receive the same approved image hosts as the Go function. Values fixed by design, namely the model, the approved image hosts, throttling limits, memory, and timeout, SHALL be written in the templates rather than passed as parameters. The public parameters of each stack SHALL be kept in a version-controlled parameter file that every deployment passes explicitly, and only values that embed an account ID or must stay private SHALL be kept from the previous deployment of a stack. The templates and parameter files SHALL NOT contain an AWS account ID or an ARN that embeds an account ID. Resources that hold data or carry an external identifier SHALL be kept when their stack is deleted or they are replaced, except that a newly created resource SHALL be removed when the stack operation that created it rolls back; routes, integrations, and invoke permissions SHALL be deleted together with their template definition.

#### Scenario: Deploy the test environment from the templates

- **GIVEN** test container images and the test parameter files
- **WHEN** an operator deploys the shared photo resources template, then the AI parser template, then the API Gateway template with `Environment` set to `test`
- **THEN** the test API routes `POST /api/photos/agent` to the Go function and `POST /api/photos` to the Python function, both functions use the same test bucket, and a ZIP of an AI job's photos can be packaged and downloaded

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


<!-- @trace
source: 01-manage-all-environments-with-cloudformation, 02-launch-ai-parser-in-production
updated: 2026-12-04
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-backend-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/web-cd.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend-go/VERSION
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/web/.env.example
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - apps/web/src/components/blog-input/BlogInputForm.tsx
  - apps/web/src/components/blog-input/LeoKitBlogControls.tsx
  - apps/web/src/lib/config/api.ts
  - apps/web/src/lib/stores/use-blog-input-store.ts
  - apps/web/src/vite-env.d.ts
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
  - infra/params/prod-ai-parser.json
  - infra/params/prod-api-gateway.json
  - infra/params/prod-photo-resources.json
  - infra/params/test-ai-parser.json
  - infra/params/test-api-gateway.json
  - infra/params/test-photo-resources.json
  - infra/photo-resources.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - apps/web/src/__tests__/components/blog-input/BlogInputForm.test.tsx
  - apps/web/src/__tests__/lib/api/client.test.ts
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
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/workflows_test.go
-->

---
### Requirement: Production resources are adopted without replacement

The production API Gateway, Python Lambda function, its execution role and managed policy, S3 bucket, and log group SHALL be managed by the production stacks, and the production ECR repository by the account bootstrap stack, all adopted through resource import rather than recreated, and through the production CloudFormation execution role. The production API base URL, function name, bucket name, and objects stored in the bucket SHALL stay the same. The templates SHALL reproduce every production property that differs from its default, so that drift detection on the production stacks reports no differences, and the API Gateway integrations, which drift detection does not cover, SHALL match the recorded inventory. After adoption, a reviewed stack update SHALL remove the entry points that no client uses: the production function SHALL NOT have a function URL or a permission that lets any principal invoke it, and the production API SHALL NOT have the `ANY /naver-blog-image-downloader` route created by the Lambda console. The production stacks and the account bootstrap stack SHALL have termination protection enabled, and no deployment role or execution role SHALL be allowed to delete a stack.

#### Scenario: Keep the production API after adoption

- **GIVEN** the production resources are adopted and the reviewed update has been applied
- **WHEN** a user submits an article, polls its status, and packages photos through the existing production API base URL
- **THEN** every request succeeds and acts on the same function and bucket as before the import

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
### Requirement: Release workflows run only for commits pushed to main

Every workflow that deploys to production or creates a release tag, including the Backend CD and Web CD workflows, SHALL run its jobs only when the triggering CI run succeeded for a `push` event on the `main` branch of this repository, and each job that checks out the triggering commit SHALL fail before using it unless that commit is contained in `main`. A CI run for a pull request, including one from a fork whose branch is named `main`, SHALL NOT cause any deployment, tag, or Release.

#### Scenario: Ignore a fork pull request that passes CI

- **GIVEN** a pull request from a fork whose branch is named `main` passes Backend CI and Web CI
- **WHEN** Backend CD and Web CD are triggered by those runs
- **THEN** no job runs, and no image is pushed, no stack is updated, and no tag or Release is created

#### Scenario: Release from a push to main

- **WHEN** a commit pushed to `main` of this repository passes Web CI and the web version has no `web-v` tag
- **THEN** Web CD creates the `web-v<version>` tag and Release on that commit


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
### Requirement: Backend CD deploys production through CloudFormation

When Backend CI succeeds for a push to `main` and the backend version has no release tag, the Backend CD workflow SHALL check out the commit that Backend CI verified, build the Python image, push it to the production ECR repository with a tag that contains the version and the commit, and update the production photo resources stack with the pushed image digest, then update the production API Gateway stack, passing each stack's parameter file from that commit. When the backend version already has a release tag, the workflow SHALL fail without pushing an image or updating a stack. When the backend version of the verified commit differs from the version declared on the latest `main`, both the build and the deployment SHALL fail without pushing an image or updating a stack. An existing image tag SHALL be reused only when it was built from the same commit. Runs of the Backend CD workflow SHALL be serialized as whole runs. The function memory, timeout, and environment variables and the execution role's policies SHALL come from the templates and SHALL NOT be changed by workflow commands. The workflow SHALL create the release tag on the deployed commit only after both stack updates succeed. Changes to the shared templates or their parameter files SHALL trigger Backend CI, which SHALL lint the shared templates and run their contract checks before deployment; any change under `infra/` or `.github/workflows/` SHALL trigger an infrastructure check that lints every template and workflow and is not connected to any deployment; changes to the AI parser template SHALL NOT trigger Backend CI.

#### Scenario: Release a new backend version

- **GIVEN** `apps/backend/pyproject.toml` has a version without a `backend-v` tag
- **WHEN** a commit that passes Backend CI is pushed to `main`
- **THEN** the production function runs the image identified by the pushed digest, and the `backend-v<version>` tag and Release are created on that commit

##### Example: Function settings come from the template

- **GIVEN** the template defines memory 2048 MB, timeout 120 seconds, and `S3_BUCKET_NAME` set to the production bucket parameter
- **WHEN** the Backend CD workflow deploys version `1.6.1`
- **THEN** the production function has memory 2048 MB, timeout 120 seconds, and that `S3_BUCKET_NAME`, and the workflow ran no `update-function-configuration` command and no IAM policy command

#### Scenario: Deploy a fix that kept the same version

- **GIVEN** an image tagged with version `1.6.1` and an earlier commit exists because that deployment failed
- **WHEN** a later commit with the same version passes Backend CI on `main`
- **THEN** Backend CD pushes a new image tagged with `1.6.1` and the later commit and deploys that image

#### Scenario: Do not release after a failed stack update

- **WHEN** the production stack update fails and CloudFormation rolls back
- **THEN** the workflow fails and no release tag or Release is created

#### Scenario: Leave the Python production stacks untouched by AI parser template changes

- **WHEN** a commit that changes only the AI parser template is merged to `main`
- **THEN** Backend CI does not run, Backend CD does not deploy, and the infrastructure check lints the template

#### Scenario: Do not deploy an outdated commit

- **GIVEN** a commit with version `1.6.2` and a later commit with version `1.6.3` are merged to `main` in that order
- **WHEN** Backend CI for the `1.6.2` commit finishes after the `1.6.3` commit is on `main`
- **THEN** Backend CD for the `1.6.2` commit fails, pushes no image, updates no stack, and creates no tag

#### Scenario: Fail on an unchanged backend version

- **WHEN** a commit that changes a shared template without bumping the backend version is pushed to `main` and passes Backend CI
- **THEN** Backend CD fails, pushes no image, and updates no stack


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

A test deployment workflow SHALL run only when triggered manually from `main` with a branch or commit to deploy, which it SHALL resolve to a commit SHA. The resolved commit SHALL be reachable from a branch or tag of this repository; a commit that exists only on a fork or a pull request SHALL be rejected before any image is built. It SHALL use the templates and parameter files from `main`, build the Go and Python images from that commit in a job without deployment credentials, push them to the test ECR repositories with tags unique to the run, and update the test photo resources, test AI parser, and test API Gateway stacks in that order. The test API ID SHALL NOT be passed through workflow environment variables, step outputs, or stack exports. The run summary SHALL report the deployed commit SHA, image digests, and stack states, and SHALL NOT include the test API ID or base URL. The test stage SHALL be throttled. Merging to `main` SHALL NOT deploy the test environment.

#### Scenario: Deploy a feature branch to the test environment

- **WHEN** an operator triggers the test deployment workflow from `main` with a feature branch as input
- **THEN** the test stacks run images built from that branch's commit with templates from `main`, and the run summary shows the deployed commit SHA without the test API ID or base URL

#### Scenario: Reject a commit that exists only on a fork

- **WHEN** an operator triggers the test deployment workflow from `main` with the SHA of a commit that is not on any branch or tag of this repository
- **THEN** the workflow fails before building an image and no test stack is updated

#### Scenario: Block a test deployment started from a feature branch

- **WHEN** an operator triggers the test deployment workflow from a feature branch
- **THEN** GitHub blocks the deployment job before it can request an OIDC token

#### Scenario: Leave the test environment unchanged on merge

- **WHEN** a commit is merged to `main`
- **THEN** no workflow updates the test stacks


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
### Requirement: Python self-invocation accepts qualified function ARNs

The production and test Python execution roles SHALL allow asynchronous invocation of their own function both by its unqualified ARN and by any qualified ARN of that function.

#### Scenario: Self-invoke through a qualified ARN

- **GIVEN** the Python function was invoked through a qualified ARN of itself, such as an alias
- **WHEN** the function submits its background worker with `context.invoked_function_arn`
- **THEN** the invocation is allowed and the worker runs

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