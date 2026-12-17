## MODIFIED Requirements

### Requirement: Test extraction infrastructure can be provisioned independently

CloudFormation SHALL provision a shared private S3 bucket from the photo storage template, the Python test Lambda function and its execution role from the shared photo resources template, and the Go test Lambda function and its distinct execution role from the AI parser template, all with `Environment` set to `test`. The test API Gateway SHALL be its own stack and SHALL route `/api/photos/agent` to the Go function exported by the test AI parser stack. The stacks SHALL take both test container images as inputs, configure the Python function to use the test bucket by importing its name from the test photo storage stack and the Go function to reach jobs through the test job service by importing `test-JobServiceFunctionArn`, and output the two function ARNs and the bucket name. An operator SHALL be able to update the test stacks either locally or through the manually triggered test deployment workflow. The Python role SHALL allow `lambda:InvokeFunction` only on its own function, the test packaging service function, and the test job service function, and SHALL limit data access to the test bucket; the Go role SHALL allow no S3 action and SHALL allow `lambda:InvokeFunction` only on its own function and the test job service function. The test web origin SHALL be able to retrieve a ZIP using its signed S3 URL. The Go function SHALL receive the Anthropic credential only as the ARN of a Secrets Manager secret in `ANTHROPIC_SECRET_ARN`, SHALL read the `ANTHROPIC_API_KEY` field of that secret during initialization and, after a transient read failure, SHALL retry the read on a later invocation no more than once per cooldown period. A read rejected because the secret does not exist, access is denied, or the request is invalid SHALL be a permanent configuration error that is not retried, and its role SHALL allow `secretsmanager:GetSecretValue` only on that secret. The function configuration SHALL NOT contain the API key. The model written in the AI parser template SHALL be an identifier that the Go parser accepts.

#### Scenario: Provision test workers and storage from source control

- **GIVEN** test images and test configuration are available
- **WHEN** an operator deploys the photo storage template, the shared photo resources template, the AI parser template, and the API Gateway template with the two test functions, all with `Environment` set to `test`
- **THEN** the two routes invoke the dedicated test functions, each function runs under its own test role, the Python function uses the bucket of the test photo storage stack for task handoff, and the Go function reads and writes jobs through the test job service

#### Scenario: Keep the API key out of the function configuration

- **GIVEN** the test infrastructure is deployed with a test secret ARN
- **WHEN** an operator reads the Go function configuration
- **THEN** its environment contains the secret ARN and no API key value

#### Scenario: Rotate the API key without redeploying

- **GIVEN** the Go function reads its key from the test secret
- **WHEN** an operator stores a new key value in the same secret and a new execution environment starts
- **THEN** the new execution environment uses the new key without a stack update

#### Scenario: Limit what the test Python role can invoke

- **GIVEN** the shared photo resources template deployed with `Environment` set to `test`
- **WHEN** an operator reads the policies of the Python test role
- **THEN** `lambda:InvokeFunction` is allowed only on the Python test function, the test packaging service function, and the test job service function, each by its unqualified ARN and by its qualified ARNs
