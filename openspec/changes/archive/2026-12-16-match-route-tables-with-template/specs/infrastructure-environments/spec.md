## ADDED Requirements

### Requirement: Service routes in the API template have handlers in the service route tables

For each Python service function that answers API Gateway requests by `routeKey`, namely the job service (route table in `apps/backend/src/routes/jobs.py`) and the packaging service (route table in `apps/backend/src/routes/packages.py`), every `RouteKey` in `infra/platform/api-gateway.yaml` whose integration imports that function's ARN export (`<environment>-JobServiceFunctionArn` or `<environment>-PackagerFunctionArn`) SHALL be, character for character, a key of that service's route table, in both environments. A route table key that no template route uses yet SHALL NOT fail the check, so that a route is added by merging the backend before the platform and is removed by merging the platform before the backend. For every key of those route tables, the path parameter names that the key's handler reads from `pathParameters` SHALL be exactly the names written in braces in the key, and a key without braces SHALL have a handler that reads no path parameter. Every route in the template SHALL have an integration that imports one of four known function ARN exports: `JobServiceFunctionArn` and `PackagerFunctionArn` are checked by the rules above, while `PythonFunctionArn` (the photo function, which matches requests by path and method instead of `routeKey`) and `GoFunctionArn` (whose route is checked by the Go backend's own contract test) are not; a route that imports any other export, or whose route key, target or imported export cannot be read, SHALL fail the check. A pull request that breaks these rules SHALL fail CI before it is merged: a change to the template fails Platform CI and Infra CI, and a change to a route table or a handler fails Backend CI.

#### Scenario: Accept matching templates and route tables

- **WHEN** CI runs on a commit where every route key that the template sends to the job service or the packaging service is a key of that service's route table, and every handler reads exactly the path parameter names in its key
- **THEN** the backend test passes in Backend CI and the platform contract check passes in Platform CI and Infra CI, for both the `test` and `prod` environments

##### Example: Route tables compared per service

| Service | Export imported by the integration | Route keys in the template and in the route table | Path parameters read by the handler |
| ------- | ---------------------------------- | ------------------------------------------------- | ----------------------------------- |
| Job service | `<environment>-JobServiceFunctionArn` | `GET /api/jobs/{job_id}` | `job_id` |
| Packaging service | `<environment>-PackagerFunctionArn` | `POST /api/packages` | none |
| Packaging service | `<environment>-PackagerFunctionArn` | `GET /api/packages/{package_id}` | `package_id` |

#### Scenario: Accept a route table key that the template does not route yet

- **WHEN** a pull request adds a key and its handler to the route table of `apps/backend/src/routes/jobs.py` or `apps/backend/src/routes/packages.py`, the handler reads exactly the path parameter names in the key, and `infra/platform/api-gateway.yaml` does not change
- **THEN** the backend test passes in Backend CI

#### Scenario: Reject a template route that the service route table does not handle

- **WHEN** a pull request changes `infra/platform/api-gateway.yaml` so that a route whose integration imports `<environment>-JobServiceFunctionArn` or `<environment>-PackagerFunctionArn` has a route key that is not a key of that service's route table, for example by renaming `GET /api/jobs/{job_id}` to `GET /api/jobs/{jobId}` or by adding a route before the backend adds its key, without changing the Python backend
- **THEN** the platform contract check fails in Platform CI and Infra CI, the failure names the environment, the service and the route keys that the route table does not have, and Backend CI does not run

#### Scenario: Reject removing a route table key that the template still uses

- **WHEN** a pull request removes or renames a key in the route table of `apps/backend/src/routes/jobs.py` or `apps/backend/src/routes/packages.py` while `infra/platform/api-gateway.yaml` still sends that route key to the same service, without changing the template
- **THEN** the backend test fails in Backend CI, the failure names the service and the template route keys that the route table does not have, and Platform CI does not run

#### Scenario: Reject a handler that reads a different path parameter name

- **WHEN** a pull request changes the `pathParameters` key that a route handler reads, for example from `job_id` to `id`, while the route key still reads `GET /api/jobs/{job_id}`
- **THEN** the backend test fails in Backend CI, the failure names the route key, the names in its braces and the names the handler reads, and Platform CI does not run

#### Scenario: Reject a template route that imports an unknown function export

- **WHEN** a pull request adds a route to `infra/platform/api-gateway.yaml` whose integration imports an export other than `PythonFunctionArn`, `GoFunctionArn`, `JobServiceFunctionArn` and `PackagerFunctionArn`, without changing the Python backend
- **THEN** the platform contract check fails in Platform CI and Infra CI, the failure names the route and the imported export, and Backend CI does not run
