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

When Backend CI succeeds for a push to `main` and the backend version has no release tag, the Backend CD workflow SHALL check out the commit that Backend CI verified, build the Python image, push it to the production ECR repository with a tag that contains the version and the commit, and update the production photo resources stack with the pushed image digest, passing the stack's parameter file from that commit. The Backend CD workflow SHALL NOT update the production photo storage stack or the production API Gateway stack. When the backend version already has a release tag, the workflow SHALL succeed without building or pushing an image, updating a stack, or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the backend code directory, the photo resources template, and its production parameter file, whether that path changed since the release tag, and SHALL report a warning when the deployed content of the verified commit differs from that of the commit the release tag points to, as defined by the requirement "Release workflows deploy only the latest content of a version". When the backend version of the verified commit has no release tag and differs from the version declared on the latest `main`, both the build and the deployment SHALL fail without pushing an image or updating a stack. When that version has no release tag and equals the version declared on the latest `main` but the deployed content of the verified commit differs from that of the latest `main`, the build or the deployment SHALL fail as defined by the requirement "Release workflows deploy only the latest content of a version". An existing image tag SHALL be reused only when it was built from the same commit. Runs of the Backend CD workflow SHALL be serialized as whole runs. The function memory, timeout, and environment variables and the execution role's policies SHALL come from the templates and SHALL NOT be changed by workflow commands. The workflow SHALL create the release tag on the deployed commit only after the stack update succeeds. Backend CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests. Changes to the photo resources template or its parameter files SHALL trigger Backend CI, which SHALL lint that template and run its contract checks before deployment; any change under `infra/` or `.github/workflows/` SHALL trigger an infrastructure check that lints every template and workflow and is not connected to any deployment; changes to the AI parser template, the API Gateway template, the photo storage template, or the parameter files of the API Gateway and photo storage stacks SHALL NOT trigger Backend CI.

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
- **THEN** Backend CD succeeds, pushes no image, updates no stack, creates no tag or Release, and its notices say which of the three deployed paths changed since the release tag, and it reports a warning that the deployed content changed since the release tag

##### Example: Template changed after backend-v2.0.2

- **GIVEN** `apps/backend/pyproject.toml` declares `2.0.2`, the tag `backend-v2.0.2` exists, and one commit after that tag changed `infra/photo-resources.yaml`
- **WHEN** that commit passes Backend CI on `main`
- **THEN** Backend CD succeeds without building an image, a notice says `backend-v2.0.2` is already released, and the per-path notices mark `infra/photo-resources.yaml` as changed in 1 commit and `apps/backend` and `infra/params/prod-photo-resources.json` as unchanged, and a warning names `backend-v2.0.2` and lists `infra/photo-resources.yaml`

#### Scenario: Merge a contract-only change without a version bump

- **GIVEN** the backend version already has a `backend-v` tag
- **WHEN** a commit that changes only the shared template contract checks under `infra/contract/shared/` is pushed to `main`
- **THEN** Backend CI runs on that push, and Backend CD succeeds without pushing an image, updating a stack, or creating a tag, and reports no warning that the deployed content changed


<!-- @trace
source: block-stale-same-version-release
updated: 2026-12-13
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - .github/workflows/release-component.yml
  - CLAUDE.md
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
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_component_test.go
-->

---
### Requirement: Platform CD deploys the shared infrastructure through CloudFormation

The platform release line SHALL keep its semantic version in `infra/platform/VERSION` and its CloudFormation templates under `infra/platform/`, namely the photo storage template at `infra/platform/photo-storage.yaml` and the API Gateway template at `infra/platform/api-gateway.yaml`, while its parameter files SHALL stay under `infra/params/`. When Platform CI succeeds for a push to `main` and the platform version has no `platform-v<version>` tag, the Platform CD workflow SHALL check out the commit that Platform CI verified and update the production photo storage stack and then the production API Gateway stack through the production deployment role and the production execution role, passing each template and its production parameter file from that commit, without building, loading, or pushing any image, and SHALL NOT update the production photo resources stack or the production AI parser stack. When the production photo storage stack update fails, the workflow SHALL NOT update the production API Gateway stack. The workflow SHALL create the `platform-v<version>` tag and Release on the deployed commit only after both stack updates succeed. When the platform version already has a tag, the workflow SHALL succeed without updating a stack or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the platform template directory and the production parameter files of the photo storage and API Gateway stacks, whether that path changed since the release tag, and SHALL report a warning when the deployed content of the verified commit differs from that of the commit the release tag points to, as defined by the requirement "Release workflows deploy only the latest content of a version". When the platform version of the verified commit has no tag and differs from the version declared on the latest `main`, the workflow SHALL fail without updating a stack. When that version has no tag and equals the version declared on the latest `main` but the deployed content of the verified commit differs from that of the latest `main`, the workflow SHALL fail without updating a stack as defined by the requirement "Release workflows deploy only the latest content of a version". Runs of the Platform CD workflow SHALL be serialized as whole runs in a group of their own, so that they neither wait for nor replace Backend CD or Backend Go CD runs. Platform CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests, covering the platform templates and version file, the parameter files of the photo storage and API Gateway stacks in both environments, the platform contract checks, and the contract root package, and SHALL lint the platform templates and run their contract checks before deployment; those checks SHALL confirm that the bucket-name export of the photo storage template is the name that the photo resources template imports and that the AI parser template imports nothing from the photo storage template. Changes to the photo storage template or its parameter files SHALL NOT trigger Backend CI or Backend Go CI. Platform CI SHALL only read the repository and SHALL NOT deploy anything.

#### Scenario: Release a platform version

- **GIVEN** `infra/platform/VERSION` declares a version that has no `platform-v` tag
- **WHEN** a commit that passes Platform CI is pushed to `main`
- **THEN** Platform CD updates the `prod-photo-storage` stack from `infra/platform/photo-storage.yaml` with `infra/params/prod-photo-storage.json`, then the `prod-api-gateway` stack from `infra/platform/api-gateway.yaml` with `infra/params/prod-api-gateway.json`, pushes no image, and creates the `platform-v<version>` tag and Release on that commit

##### Example: Take over the imported photo storage stack without changes

<!-- 只能在真實環境驗證，沒有自動化測試。證據：change move-photo-bucket-to-storage-stack 任務 4.6。delta spec 帶到這個範例時，要保留這則註解，並在 tasks.md 寫 spectra-exclude。 -->

