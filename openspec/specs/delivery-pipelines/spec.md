# delivery-pipelines Specification

## Purpose

Delivery pipelines define how CI checks, version gates, production deployments, and releases run for each component. They keep every release line on the same rules so that a merge never deploys, tags, or releases unless the component's own version says it is new.

## Requirements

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
source: 03-unify-version-rule
updated: 2026-12-05
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend/CLAUDE.md
  - infra/README.md
tests:
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
-->

---
### Requirement: Backend CD deploys production through CloudFormation

When Backend CI succeeds for a push to `main` and the backend version has no release tag, the Backend CD workflow SHALL check out the commit that Backend CI verified, build the Python image, push it to the production ECR repository with a tag that contains the version and the commit, and update the production photo resources stack with the pushed image digest, then update the production API Gateway stack, passing each stack's parameter file from that commit. When the backend version already has a release tag, the workflow SHALL succeed without building or pushing an image, updating a stack, or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the backend code directory, the two shared templates, and their two production parameter files, whether that path changed since the release tag. When the backend version of the verified commit has no release tag and differs from the version declared on the latest `main`, both the build and the deployment SHALL fail without pushing an image or updating a stack. An existing image tag SHALL be reused only when it was built from the same commit. Runs of the Backend CD workflow SHALL be serialized as whole runs. The function memory, timeout, and environment variables and the execution role's policies SHALL come from the templates and SHALL NOT be changed by workflow commands. The workflow SHALL create the release tag on the deployed commit only after both stack updates succeed. Backend CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests. Changes to the shared templates or their parameter files SHALL trigger Backend CI, which SHALL lint the shared templates and run their contract checks before deployment; any change under `infra/` or `.github/workflows/` SHALL trigger an infrastructure check that lints every template and workflow and is not connected to any deployment; changes to the AI parser template SHALL NOT trigger Backend CI.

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

#### Scenario: Skip an unchanged backend version

- **WHEN** a commit that changes a shared template without bumping the backend version is pushed to `main` and passes Backend CI
- **THEN** Backend CD succeeds, pushes no image, updates no stack, creates no tag or Release, and its notices say which of the five deployed paths changed since the release tag

##### Example: Template changed after backend-v2.0.2

- **GIVEN** `apps/backend/pyproject.toml` declares `2.0.2`, the tag `backend-v2.0.2` exists, and one commit after that tag changed `infra/api-gateway.yaml`
- **WHEN** that commit passes Backend CI on `main`
- **THEN** Backend CD succeeds without building an image, a notice says `backend-v2.0.2` is already released, and the per-path notices mark `infra/api-gateway.yaml` as changed in 1 commit and `apps/backend`, `infra/photo-resources.yaml`, `infra/params/prod-photo-resources.json`, and `infra/params/prod-api-gateway.json` as unchanged

#### Scenario: Merge a contract-only change without a version bump

- **GIVEN** the backend version already has a `backend-v` tag
- **WHEN** a commit that changes only the shared template contract checks under `infra/contract/shared/` is pushed to `main`
- **THEN** Backend CI runs on that push, and Backend CD succeeds without pushing an image, updating a stack, or creating a tag

<!-- @trace
source: 03-unify-version-rule
updated: 2026-12-05
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend/CLAUDE.md
  - infra/README.md
tests:
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/web_cd_test.go
-->