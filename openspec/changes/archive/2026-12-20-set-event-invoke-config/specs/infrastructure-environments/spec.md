## ADDED Requirements

### Requirement: Functions that receive asynchronous events declare their asynchronous invocation settings

In every environment, the photo resources template SHALL define exactly one `AWS::Lambda::EventInvokeConfig` for each of its three functions, namely the photo function, the packaging service function, and the job service function, and the AI parser template SHALL define exactly one for the Go function. Each of these settings SHALL refer to its function by reference with the qualifier `$LATEST`, SHALL set `MaximumRetryAttempts` to 2, SHALL set `MaximumEventAgeInSeconds` to the lifetime of the work that the function's asynchronous events process, and SHALL NOT define a destination. The lifetime of the packaging service function's events SHALL be the package lifetime `PACKAGE_LIFETIME_SECONDS` in `apps/backend/src/packager/service.py`, and the lifetime of the events of the photo function, the job service function, and the Go function SHALL be the job lifetime `SUBMISSION_LIFETIME_SECONDS` in `apps/backend/src/jobs/service.py`. Because an event is queued no earlier than the job or package it processes is created, Lambda SHALL discard an event for exceeding its maximum age only after that job or package has passed its deadline. The templates SHALL NOT define an `AWS::Lambda::EventInvokeConfig` for any other function, and these settings SHALL be deleted together with their template definition. The production execution role SHALL allow `lambda:PutFunctionEventInvokeConfig`, `lambda:UpdateFunctionEventInvokeConfig`, and `lambda:DeleteFunctionEventInvokeConfig` on the production photo function and on the functions whose names start with `prod-ai-parser-` or `prod-photo-resources-`, and the test execution role SHALL allow the same actions on the functions whose names start with `test-`, in both cases also for the qualified ARNs of those functions; neither execution role SHALL allow these actions on a function of the other environment.

#### Scenario: Declare the settings for every function that receives asynchronous events

- **WHEN** the photo resources template and the AI parser template are evaluated with the test and with the production parameter file
- **THEN** each listed function has exactly one `AWS::Lambda::EventInvokeConfig` whose `FunctionName` refers to that function and whose `Qualifier` is `$LATEST`, each of them has `MaximumRetryAttempts` 2, the listed `MaximumEventAgeInSeconds`, and no `DestinationConfig`, and no other `AWS::Lambda::EventInvokeConfig` exists in either template

##### Example: Settings per function

| Template | Function | Lifetime constant | `MaximumRetryAttempts` | `MaximumEventAgeInSeconds` |
| --- | --- | --- | --- | --- |
| photo resources | photo function (`PythonFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |
| photo resources | packaging service function (`PackagerFunction`) | `PACKAGE_LIFETIME_SECONDS` = 180 | 2 | 180 |
| photo resources | job service function (`JobServiceFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |
| AI parser | Go function (`GoFunction`) | `SUBMISSION_LIFETIME_SECONDS` = 480 | 2 | 480 |

#### Scenario: Keep the maximum event age equal to the work lifetime

- **GIVEN** the lifetime constant that the contract tests read as text from the Python source file, without running Python
- **WHEN** the contract tests compare it with `MaximumEventAgeInSeconds` of each function that processes that kind of work
- **THEN** the check passes only when the two values are equal, and otherwise fails with a message that names the Python file, the constant, the template, and the function

##### Example: lifetime and event age

| Lifetime constant in the Python source | `MaximumEventAgeInSeconds` | Result |
| --- | --- | --- |
| `SUBMISSION_LIFETIME_SECONDS = 480` | 480 | passes |
| `SUBMISSION_LIFETIME_SECONDS = 600` | 480 | fails: events of jobs that have not expired would be discarded |
| `SUBMISSION_LIFETIME_SECONDS = 300` | 480 | fails: events of expired jobs would be kept |
| no line that sets `SUBMISSION_LIFETIME_SECONDS` | 480 | fails: the constant cannot be read, and nothing is compared |

#### Scenario: Delete the settings with their template definition

- **WHEN** the deletion policies of the photo resources template and the AI parser template are checked
- **THEN** every `AWS::Lambda::EventInvokeConfig` uses the default deletion behavior, so removing its definition from a template and updating the stack removes the setting from the function

#### Scenario: Let each execution role manage the settings of its own environment

- **WHEN** the policies of the two execution roles in the account bootstrap template are evaluated for creating, updating, and deleting the asynchronous invocation settings of the listed function ARN
- **THEN** each request is allowed or denied as listed

##### Example: Requests per execution role

| Execution role | Function ARN | Result |
| --- | --- | --- |
| production | production photo function `naver-blog-image-downloader` | allowed |
| production | `prod-photo-resources-python-packager:$LATEST` | allowed |
| production | `prod-ai-parser-go-photo-parser` | allowed |
| production | `test-photo-resources-python-jobs` | denied |
| test | `test-photo-resources-python-jobs:$LATEST` | allowed |
| test | `prod-photo-resources-python-jobs` | denied |