- **GIVEN** `prod-photo-storage` was imported and then updated locally from the same `infra/platform/photo-storage.yaml` and `infra/params/prod-photo-storage.json` as a commit that declares platform version `1.1.1`
- **WHEN** Platform CD deploys version `1.1.1`
- **THEN** CloudFormation reports no changes for `prod-photo-storage`, the run succeeds, and the `platform-v1.1.1` tag and Release exist

#### Scenario: Skip an unchanged platform version

- **GIVEN** the platform version already has a `platform-v` tag and no commit since that tag changed `infra/platform/`
- **WHEN** a commit that changes only `infra/params/prod-api-gateway.json` is pushed to `main` and passes Platform CI
- **THEN** Platform CD succeeds, updates no stack, creates no tag or Release, and its notices mark `infra/params/prod-api-gateway.json` as changed and `infra/platform` and `infra/params/prod-photo-storage.json` as unchanged since the release tag, and a warning names the release tag and lists `infra/params/prod-api-gateway.json`

#### Scenario: Leave the Python release line untouched by API Gateway changes

- **WHEN** a commit that changes only `infra/platform/api-gateway.yaml` is merged to `main`
- **THEN** Backend CI does not run, Backend CD does not run, and Platform CI lints the template and runs the platform contract checks

#### Scenario: Leave both function release lines untouched by photo storage changes

- **WHEN** a commit that changes only `infra/platform/photo-storage.yaml` is merged to `main`
- **THEN** neither Backend CI nor Backend Go CI runs, and Platform CI lints the template and confirms that its bucket-name export is the name that `infra/photo-resources.yaml` imports and that `infra/ai-parser.yaml` imports nothing from it

#### Scenario: Do not release the platform after a failed stack update

- **WHEN** the production photo storage stack update or the production API Gateway stack update fails and CloudFormation rolls back
- **THEN** Platform CD fails, no `platform-v` tag or Release is created, and when the photo storage stack update failed, the production API Gateway stack is not updated

#### Scenario: Do not deploy an outdated platform commit

- **GIVEN** a commit with platform version `1.0.1` and a later commit with platform version `1.0.2` are merged to `main` in that order, and no `platform-v1.0.1` tag exists
- **WHEN** Platform CI for the `1.0.1` commit finishes after the `1.0.2` commit is on `main`
- **THEN** Platform CD for the `1.0.1` commit fails and updates no stack


<!-- @trace
source: 02-switch-go-to-job-service
updated: 2026-12-17
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - .github/workflows/release-component.yml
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
  - apps/backend/pyproject.toml
  - apps/backend/uv.lock
  - contracts/job/README.md
  - contracts/job/operations.json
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
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
-->

---
### Requirement: Skipped releases warn when the version declared on main has no tag

When Backend CD, Backend Go CD, Platform CD, or Web CD skips a run because the version of the verified commit already has a release tag, the run SHALL read the version declared in the same version file on the latest `main`. When that version has no tag with the same release-line prefix, the run SHALL report a warning that names that version and its missing tag, tells the operator to wait first for any CI run of the latest `main` commit and any CD run that is still in progress or waiting, and otherwise to re-run the cancelled or failed CD run for that version. When the version file on the latest `main` cannot be read as a three-part version, the run SHALL instead report a warning that names the version file and states that whether the version declared on `main` is released cannot be confirmed. The skipped run SHALL still succeed without building an image or a GitHub Pages artifact, updating a stack, deploying GitHub Pages, or creating a tag or Release, whether or not the warning is reported. When the version declared on `main` already has a tag, the skipped run SHALL NOT report that warning.

#### Scenario: Warn after a skipped run replaces a waiting deployment

- **GIVEN** a Backend CD run for a newly bumped version was waiting and was replaced by a later-queued run for an older commit whose version is already released
- **WHEN** the replacing run skips
- **THEN** it succeeds and reports a warning that the version declared on `main` has no tag

##### Example: Main declares 2.0.3 after backend-v2.0.2

- **GIVEN** the tag `backend-v2.0.2` exists, `apps/backend/pyproject.toml` on the latest `main` declares `2.0.3`, and no `backend-v2.0.3` tag exists
- **WHEN** a Backend CD run for a commit that declares `2.0.2` skips
- **THEN** the run succeeds, builds no image, and reports a warning that names `2.0.3` and `backend-v2.0.3`

##### Example: Main declares 1.8.3 after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` exists, `apps/web/package.json` on the latest `main` declares `1.8.3`, and no `web-v1.8.3` tag exists
- **WHEN** a Web CD run for a commit that declares `1.8.2` skips
- **THEN** the run succeeds, deploys nothing to GitHub Pages, and reports a warning that names `1.8.3` and `web-v1.8.3`

#### Scenario: Stay quiet when the version on main is released

- **GIVEN** the version declared on the latest `main` already has its release tag, and the deployed content of the skipped commit equals that of the commit its own release tag points to
- **WHEN** a run skips because its own version is already released
- **THEN** the run reports the skip notices and no warning about an undeployed version

#### Scenario: Warn when the version on main cannot be read

- **GIVEN** the version file on the latest `main` is missing or does not declare a three-part version
- **WHEN** a run skips because its own version is already released
- **THEN** the run succeeds and reports a warning that names the version file and states that the release state of the version on `main` cannot be confirmed


<!-- @trace
source: 02-align-web-delivery-pipeline
updated: 2026-12-14
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/deploy-test.yml
  - .github/workflows/infra-ci.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/platform-ci.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/backend-go/README.md
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
  - infra/ai-parser.yaml
  - infra/contract/account_ids.go
  - infra/contract/aiparser/doc.go
  - infra/contract/collect.go
  - infra/contract/deletion.go
  - infra/contract/doc.go
  - infra/contract/environment_view.go
  - infra/contract/platform/doc.go
  - infra/contract/platform/paths.go
  - infra/contract/public_entry.go
  - infra/contract/retired_whats_new.go
  - infra/contract/shared/doc.go
  - infra/contract/shared/paths.go
  - infra/contract/values.go
  - infra/platform/VERSION
  - infra/platform/api-gateway.yaml
