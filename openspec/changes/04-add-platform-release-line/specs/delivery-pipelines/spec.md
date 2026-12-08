## MODIFIED Requirements

### Requirement: Backend CD deploys production through CloudFormation

When Backend CI succeeds for a push to `main` and the backend version has no release tag, the Backend CD workflow SHALL check out the commit that Backend CI verified, build the Python image, push it to the production ECR repository with a tag that contains the version and the commit, and update the production photo resources stack with the pushed image digest, passing the stack's parameter file from that commit. The Backend CD workflow SHALL NOT update the production API Gateway stack. When the backend version already has a release tag, the workflow SHALL succeed without building or pushing an image, updating a stack, or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the backend code directory, the photo resources template, and its production parameter file, whether that path changed since the release tag. When the backend version of the verified commit has no release tag and differs from the version declared on the latest `main`, both the build and the deployment SHALL fail without pushing an image or updating a stack. An existing image tag SHALL be reused only when it was built from the same commit. Runs of the Backend CD workflow SHALL be serialized as whole runs. The function memory, timeout, and environment variables and the execution role's policies SHALL come from the templates and SHALL NOT be changed by workflow commands. The workflow SHALL create the release tag on the deployed commit only after the stack update succeeds. Backend CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests. Changes to the photo resources template or its parameter files SHALL trigger Backend CI, which SHALL lint that template and run its contract checks before deployment; any change under `infra/` or `.github/workflows/` SHALL trigger an infrastructure check that lints every template and workflow and is not connected to any deployment; changes to the AI parser template, the API Gateway template, or the API Gateway parameter files SHALL NOT trigger Backend CI.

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

## ADDED Requirements

### Requirement: Platform CD deploys the shared API Gateway through CloudFormation

The platform release line SHALL keep its semantic version in `infra/platform/VERSION` and its CloudFormation templates under `infra/platform/`, starting with the API Gateway template at `infra/platform/api-gateway.yaml`, while its parameter files SHALL stay under `infra/params/`. When Platform CI succeeds for a push to `main` and the platform version has no `platform-v<version>` tag, the Platform CD workflow SHALL check out the commit that Platform CI verified and update the production API Gateway stack through the production deployment role and the production execution role, passing the template and its production parameter file from that commit, without building, loading, or pushing any image, and SHALL NOT update the production photo resources stack or the production AI parser stack. The workflow SHALL create the `platform-v<version>` tag and Release on the deployed commit only after the stack update succeeds. When the platform version already has a tag, the workflow SHALL succeed without updating a stack or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the platform template directory and the production API Gateway parameter file, whether that path changed since the release tag. When the platform version of the verified commit has no tag and differs from the version declared on the latest `main`, the workflow SHALL fail without updating a stack. Runs of the Platform CD workflow SHALL be serialized as whole runs in a group of their own, so that they neither wait for nor replace Backend CD or Backend Go CD runs. Platform CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests, covering the platform templates and version file, the two API Gateway parameter files, the platform contract checks, and the contract root package, and SHALL lint the platform templates and run their contract checks before deployment. Platform CI SHALL only read the repository and SHALL NOT deploy anything.

#### Scenario: Release the first platform version

- **GIVEN** `infra/platform/VERSION` declares `1.0.0` and no `platform-v` tag exists
- **WHEN** a commit that passes Platform CI is pushed to `main`
- **THEN** Platform CD updates the `prod-api-gateway` stack from `infra/platform/api-gateway.yaml` with `infra/params/prod-api-gateway.json`, pushes no image, and creates the `platform-v1.0.0` tag and Release on that commit

##### Example: Take over the stack without changes

- **GIVEN** the parsed content of `infra/platform/api-gateway.yaml` equals the API Gateway template that `backend-v2.0.2` deployed, and `infra/params/prod-api-gateway.json` is unchanged since that tag
- **WHEN** Platform CD deploys version `1.0.0`
- **THEN** CloudFormation reports no changes for `prod-api-gateway`, the run succeeds, and the `platform-v1.0.0` tag and Release exist

#### Scenario: Skip an unchanged platform version

- **GIVEN** the platform version already has a `platform-v` tag and no commit since that tag changed `infra/platform/`
- **WHEN** a commit that changes only `infra/params/prod-api-gateway.json` is pushed to `main` and passes Platform CI
- **THEN** Platform CD succeeds, updates no stack, creates no tag or Release, and its notices mark `infra/params/prod-api-gateway.json` as changed and `infra/platform` as unchanged since the release tag

#### Scenario: Leave the Python release line untouched by API Gateway changes

- **WHEN** a commit that changes only `infra/platform/api-gateway.yaml` is merged to `main`
- **THEN** Backend CI does not run, Backend CD does not run, and Platform CI lints the template and runs the platform contract checks

#### Scenario: Do not release the platform after a failed stack update

- **WHEN** the production API Gateway stack update fails and CloudFormation rolls back
- **THEN** Platform CD fails and no `platform-v` tag or Release is created

#### Scenario: Do not deploy an outdated platform commit

- **GIVEN** a commit with platform version `1.0.1` and a later commit with platform version `1.0.2` are merged to `main` in that order, and no `platform-v1.0.1` tag exists
- **WHEN** Platform CI for the `1.0.1` commit finishes after the `1.0.2` commit is on `main`
- **THEN** Platform CD for the `1.0.1` commit fails and updates no stack

### Requirement: Skipped releases warn when the version declared on main has no tag

When Backend CD, Backend Go CD, or Platform CD skips a run because the version of the verified commit already has a release tag, the run SHALL read the version declared in the same version file on the latest `main`. When that version has no tag with the same release-line prefix, the run SHALL report a warning that names that version and its missing tag, tells the operator to wait first for any CI run of the latest `main` commit and any CD run that is still in progress or waiting, and otherwise to re-run the cancelled or failed CD run for that version. When the version file on the latest `main` cannot be read as a three-part version, the run SHALL instead report a warning that names the version file and states that whether the version declared on `main` is released cannot be confirmed. The skipped run SHALL still succeed without building an image, updating a stack, or creating a tag or Release, whether or not the warning is reported. When the version declared on `main` already has a tag, the skipped run SHALL NOT report that warning.

#### Scenario: Warn after a skipped run replaces a waiting deployment

- **GIVEN** a Backend CD run for a newly bumped version was waiting and was replaced by a later-queued run for an older commit whose version is already released
- **WHEN** the replacing run skips
- **THEN** it succeeds and reports a warning that the version declared on `main` has no tag

##### Example: Main declares 2.0.3 after backend-v2.0.2

- **GIVEN** the tag `backend-v2.0.2` exists, `apps/backend/pyproject.toml` on the latest `main` declares `2.0.3`, and no `backend-v2.0.3` tag exists
- **WHEN** a Backend CD run for a commit that declares `2.0.2` skips
- **THEN** the run succeeds, builds no image, and reports a warning that names `2.0.3` and `backend-v2.0.3`

#### Scenario: Stay quiet when the version on main is released

- **GIVEN** the version declared on the latest `main` already has its release tag
- **WHEN** a run skips because its own version is already released
- **THEN** the run reports the skip notices and no warning about an undeployed version

#### Scenario: Warn when the version on main cannot be read

- **GIVEN** the version file on the latest `main` is missing or does not declare a three-part version
- **WHEN** a run skips because its own version is already released
- **THEN** the run succeeds and reports a warning that names the version file and states that the release state of the version on `main` cannot be confirmed
