## MODIFIED Requirements

### Requirement: Platform CD deploys the shared infrastructure through CloudFormation

The platform release line SHALL keep its semantic version in `infra/platform/VERSION` and its CloudFormation templates under `infra/platform/`, namely the photo storage template at `infra/platform/photo-storage.yaml` and the API Gateway template at `infra/platform/api-gateway.yaml`, while its parameter files SHALL stay under `infra/params/`. When Platform CI succeeds for a push to `main` and the platform version has no `platform-v<version>` tag, the Platform CD workflow SHALL check out the commit that Platform CI verified and update the production photo storage stack and then the production API Gateway stack through the production deployment role and the production execution role, passing each template and its production parameter file from that commit, without building, loading, or pushing any image, and SHALL NOT update the production photo resources stack or the production AI parser stack. When the production photo storage stack update fails, the workflow SHALL NOT update the production API Gateway stack. The workflow SHALL create the `platform-v<version>` tag and Release on the deployed commit only after both stack updates succeed. When the platform version already has a tag, the workflow SHALL succeed without updating a stack or creating a tag or Release, and SHALL report in notices that the version is already released and, for each of the platform template directory and the production parameter files of the photo storage and API Gateway stacks, whether that path changed since the release tag, and SHALL report a warning when the deployed content of the verified commit differs from that of the commit the release tag points to, as defined by the requirement "Release workflows deploy only the latest content of a version". When the platform version of the verified commit has no tag and differs from the version declared on the latest `main`, the workflow SHALL fail without updating a stack. When that version has no tag and equals the version declared on the latest `main` but the deployed content of the verified commit differs from that of the latest `main`, the workflow SHALL fail without updating a stack as defined by the requirement "Release workflows deploy only the latest content of a version". Runs of the Platform CD workflow SHALL be serialized as whole runs in a group of their own, so that they neither wait for nor replace Backend CD or Backend Go CD runs. Platform CI SHALL be triggered by the same path filters for pushes to `main` as for pull requests, covering the platform templates and version file, the parameter files of the photo storage and API Gateway stacks in both environments, the platform contract checks, and the contract root package, and SHALL lint the platform templates and run their contract checks before deployment; those checks SHALL confirm that the bucket-name export of the photo storage template is the name that the photo resources template imports and that the AI parser template imports nothing from the photo storage template. Changes to the photo storage template or its parameter files SHALL NOT trigger Backend CI or Backend Go CI. Platform CI SHALL only read the repository and SHALL NOT deploy anything.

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
