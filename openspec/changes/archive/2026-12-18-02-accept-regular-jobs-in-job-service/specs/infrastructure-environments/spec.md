## MODIFIED Requirements

### Requirement: Python self-invocation accepts qualified function ARNs

The production and test execution roles of the photo function and of the packaging service function SHALL each allow asynchronous invocation of their own function both by its unqualified ARN and by any qualified ARN of that function. The execution role of the photo function SHALL also allow synchronous invocation of the packaging service function of the same stack by its unqualified ARN and by any qualified ARN of it. The execution role of the packaging service function SHALL also allow synchronous invocation of the job service function of the same stack by its unqualified ARN and by any qualified ARN of it. The execution role of the job service function SHALL allow invoking only the photo function of the same stack, by its unqualified ARN and by any qualified ARN of it, so that the job service can dispatch the extraction worker asynchronously. Each of those ARNs, and the job service function's `EXTRACTION_FUNCTION_NAME` environment variable, SHALL be built from the photo function's name, which is the `PythonFunctionName` parameter when it is not empty and `<stack>-python-photo-parser` otherwise, and SHALL NOT refer to the photo function resource with `Ref` or `Fn::GetAtt`, so that the photo function can refer to the job service later without a circular dependency in the template.

#### Scenario: Self-invoke through a qualified ARN

- **GIVEN** the photo function or the packaging service function was invoked through a qualified ARN of itself, such as an alias
- **WHEN** the function submits its background worker with `context.invoked_function_arn`
- **THEN** the invocation is allowed and the worker runs

#### Scenario: Call the packaging service from the photo function

- **GIVEN** the photo function's `PACKAGER_FUNCTION_NAME` names the packaging service function of the same stack
- **WHEN** the photo function invokes it with `InvocationType: "RequestResponse"`
- **THEN** the invocation is allowed, and the same role is refused when it invokes any other function, such as the Go function

#### Scenario: Call the job service from the packaging service

- **GIVEN** the packaging service function's `JOB_SERVICE_FUNCTION_NAME` names the job service function of the same stack
- **WHEN** the packaging service function invokes it with `InvocationType: "RequestResponse"`
- **THEN** the invocation is allowed, and the same role is refused when it invokes the photo function or the Go function

#### Scenario: Let the job service invoke only the extraction worker

- **WHEN** the photo resources template is evaluated with the test and with the production parameter file
- **THEN** the job service function's execution role has exactly one statement that allows `lambda:InvokeFunction`, its resources are exactly the listed photo function ARN and the same ARN followed by `:*`, the job service function's `EXTRACTION_FUNCTION_NAME` is the listed name, and neither refers to the photo function resource with `Ref` or `Fn::GetAtt`

##### Example: Photo function named for the job service

| Parameter file | `EXTRACTION_FUNCTION_NAME` | Unqualified ARN in the job service role |
| --- | --- | --- |
| test | `test-photo-resources-python-photo-parser` | `arn:aws:lambda:<region>:<account>:function:test-photo-resources-python-photo-parser` |
| production | `naver-blog-image-downloader` | `arn:aws:lambda:<region>:<account>:function:naver-blog-image-downloader` |

#### Scenario: Refuse other invocations from the job service

- **GIVEN** the deployed job service function
- **WHEN** it invokes the packaging service function or the Go function
- **THEN** the invocation is refused