tests:
  - apps/backend-go/infra_contract_test.go
  - infra/contract/account/identifiers_test.go
  - infra/contract/aiparser/ai_parser_test.go
  - infra/contract/aiparser/helpers_test.go
  - infra/contract/deletion_test.go
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/helpers_test.go
  - infra/contract/platform/public_entry_test.go
  - infra/contract/public_entry_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/shared/public_entry_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_pages_test.go
  - infra/contract/workflows/deploy_test_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_build_rules_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/output_limit_test.go
  - infra/contract/workflows/permission_rules_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/process_group_other_test.go
  - infra/contract/workflows/process_group_unix_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Release workflows deploy only the latest content of a version

Backend CD, Backend Go CD, and Platform CD through their shared deployment workflow, and Web CD, SHALL compare the deployed content of the verified commit, not only its version. The deployed content of a release line SHALL consist of the template and the production parameter file of every stack the line updates and, for a release line that builds an image, the image sources the line declares: for Backend CD `apps/backend/Dockerfile`, `apps/backend/.dockerignore`, `apps/backend/Dockerfile.dockerignore`, `apps/backend/pyproject.toml`, `apps/backend/uv.lock`, and `apps/backend/src`; for Backend Go CD everything under `apps/backend-go` except files ending in `_test.go`, the `testdata` directory, and files ending in `.md`. An image source that exists in neither compared commit SHALL count as unchanged, and adding it SHALL count as a change of the deployed content. The deployed content of Web CD, which updates no stack, SHALL be everything under `apps/web` except the `apps/web/src/__tests__` directory, `apps/web/CLAUDE.md`, and `apps/web/.env.example`. When the version of the verified commit has no release tag and equals the version declared on the latest `main`, the build SHALL fail before building or pushing an image, or before building the GitHub Pages artifact, when the deployed content of the verified commit differs from that of the latest `main`. For a release line that updates stacks, the deployment SHALL check again before obtaining AWS credentials and SHALL fail without pushing an image or updating a stack when it differs. Web CD SHALL NOT check again before deploying GitHub Pages, because its deployment job checks out no repository content. A failed run SHALL create no tag or Release, and its error SHALL list the differing files and tell the operator that the CD run of the latest `main` commit deploys that version. After the stacks are updated or GitHub Pages is deployed, and before the release tag is created, the release SHALL fetch the latest `main` once more. When that `main` declares a different version and the release runs in the same attempt as the deployment, the release SHALL create the release tag and Release of the deployed version. When that `main` declares the same version, the release SHALL compare the deployed content with that of that `main` and, when it differs, SHALL fail without creating the release tag or Release; its error SHALL state that production already runs the content of the verified commit and that the CD run of a later commit on `main` deploys that version and creates the release tag, and SHALL list the differing files. When `main` cannot be fetched, its version cannot be read, or the content cannot be compared, the release SHALL fail without creating the release tag or Release, and its error SHALL tell the operator to re-run all jobs of the run after fixing the cause. When the release tag already exists when the release starts, the release SHALL follow the requirement "Releases complete an existing release tag without moving it" before refusing a re-run of only the release and instead of these comparisons. When the release tag does not exist and only the release is re-run, the release SHALL follow the requirement "Releases refuse a re-run of only the release" instead of these comparisons. A commit with the same version and different deployed content that reaches `main` after that last fetch is not part of the comparison; its CD run skips and reports the warning described below. When the version of the verified commit already has a release tag, the run SHALL still skip and succeed. It SHALL report one warning that names the release tag, states that the listed files differ from the released content and need another version bump to be deployed, and lists those files, when the commit the release tag points to is an ancestor of the verified commit and the deployed content of the two commits differs. It SHALL NOT report that warning when the deployed content is the same, or when the verified commit is an ancestor of the commit the release tag points to; in the latter case it SHALL state that the release tag already contains the content of the verified commit. A release line that declares image sources outside its build context, declares image sources without building an image, or builds an image without declaring image sources SHALL fail before building.

#### Scenario: Do not deploy content that main has replaced under the same version

- **GIVEN** commit A declares a version without a release tag and commit B, merged to `main` after A, declares the same version and changes the deployed content
- **WHEN** the CD run for commit A starts after commit B is on `main`
- **THEN** the run for A fails without building or pushing an image, updating a stack, building or deploying GitHub Pages, or creating a tag, its error lists the files B changed, and the run for B deploys and creates the release tag on B

##### Example: A parameter fix merged before the platform release

- **GIVEN** commit A bumps `infra/platform/VERSION` to `1.0.1`, commit B changes `infra/params/prod-api-gateway.json` and keeps `1.0.1`, both are on `main`, and no `platform-v1.0.1` tag exists
- **WHEN** Platform CD runs for commit A
- **THEN** it fails, updates no stack, creates no `platform-v1.0.1` tag, and its error lists `infra/params/prod-api-gateway.json`

##### Example: A .dockerignore fix merged before the backend release

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and changes only `apps/backend/.dockerignore`, both are on `main`, and no `backend-v2.1.8` tag exists
- **WHEN** Backend CD runs for commit A
- **THEN** it fails before building an image, creates no `backend-v2.1.8` tag, and its error lists `apps/backend/.dockerignore`

##### Example: A Dockerfile.dockerignore added before the backend release

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and only adds `apps/backend/Dockerfile.dockerignore`, both are on `main`, and no `backend-v2.1.8` tag exists
- **WHEN** Backend CD runs for commit A
- **THEN** it fails before building an image, creates no `backend-v2.1.8` tag, and its error lists `apps/backend/Dockerfile.dockerignore`

##### Example: A page fix merged before the web release

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2`, commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`, both are on `main`, and no `web-v1.8.2` tag exists
- **WHEN** Web CD runs for commit A
- **THEN** it fails before building the GitHub Pages artifact, deploys nothing, creates no `web-v1.8.2` tag, and its error lists `apps/web/src/App.tsx`

#### Scenario: Check the content again before deploying

- **GIVEN** the build of commit A found the same deployed content as the latest `main`, and A belongs to a release line that updates stacks
- **WHEN** commit B with the same version and different deployed content reaches `main` before the deployment of A obtains AWS credentials
- **THEN** the deployment of A fails without pushing an image, updating a stack, or creating a tag

#### Scenario: Do not create the release when main changed during the deployment

- **GIVEN** the deployment of commit A passed its content checks and updated the stacks or deployed GitHub Pages, and its version has no release tag
- **WHEN** the `main` that the release of A fetches before creating the release tag contains commit B with the same version and different deployed content
- **THEN** the release of A fails without creating the release tag or Release, its error lists the files B changed, and the run for B deploys and creates the release tag on B

