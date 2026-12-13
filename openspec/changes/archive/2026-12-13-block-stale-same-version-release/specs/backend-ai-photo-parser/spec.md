## MODIFIED Requirements

### Requirement: Go releases deploy production through their own workflow

The Go backend SHALL keep its semantic version in `apps/backend-go/VERSION`. When Backend Go CI succeeds for a push to `main` and that version has no `backend-go-v<version>` tag, the Backend Go CD workflow SHALL build the Go image in a job without deployment credentials, push it to the production Go ECR repository with a tag that contains the version and the commit, update the production AI parser stack through the production execution role by passing its parameter file and the new Go image, and create the `backend-go-v<version>` tag and Release on the deployed commit only after the stack update succeeds. When the tag already exists, the workflow SHALL skip deployment and report a notice that states whether the Go source under `apps/backend-go`, the AI parser template, or its production parameter file changed since the last Go release, and SHALL report a warning when the deployed content of the verified commit differs from that of the commit the release tag points to, as defined in the `delivery-pipelines` capability by the requirement "Release workflows deploy only the latest content of a version". When that version has no tag but the deployed content of the verified commit differs from that of the latest `main` while both declare the same version, the workflow SHALL fail without pushing an image or updating a stack, as defined by the same requirement. Runs of the Backend Go CD workflow SHALL be serialized as whole runs. A Python release SHALL NOT redeploy the Go function, and a Go release SHALL NOT update the production photo resources or API Gateway stacks.

#### Scenario: Release a new Go version

- **WHEN** a commit that bumps `apps/backend-go/VERSION` to a version without a tag is pushed to `main` and passes Backend Go CI
- **THEN** the production Go function runs the image built from that commit, and the `backend-go-v<version>` tag and Release point to that commit

#### Scenario: Skip an unchanged Go version

- **GIVEN** the Go version already has a `backend-go-v` tag
- **WHEN** a commit that changes the AI parser template without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the AI parser template changed since the last Go release and a warning that lists `infra/ai-parser.yaml` as deployed content changed since the release tag, pushes no image, and updates no stack

#### Scenario: Report unreleased Go source changes

- **GIVEN** the Go version already has a `backend-go-v` tag
- **WHEN** a commit that changes Go source under `apps/backend-go` without bumping `apps/backend-go/VERSION` is pushed to `main` and passes Backend Go CI
- **THEN** Backend Go CD reports a notice that the Go source changed since the last Go release, pushes no image, and updates no stack

#### Scenario: Keep Python and Go releases independent

- **WHEN** a commit that bumps only the Python backend version is pushed to `main`
- **THEN** Backend CD updates the production photo resources stack, and neither the production AI parser stack nor the production API Gateway stack is updated

#### Scenario: Do not release Go after a failed stack update

- **WHEN** the production AI parser stack update fails and CloudFormation rolls back
- **THEN** Backend Go CD fails and no `backend-go-v` tag or Release is created
