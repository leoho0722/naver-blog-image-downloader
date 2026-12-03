## MODIFIED Requirements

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



---