##### Example: A Go fix merged during the stack update

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.7`, the deployment of A updated `prod-ai-parser`, and commit B keeps `1.0.7` and changes `apps/backend-go/article.go`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it fails, creates no `backend-go-v1.0.7` tag or Release, and its error lists `apps/backend-go/article.go`

##### Example: A page fix merged during the GitHub Pages deployment

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2`, Web CD deployed A to GitHub Pages, and commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it fails, creates no `web-v1.8.2` tag or Release, and its error lists `apps/web/src/App.tsx`, and the Web CD run for B deploys B and creates `web-v1.8.2` on B

#### Scenario: Release the deployed version when main moved to a newer version

- **GIVEN** the deployment of commit A updated the stacks for a version without a release tag
- **WHEN** the `main` that the release of A, running in the same attempt as the deployment, fetches contains commit B that declares a different version
- **THEN** the release of A creates the release tag and Release of its version on A

##### Example: A Go version bump merged during the stack update

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.7`, the deployment of A updated `prod-ai-parser`, and commit B bumps `apps/backend-go/VERSION` to `1.0.8` and changes `apps/backend-go/article.go`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it creates `backend-go-v1.0.7` on commit A, and the run for B deploys `1.0.8`

#### Scenario: Deploy when only content outside the deployed content changed

- **GIVEN** commit A declares a version without a release tag and commit B, merged after A with the same version, changes only files outside the deployed content
- **WHEN** the CD run for commit A starts after commit B is on `main`
- **THEN** the run for A deploys and creates the release tag on A

##### Example: A Go test change after the Go version bump

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.6` and commit B keeps `1.0.6` and changes only `apps/backend-go/parser_test.go` and `apps/backend-go/README.md`
- **WHEN** Backend Go CD runs for commit A after commit B is on `main`
- **THEN** it deploys commit A and creates `backend-go-v1.0.6` on commit A

##### Example: A web test change after the web version bump

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2` and commit B keeps `1.8.2` and changes only `apps/web/src/__tests__/routes.test.tsx` and `apps/web/CLAUDE.md`
- **WHEN** Web CD runs for commit A after commit B is on `main`
- **THEN** it deploys commit A to GitHub Pages and creates `web-v1.8.2` on commit A

#### Scenario: Warn when a released version's deployed content changed

- **GIVEN** the release tag of the version points to commit A and commit B, merged after A, keeps that version and changes the deployed content
- **WHEN** the CD run for commit B skips because the release tag exists
- **THEN** the run succeeds without building an image or a GitHub Pages artifact, updating a stack, deploying GitHub Pages, or creating a tag, and reports one warning that names the release tag and lists the files B changed

##### Example: A template fix after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and changes `infra/photo-resources.yaml` and `apps/backend/src/app.py`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-v2.1.7` and lists `infra/photo-resources.yaml` and `apps/backend/src/app.py`

##### Example: A Dockerfile.dockerignore added after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and only adds `apps/backend/Dockerfile.dockerignore`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-v2.1.7` and lists `apps/backend/Dockerfile.dockerignore`

##### Example: A fix merged after the last check before the release tag

- **GIVEN** the release of commit A for `1.0.7` fetched `main` before commit B was merged, commit B keeps `1.0.7` and changes `apps/backend-go/article.go`, and `backend-go-v1.0.7` was created on A
- **WHEN** Backend Go CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-go-v1.0.7` and lists `apps/backend-go/article.go`

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` points to commit A and commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`
- **WHEN** Web CD runs for commit B
- **THEN** the run succeeds, deploys nothing to GitHub Pages, and reports a warning that names `web-v1.8.2` and lists `apps/web/src/App.tsx`

#### Scenario: Stay quiet when only content outside the deployed content changed after a release

- **GIVEN** the release tag of the version points to commit A and commit B keeps that version and changes only files outside the deployed content
- **WHEN** the CD run for commit B skips because the release tag exists
- **THEN** the run succeeds and reports no warning that the deployed content changed

##### Example: A Python test change after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and changes only `apps/backend/tests/test_workers.py`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports no warning that the deployed content changed

#### Scenario: Stay quiet when the release tag is on a newer commit

- **GIVEN** commit A and commit B, merged after A, declare the same version, B changes the deployed content, and the release tag of that version points to B
- **WHEN** the CD run for commit A skips because the release tag exists
- **THEN** the run succeeds without building an image, updating a stack, or creating a tag, reports no warning that the deployed content changed, and states that the release tag already contains the content of A

##### Example: An older commit skipped after backend-v2.1.8 was created on a newer commit

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and changes `apps/backend/src/app.py`, and the tag `backend-v2.1.8` points to commit B
- **WHEN** Backend CD runs for commit A
- **THEN** the run succeeds, builds no image, and reports no warning that the deployed content changed

#### Scenario: Reject image sources outside the build context

- **WHEN** a release line that builds an image from `apps/backend` declares `apps/web/src` as an image source
- **THEN** the build fails before building an image


<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/backend-go-cd.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/platform-cd.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_pages_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Web CD deploys GitHub Pages only for a new web version

GitHub Pages SHALL be deployed only by Web CD, and only after Web CI succeeded for a `push` to `main` as required for every release workflow. A push to `main` SHALL NOT deploy GitHub Pages by itself, and no manually started workflow SHALL deploy GitHub Pages. Web CD SHALL read the top-level `version` of `apps/web/package.json` in the verified commit. It SHALL build the GitHub Pages artifact from the verified commit and deploy it only when that version has no `web-v<version>` tag. It SHALL create the `web-v<version>` tag and the Release titled `Web v<version>` on the verified commit only after the deployment succeeded. When the version already has a tag, Web CD SHALL succeed without building or deploying the site and without creating a tag or Release, and the site SHALL keep serving the content that was last deployed. When the deployment fails, Web CD SHALL create no tag or Release. Web CD SHALL fail before building the site when the top-level `version` of `apps/web/package.json` cannot be read as a single three-part version, or when a second reading of the same file with Node.js returns a different value. Every attempt that builds or deploys GitHub Pages SHALL use the version check made in that same attempt: when a re-run reuses the version check of an earlier attempt, Web CD SHALL fail before building or deploying the site, and the site and the `web-v` tags SHALL stay unchanged.

#### Scenario: Release a new web version

- **GIVEN** the verified commit declares a web version that has no `web-v` tag
- **WHEN** Web CD runs after Web CI succeeded for the push of that commit to `main`
- **THEN** Web CD builds the site from that commit, deploys it to GitHub Pages, and then creates the release tag and Release on that commit

##### Example: Web 1.8.2 after web-v1.8.1

- **GIVEN** the tag `web-v1.8.1` exists and the verified commit declares `"version": "1.8.2"` in `apps/web/package.json`
- **WHEN** Web CD runs for that commit
- **THEN** GitHub Pages serves the site built from that commit, and the tag `web-v1.8.2` and the Release `Web v1.8.2` point to that commit

#### Scenario: Keep the released site when the web version is unchanged

- **GIVEN** the verified commit changes the site and keeps a web version that already has a `web-v` tag
- **WHEN** Web CD runs for that commit
- **THEN** the run succeeds, builds and deploys nothing, creates no tag or Release, and GitHub Pages keeps serving the content that was last deployed

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` exists and the verified commit keeps `1.8.2` and changes `apps/web/src/App.tsx`
- **WHEN** Web CD runs for that commit
- **THEN** the run succeeds, GitHub Pages still serves the content of `web-v1.8.2`, and no `web-v` tag is created

