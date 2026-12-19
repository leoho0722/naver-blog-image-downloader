## ADDED Requirements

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
