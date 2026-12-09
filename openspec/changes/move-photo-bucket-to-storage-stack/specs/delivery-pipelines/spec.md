## RENAMED Requirements

FROM: `### Requirement: Platform CD deploys the shared API Gateway through CloudFormation`
TO: `### Requirement: Platform CD deploys the shared infrastructure through CloudFormation`

## MODIFIED Requirements

### Requirement: Backend CD deploys production through CloudFormation

When Backend CI succeeds for a push to `main` and the backend version has no release tag, the Backend CD workflow SHALL check out the commit that Backend CI verified, build the Python image, push it to the production ECR repository with a tag that contains the version and the commit, and update the production photo resources stack with the pushed image digest, passing the stack's parameter file from that commit. The Backend CD workflow SHALL NOT update the production photo storage stack or the production API Gateway stack. When the backend version already has a release tag, the workflow SHALL succeed without building or pushing an image, updating a stack, or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the backend code directory, the photo resources template, and its production parameter file, whether that path changed since the release tag. When the backend version of the verified commit has no release tag and differs from the version declared on the latest `main`, both the build and the deployment SHALL fail without pushing an image or updating a stack. An existing image tag SHALL be reused only when it was built from the same commit. Runs of the Backend CD workflow SHALL be serialized as whole runs. The function memory, timeout, and environment variables and the execution role's policies SHALL come from the templates and SHALL NOT be changed by workflow commands. The workflow SHALL create the release tag on the deployed commit only after the stack update succeeds. Backend CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests. Changes to the photo resources template or its parameter files SHALL trigger Backend CI, which SHALL lint that template and run its contract checks before deployment; any change under `infra/` or `.github/workflows/` SHALL trigger an infrastructure check that lints every template and workflow and is not connected to any deployment; changes to the AI parser template, the API Gateway template, the photo storage template, or the parameter files of the API Gateway and photo storage stacks SHALL NOT trigger Backend CI.

#### Scenario: Release a new backend version

- **GIVEN** `apps/backend/pyproject.toml` has a version without a `backend-v` tag
- **WHEN** a commit that passes Backend CI is pushed to `main`
- **THEN** the production function runs the image identified by the pushed digest, and the `backend-v<version>` tag and Release are created on that commit

##### Example: Function settings come from the template

- **GIVEN** the template defines memory 2048 MB, timeout 120 seconds, and `S3_BUCKET_NAME` set to the bucket name imported from the production photo storage stack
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

- **GIVEN** a commit with version `1.6.2` and a later commit with version `1.6.3` are merged to `main` in that order, and no `backend-v1.6.2` tag exists
- **WHEN** Backend CI for the `1.6.2` commit finishes after the `1.6.3` commit is on `main`
- **THEN** Backend CD for the `1.6.2` commit fails, pushes no image, updates no stack, and creates no tag

#### Scenario: Skip an unchanged backend version

- **GIVEN** the backend version already has a `backend-v` tag
- **WHEN** a commit that changes the photo resources template without bumping the backend version is pushed to `main` and passes Backend CI
- **THEN** Backend CD succeeds, pushes no image, updates no stack, creates no tag or Release, and its notices say which of the three deployed paths changed since the release tag

##### Example: Template changed after backend-v2.0.2

- **GIVEN** `apps/backend/pyproject.toml` declares `2.0.2`, the tag `backend-v2.0.2` exists, and one commit after that tag changed `infra/photo-resources.yaml`
- **WHEN** that commit passes Backend CI on `main`
- **THEN** Backend CD succeeds without building an image, a notice says `backend-v2.0.2` is already released, and the per-path notices mark `infra/photo-resources.yaml` as changed in 1 commit and `apps/backend` and `infra/params/prod-photo-resources.json` as unchanged

#### Scenario: Merge a contract-only change without a version bump

- **GIVEN** the backend version already has a `backend-v` tag
- **WHEN** a commit that changes only the shared template contract checks under `infra/contract/shared/` is pushed to `main`
- **THEN** Backend CI runs on that push, and Backend CD succeeds without pushing an image, updating a stack, or creating a tag

### Requirement: Platform CD deploys the shared infrastructure through CloudFormation