#### Scenario: Do not deploy GitHub Pages directly from a push

- **WHEN** a commit that changes `apps/web` is pushed to `main`
- **THEN** no workflow run deploys GitHub Pages until Web CI succeeded for that commit and Web CD found that its web version has no tag

#### Scenario: Do not release after a failed GitHub Pages deployment

- **GIVEN** the web version of the verified commit has no tag
- **WHEN** the GitHub Pages deployment of Web CD fails
- **THEN** Web CD creates no `web-v` tag or Release

#### Scenario: Refuse a web version that cannot be read consistently

- **WHEN** the top-level `version` of `apps/web/package.json` in the verified commit cannot be read as a single three-part version, or Node.js reads a different value from the same file
- **THEN** Web CD fails before building the site and creates no tag or Release

##### Example: Reading the web version

| `apps/web/package.json` | Result | Notes |
| ----------------------- | ------ | ----- |
| top-level `"version": "1.8.2",` | reads `1.8.2` | normal case |
| top-level `"version": "1.8",` | fails before building | not a three-part version |
| `version` only inside a nested object | fails before building | no top-level version |
| no `version` key | fails before building | missing version |

#### Scenario: Refuse to deploy GitHub Pages with a version check from an earlier attempt

- **GIVEN** a Web CD run whose version check succeeded and whose GitHub Pages deployment failed
- **WHEN** only the failed jobs of that run are re-run, reusing the version check of the earlier attempt
- **THEN** Web CD fails before building or deploying the site, asks for all jobs to be re-run, and the site and the `web-v` tags stay unchanged

##### Example: Re-running only the failed Pages job after web-v1.8.3 was released

- **GIVEN** run A for web `1.8.2` failed in the GitHub Pages deployment, and run B later deployed web `1.8.3` and created `web-v1.8.3`
- **WHEN** someone re-runs only the failed jobs of run A
- **THEN** run A fails before building the site, GitHub Pages still serves `1.8.3`, and no `web-v1.8.2` tag is created

<!-- @trace
source: 02-align-web-delivery-pipeline
updated: 2026-12-14
code:
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-pages.yml
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - .github/workflows/web-ci.yml
  - CLAUDE.md
  - README.md
  - apps/web/.node-version
  - apps/web/CLAUDE.md
  - apps/web/package.json
  - infra/README.md
tests:
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/deploy_pages_test.go
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/web_cd_test.go
  - infra/contract/workflows/web_ci_test.go
-->

---
### Requirement: Release lines run the cross-line contract checks before deployment

Each CI workflow that a release workflow waits for SHALL run, before it succeeds, the contract checks of every other release line that read the templates or the source it releases. The `infra/contract/platform` checks SHALL take the path of the AI route from the constant `agentPhotoPath` in `apps/backend-go/http.go`, read with a Go source parser, and SHALL compare it with the route key and the invoke permission path of the AI route in the API Gateway template; they SHALL fail, naming the file and the constant, when the constant cannot be found or its value is not a single string literal, and SHALL NOT be skipped in that case. Platform CI, Backend CI, and Backend Go CI SHALL each run the whole `infra/contract/platform` package, which also compares the exports of the photo resources template and the AI parser template with the imports of the API Gateway template and reports export names that collide. Adding these checks SHALL NOT change the path filters of any CI workflow, and SHALL NOT change the `go test` command of Platform CI. When one of these checks fails, the CI run SHALL fail, so the release workflow that waits for it SHALL NOT deploy.

#### Scenario: Run the cross-line checks in each CI

- **WHEN** the listed CI workflow runs for a push to `main` or a pull request
- **THEN** it runs the listed packages in a step without `if` and without `continue-on-error`, and fails when any check in them fails

##### Example: cross-line checks by CI

| CI workflow | Release workflow that waits for it | `infra/contract` packages it runs |
| --- | --- | --- |
| Platform CI | Platform CD | the root package and `infra/contract/platform`, unchanged |
| Backend CI | Backend CD | the root package, `infra/contract/shared`, and `infra/contract/platform` |
| Backend Go CI | Backend Go CD | the root package, `infra/contract/aiparser`, and `infra/contract/platform` |

#### Scenario: Stop a platform release whose AI route no longer matches the Go handler

- **GIVEN** a commit that changes the path of the AI route in `infra/platform/api-gateway.yaml`, but not `agentPhotoPath` in `apps/backend-go/http.go`
- **WHEN** the commit is pushed to `main`
- **THEN** Platform CI fails, and Platform CD does not update any stack or create a `platform-v` tag

#### Scenario: Stop a Go release whose handler path no longer matches the AI route

- **GIVEN** a commit that changes `agentPhotoPath` in `apps/backend-go/http.go`, but not the AI route in `infra/platform/api-gateway.yaml`
- **WHEN** the commit is pushed to `main`
- **THEN** Backend Go CI fails, and Backend Go CD does not build an image, update a stack, or create a `backend-go-v` tag

#### Scenario: Refuse a Go handler path that cannot be read

- **GIVEN** `apps/backend-go/http.go` as listed
- **WHEN** the `infra/contract/platform` checks read the path of the AI route from it
- **THEN** the reading has the listed outcome

##### Example: Go handler sources

| `apps/backend-go/http.go` | Outcome |
| --- | --- |
| declares `agentPhotoPath = "/api/photos/agent"` in a `const` block | reads `/api/photos/agent` |
| has no constant named `agentPhotoPath` | fails, naming `apps/backend-go/http.go` and `agentPhotoPath` |
| declares `agentPhotoPath = apiPrefix + "/agent"` | fails, naming `apps/backend-go/http.go` and `agentPhotoPath` |

#### Scenario: Stop a backend release whose new export collides with another release line

- **GIVEN** a commit that adds to `infra/photo-resources.yaml` an export whose name equals an export of `infra/ai-parser.yaml`
- **WHEN** the commit is pushed to `main`
- **THEN** Backend CI fails, and Backend CD does not build an image, update a stack, or create a `backend-v` tag


<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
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
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Backend CD reads the backend version consistently

The build job of the shared deployment workflow SHALL read the backend version a second time with a TOML parser whenever the version file uses the `pyproject` format, and SHALL compare it with the version that the shared `read_version` function read. The step SHALL run right after the version step and before the deployed content check, SHALL have no `if` and no `continue-on-error`, so that it runs both when the release is skipped and when it is deployed, and SHALL read `project.version` from the version file with Python's standard `tomllib` module through `python3 -I -c`, so that Python imports no module from the working directory, without installing any package and without running any file of the repository. When the version file cannot be parsed, has no `project.version`, or its `project.version` differs from the version that `read_version` read, the step SHALL fail with an error that names the file and both values, and the build job SHALL NOT build or upload an image; the release workflow SHALL then update no stack and create no tag or Release. When the version file uses another format, the step SHALL succeed without comparing.

#### Scenario: Refuse a backend version that cannot be read consistently

- **GIVEN** `apps/backend/pyproject.toml` in the verified commit as listed
- **WHEN** Backend CD runs for that commit
- **THEN** the cross-check step has the listed outcome

##### Example: pyproject versions

| `[project]` table of `apps/backend/pyproject.toml` | Version read by `read_version` | Version read by `tomllib` | Outcome |
| --- | --- | --- | --- |
| `version = "3.0.6"` | `3.0.6` | `3.0.6` | passes |
| a `description` that is a multi-line string holding the line `version = "9.9.9"`, followed by `version<TAB>= "3.0.6"` | `9.9.9` | `3.0.6` | fails, naming `apps/backend/pyproject.toml`, `9.9.9`, and `3.0.6` |

#### Scenario: Ignore a tomllib module in the working directory

- **GIVEN** the working directory of the step holds a file `tomllib.py` that writes a marker file when it is imported, and `apps/backend/pyproject.toml` has `version = "3.0.6"`
- **WHEN** the cross-check step runs
- **THEN** the step passes and the marker file does not exist

#### Scenario: Skip the cross-check for plain-text version files

- **GIVEN** the release line reads its version from a plain-text version file, such as `infra/platform/VERSION`
- **WHEN** its CD runs the build job
- **THEN** the cross-check step succeeds without running `python3`

<!-- @trace
source: stream-package-zip-and-ci-followups
updated: 2026-12-20
code:
  - .github/workflows/backend-ci.yml
  - .github/workflows/backend-go-ci.yml
  - .github/workflows/deploy-component.yml
  - .github/workflows/deploy-test.yml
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
  - infra/contract/platform/doc.go
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/test_ai_image_download.py
  - apps/backend/tests/test_invocation_log_scope.py
  - apps/backend/tests/test_job_service.py
  - apps/backend/tests/test_job_service_writes.py
  - apps/backend/tests/test_packaging_error_codes.py
  - apps/backend/tests/test_packaging_flow.py
  - apps/backend/tests/test_photo_function_entry.py
  - apps/backend/tests/test_resource_routes.py
  - infra/contract/platform/api_gateway_test.go
  - infra/contract/platform/exports_test.go
  - infra/contract/platform/go_handler_path_test.go
  - infra/contract/shared/photo_resources_test.go
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_ci_test.go
  - infra/contract/workflows/backend_go_ci_test.go
  - infra/contract/workflows/checkout_uv_rules_test.go
  - infra/contract/workflows/ci_trigger_names_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
  - infra/contract/workflows/infra_ci_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/platform_ci_test.go
  - infra/contract/workflows/release_lines_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
  - infra/contract/workflows/version_cross_check_behavior_test.go
-->

---
### Requirement: Deployment gates decide on one snapshot of main

The build and the deployment of the shared deployment workflow used by Backend CD, Backend Go CD, and Platform CD, and the version job of Web CD, are deployment gates. In each deployment gate, the version check SHALL perform the single fetch of `main` shared by the version check and the content check, record the commit that `main` pointed to, and check the version of the verified commit against that recorded commit, while the content check SHALL compare the deployed content against the same recorded commit (`Verify commit is on main` fetches `main` separately solely to verify that the commit is contained in `main`). The content check of a gate SHALL NOT fetch `main` again. When the content check receives no recorded commit, or a value that is not a full commit SHA, it SHALL fail without building or pushing an image, updating a stack, or building or deploying GitHub Pages, and its error SHALL state that the content could not be compared. A commit that reaches `main` after a gate fetched it SHALL be checked by the next gate or by the release before the release tag is created, as defined by the requirement "Release workflows deploy only the latest content of a version". The release of `release-component.yml` already reads the version and the deployed content from one fetch of `main` and SHALL keep doing so.

#### Scenario: Keep the gate on its snapshot when main bumps only the version file

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that changes only the version file reaches `main` before the content check of that build runs
- **THEN** the content check compares A with the recorded commit, passes, and the deployment of A, which fetches `main` again before obtaining AWS credentials, fails with the error that the version of A is not the version declared on `main`

##### Example: A platform bump during the build of platform 1.0.1

- **GIVEN** commit A declares `infra/platform/VERSION` `1.0.1`, no `platform-v1.0.1` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C changes only `infra/platform/VERSION` to `1.0.2` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `1.0.1` is not the version declared on `main`

#### Scenario: Report the newer version instead of replaced content

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that build runs
- **THEN** the content check does not fail with the error that a newer commit of the same version replaced the deployed content, and the deployment of A fails before obtaining AWS credentials with the error that the version of A is not the version declared on `main`

##### Example: A backend bump to 2.1.9 during the build of 2.1.8