The platform release line SHALL keep its semantic version in `infra/platform/VERSION` and its CloudFormation templates under `infra/platform/`, namely the photo storage template at `infra/platform/photo-storage.yaml` and the API Gateway template at `infra/platform/api-gateway.yaml`, while its parameter files SHALL stay under `infra/params/`. When Platform CI succeeds for a push to `main` and the platform version has no `platform-v<version>` tag, the Platform CD workflow SHALL check out the commit that Platform CI verified and update the production photo storage stack and then the production API Gateway stack through the production deployment role and the production execution role, passing each template and its production parameter file from that commit, without building, loading, or pushing any image, and SHALL NOT update the production photo resources stack or the production AI parser stack. When the production photo storage stack update fails, the workflow SHALL NOT update the production API Gateway stack. The workflow SHALL create the `platform-v<version>` tag and Release on the deployed commit only after both stack updates succeed. When the platform version already has a tag, the workflow SHALL succeed without updating a stack or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the platform template directory and the production parameter files of the photo storage and API Gateway stacks, whether that path changed since the release tag. When the platform version of the verified commit has no tag and differs from the version declared on the latest `main`, the workflow SHALL fail without updating a stack. Runs of the Platform CD workflow SHALL be serialized as whole runs in a group of their own, so that they neither wait for nor replace Backend CD or Backend Go CD runs. Platform CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests, covering the platform templates and version file, the parameter files of the photo storage and API Gateway stacks in both environments, the platform contract checks, and the contract root package, and SHALL lint the platform templates and run their contract checks before deployment; those checks SHALL confirm that the bucket-name export of the photo storage template is the name that the photo resources and AI parser templates import. Changes to the photo storage template or its parameter files SHALL NOT trigger Backend CI or Backend Go CI. Platform CI SHALL only read the repository and SHALL NOT deploy anything.

#### Scenario: Release a platform version

- **GIVEN** `infra/platform/VERSION` declares a version that has no `platform-v` tag
- **WHEN** a commit that passes Platform CI is pushed to `main`
- **THEN** Platform CD updates the `prod-photo-storage` stack from `infra/platform/photo-storage.yaml` with `infra/params/prod-photo-storage.json`, then the `prod-api-gateway` stack from `infra/platform/api-gateway.yaml` with `infra/params/prod-api-gateway.json`, pushes no image, and creates the `platform-v<version>` tag and Release on that commit

##### Example: Take over the imported photo storage stack without changes

- **GIVEN** `prod-photo-storage` was imported and then updated locally from the same `infra/platform/photo-storage.yaml` and `infra/params/prod-photo-storage.json` as a commit that declares platform version `1.1.1`
- **WHEN** Platform CD deploys version `1.1.1`
- **THEN** CloudFormation reports no changes for `prod-photo-storage`, the run succeeds, and the `platform-v1.1.1` tag and Release exist

#### Scenario: Skip an unchanged platform version

- **GIVEN** the platform version already has a `platform-v` tag and no commit since that tag changed `infra/platform/`
- **WHEN** a commit that changes only `infra/params/prod-api-gateway.json` is pushed to `main` and passes Platform CI
- **THEN** Platform CD succeeds, updates no stack, creates no tag or Release, and its notices mark `infra/params/prod-api-gateway.json` as changed and `infra/platform` and `infra/params/prod-photo-storage.json` as unchanged since the release tag

#### Scenario: Leave the Python release line untouched by API Gateway changes

- **WHEN** a commit that changes only `infra/platform/api-gateway.yaml` is merged to `main`
- **THEN** Backend CI does not run, Backend CD does not run, and Platform CI lints the template and runs the platform contract checks

#### Scenario: Leave both function release lines untouched by photo storage changes

- **WHEN** a commit that changes only `infra/platform/photo-storage.yaml` is merged to `main`
- **THEN** neither Backend CI nor Backend Go CI runs, and Platform CI lints the template and confirms that its bucket-name export is the name that `infra/photo-resources.yaml` and `infra/ai-parser.yaml` import

#### Scenario: Do not release the platform after a failed stack update

- **WHEN** the production photo storage stack update or the production API Gateway stack update fails and CloudFormation rolls back
- **THEN** Platform CD fails, no `platform-v` tag or Release is created, and when the photo storage stack update failed, the production API Gateway stack is not updated

#### Scenario: Do not deploy an outdated platform commit

- **GIVEN** a commit with platform version `1.0.1` and a later commit with platform version `1.0.2` are merged to `main` in that order, and no `platform-v1.0.1` tag exists
- **WHEN** Platform CI for the `1.0.1` commit finishes after the `1.0.2` commit is on `main`
- **THEN** Platform CD for the `1.0.1` commit fails and updates no stack