- **GIVEN** commit A declares `apps/backend/pyproject.toml` version `2.1.8`, no `backend-v2.1.8` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C bumps the version to `2.1.9` and changes `apps/backend/src/app.py` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `2.1.8` is not the version declared on `main`

#### Scenario: Keep the Web version job on its snapshot when main moves to a newer version

- **GIVEN** the version job of Web CD for commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that version job runs
- **THEN** the content check compares A with the recorded commit and passes, Web CD deploys A to GitHub Pages, and the release of A, running in the same attempt, creates the release tag and Release of the version of A on A

##### Example: A web bump to 1.8.3 during the version job of 1.8.2

- **GIVEN** commit A declares `apps/web/package.json` version `1.8.2`, no `web-v1.8.2` tag exists, and the version job of A recorded `main` at A
- **WHEN** commit C bumps the version to `1.8.3` and changes `apps/web/src/App.tsx` after the version check and before the content check of that version job
- **THEN** the content check passes against A, Web CD deploys A, the release of A creates `web-v1.8.2` on A, and the Web CD run for C deploys `1.8.3`

#### Scenario: Fail the content check without a recorded commit

- **WHEN** the content check of a deployment gate runs without a recorded commit of `main`, or with a value that is not a full commit SHA
- **THEN** it fails without building or pushing an image, updating a stack, or building or deploying GitHub Pages, and its error states that the deployed content could not be compared

<!-- @trace
source: 01-share-main-snapshot-in-deploy-gates
updated: 2026-12-20
code:
  - .github/workflows/deploy-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/backend_go_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/main_snapshot_behavior_test.go
  - infra/contract/workflows/platform_cd_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Release lines take stack files and the Dockerfile from fixed names

The shared deployment workflow SHALL accept, for each stack, only the production parameter file `infra/params/<stack name>.json` and only the template whose file name is the stack name without its `prod-` prefix followed by `.yaml`, located in `infra/` or `infra/platform/`. It SHALL fail before building an image or obtaining AWS credentials when a stack names any other parameter file or template, or when a template with that file name exists in both `infra/` and `infra/platform/`. For a release line that builds an image, it SHALL accept only the file named `Dockerfile` directly in the build context as the Dockerfile and SHALL fail before building otherwise. Each of these failures SHALL name the stack or input, the path the caller passed, and the path the rule requires. The contract checks SHALL reject a caller whose stacks break these rules, and the current stacks and Dockerfiles of Backend CD, Backend Go CD, and Platform CD SHALL pass them.

#### Scenario: Reject a stack that switches to another existing parameter file

- **GIVEN** `infra/params/prod-photo-resources.json` and `infra/params/prod-ai-parser.json` both exist
- **WHEN** a deployment passes the stack line `prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-ai-parser.json|PythonImageUri`
- **THEN** the build fails before building an image, and its error names `prod-photo-resources`, `infra/params/prod-ai-parser.json`, and `infra/params/prod-photo-resources.json`

#### Scenario: Reject a template that does not match the stack name

- **GIVEN** `infra/platform/photo-storage.yaml` and `infra/platform/api-gateway.yaml` both exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names `infra/platform/api-gateway.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject a template name found in both template directories

- **GIVEN** both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml` exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/photo-storage.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject another Dockerfile in the build context

- **GIVEN** `apps/backend/Dockerfile` and `apps/backend/Dockerfile.alt` both exist
- **WHEN** a deployment that builds an image from `apps/backend` passes `apps/backend/Dockerfile.alt` as its Dockerfile
- **THEN** the build fails before building an image, and its error names `apps/backend/Dockerfile.alt` and `apps/backend/Dockerfile`

#### Scenario: Accept the current release lines

- **WHEN** Backend CD, Backend Go CD, and Platform CD pass their current stacks and image inputs
- **THEN** the input validation passes, and the deployed content of Backend CD lists `apps/backend/Dockerfile.dockerignore` right after `apps/backend/.dockerignore`

<!-- @trace
source: 02-cover-missed-deploy-inputs
updated: 2026-12-20
code:
  - .github/workflows/backend-cd.yml
  - .github/workflows/deploy-component.yml
  - infra/README.md
tests:
  - infra/contract/workflows/backend_cd_test.go
  - infra/contract/workflows/content_check_behavior_test.go
  - infra/contract/workflows/deploy_component_test.go
  - infra/contract/workflows/helpers_test.go
  - infra/contract/workflows/image_inputs_behavior_test.go
-->

---
### Requirement: Releases refuse a re-run of only the release

When the release tag does not exist when the release starts and the release does not run in the same attempt as the deployment, as when only the release is re-run, the release SHALL fail before it writes the release notes, without creating the release tag or Release, whether or not the latest `main` declares a different version. The release SHALL tell the two cases apart only by comparing its own attempt with the attempt of the deployment that it receives, and SHALL NOT infer from the commits on `main` which commit deployed the version last. Its error SHALL name the deployed commit, the run that deployed it, and the attempt of that deployment, and SHALL tell the operator to choose Re-run all jobs for that run, so that the version and deployed content checks run again and the attempt that passes them deploys the same content again and creates the release tag. The error SHALL also state that when `main` no longer declares the deployed version, the version check fails and that version gets no release tag, which is the expected result. When the release tag already exists, the release SHALL follow the requirement "Releases complete an existing release tag without moving it" before this check, so that a re-run of only the release can still create a missing Release for a tag on the deployed commit.

#### Scenario: Refuse a re-run of only the release

- **GIVEN** the deployment of commit A for a version without a release tag succeeded and the release of that run failed
- **WHEN** only the release of that run is re-run
- **THEN** the release fails before writing the release notes, creates no release tag or Release, and its error names commit A, the run, and the attempt of the deployment and tells the operator to choose Re-run all jobs

##### Example: A backend release that failed while writing the release notes

- **GIVEN** Backend CD deployed commit A for `apps/backend/pyproject.toml` version `2.1.8` in attempt 1 of its run, the release of attempt 1 failed while writing the release notes, and no `backend-v2.1.8` tag exists
- **WHEN** only the release is re-run as attempt 2
- **THEN** it fails before writing the release notes again, creates no `backend-v2.1.8` tag, and its error names commit A, the run, and attempt 1 and tells the operator to choose Re-run all jobs

##### Example: Re-run only the web release

- **GIVEN** Web CD deployed commit A for `apps/web/package.json` version `1.8.2` in attempt 1, its release failed, and no `web-v1.8.2` tag exists
- **WHEN** only the release is re-run as attempt 2 and receives attempt 1 of the GitHub Pages deployment
- **THEN** it fails and creates no `web-v1.8.2` tag

#### Scenario: Refuse a re-run of only the release after main moved to a newer version

- **GIVEN** the deployments of commit A and of the later commit B both updated the stacks for the same version, neither release created the release tag, and commit C then declared a different version on `main`
- **WHEN** only the release of A or of B is re-run
- **THEN** it fails without creating the release tag or Release, and its error states that a version that `main` no longer declares gets no release tag as expected

##### Example: Re-run only an older Go release after the version moved on

- **GIVEN** commits A and B declare `apps/backend-go/VERSION` `1.0.7`, B changes `apps/backend-go/article.go`, the deployments of A and B both updated `prod-ai-parser`, no `backend-go-v1.0.7` tag exists, and commit C bumps `apps/backend-go/VERSION` to `1.0.8`
- **WHEN** only the release of A is re-run
- **THEN** it fails and creates no `backend-go-v1.0.7` tag

#### Scenario: Release normally in the same attempt as the deployment

- **GIVEN** the deployment and the release of a run run in the same attempt, as after Re-run all jobs
- **WHEN** the release runs
- **THEN** it is not refused and follows the requirement "Release workflows deploy only the latest content of a version"

##### Example: A platform release after re-running all jobs

- **GIVEN** the release of the Platform CD run that deployed commit A for `infra/platform/VERSION` `1.0.2` failed in attempt 1, and `main` still declares `1.0.2` with the deployed content of A
- **WHEN** all jobs of that run are re-run and the deployment and the release both run as attempt 2
- **THEN** the release creates `platform-v1.0.2` on commit A

<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_existing_tag_behavior_test.go
  - infra/contract/workflows/release_rerun_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Releases complete an existing release tag without moving it

Before it refuses a re-run of only the release, writes the release notes, or compares the deployed content, the release SHALL check the release tag on the remote, and for an annotated tag SHALL use the commit the tag points to. When the tag points to the deployed commit and its Release does not exist, the release SHALL create only the Release for that tag from the release notes, without moving or recreating the tag, refusing a re-run of only the release, or comparing the deployed content. When the tag points to the deployed commit and its Release exists, the release SHALL succeed without changing anything. When the tag points to a different commit, the release SHALL fail without changing the tag or creating a Release, and its error SHALL name that commit. Only a response that the Release was not found SHALL count as a missing Release. When reading the remote release tag fails, the release SHALL fail without creating a tag or Release, and its error SHALL tell the operator to check whether the tag exists after fixing the cause, re-run the failed jobs if the tag exists, or re-run all jobs if it does not. When the tag points to the deployed commit and checking its Release fails for any reason other than the Release not being found, the release SHALL fail without creating a tag or Release, and its error SHALL tell the operator to re-run the failed jobs after fixing the cause.

#### Scenario: Create the missing Release for a tag on the deployed commit

- **GIVEN** the tag `backend-v2.1.8` points to commit A, no Release exists for it, and commit B keeps `2.1.8` and changes `apps/backend/src/app.py`
- **WHEN** only the release of A is re-run
- **THEN** it creates the Release `Backend v2.1.8` for the existing tag without refusing the re-run, and the tag still points to commit A

##### Example: A Release that failed after its tag was pushed

- **GIVEN** the release of the Backend CD run that deployed commit A for `2.1.8` pushed the tag `backend-v2.1.8` to commit A in attempt 1 and then failed to create the Release
- **WHEN** only the release is re-run as attempt 2
- **THEN** it creates the Release `Backend v2.1.8` for the existing tag instead of refusing the re-run

##### Example: An annotated release tag created by hand

- **GIVEN** an annotated tag `backend-go-v1.0.7` whose commit is commit A, and no Release exists for it
- **WHEN** only the release of A is re-run
- **THEN** it creates the Release `Backend Go v1.0.7` for that tag without recreating it

#### Scenario: Succeed without changes when the Release already exists

- **GIVEN** the tag `backend-v2.1.8` points to commit A and its Release exists
- **WHEN** only the release of A is re-run
- **THEN** it succeeds without creating, moving, or deleting a tag or Release

#### Scenario: Refuse a release tag that points to another commit

- **GIVEN** the tag `backend-v2.1.8` points to commit B
- **WHEN** the release of commit A for `2.1.8` runs
- **THEN** it fails without changing the tag or creating a Release, and its error names commit B

#### Scenario: Stop when the release tag or the Release cannot be checked

- **WHEN** reading the remote release tag fails, or the tag points to the deployed commit and checking its Release fails for a reason other than the Release not being found
- **THEN** the release fails without creating a tag or Release; when reading the remote tag fails, its error tells the operator to check whether the tag exists after fixing the cause and choose re-run failed jobs if it exists or re-run all jobs if it does not, and when checking the Release fails, its error tells the operator to re-run the failed jobs after fixing the cause

##### Example: A Release lookup that GitHub rejects

- **GIVEN** the tag `web-v1.8.2` points to commit A
- **WHEN** only the release of A is re-run and checking the Release of `web-v1.8.2` returns a server error
- **THEN** it fails, creates no Release, and its error tells the operator to re-run the failed jobs after fixing the cause

<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/release-component.yml
  - .github/workflows/web-cd.yml
  - infra/README.md
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_existing_tag_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->

---
### Requirement: Release notes start from a release tag the deployed commit contains

The release notes SHALL cover the commits after the newest release tag of the same release line that the deployed commit contains, excluding the release tag being created, up to the deployed commit. Release tags of the same line on commits that the deployed commit does not contain SHALL NOT be used as the starting point.

#### Scenario: Start the release notes from an older tag when a newer version is already released

- **GIVEN** `backend-go-v1.0.6` points to an ancestor of commit A, commit A declares `1.0.7`, and `backend-go-v1.0.8` points to a later commit that A does not contain
- **WHEN** the release of A runs
- **THEN** its release notes list the commits after `backend-go-v1.0.6` up to A that touch the release notes paths

<!-- @trace
source: 03-refuse-release-only-reruns
updated: 2026-12-20
code:
  - .github/workflows/release-component.yml
tests:
  - infra/contract/workflows/release_component_test.go
  - infra/contract/workflows/release_notes_start_behavior_test.go
  - infra/contract/workflows/skip_steps_behavior_test.go
-->
