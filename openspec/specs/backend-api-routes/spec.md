# backend-api-routes Specification

## Purpose

Defines which HTTP routes the backend exposes through the test and production APIs. It records that the What's New endpoint, which only served the discontinued mobile app, is retired together with its stored data and access rights.

## Requirements

### Requirement: The What's New endpoint is retired

The Python backend SHALL NOT register a handler for `/api/whatsNew`, and the shared API template SHALL NOT define a route for that path in any environment. A `POST /api/whatsNew` request SHALL receive HTTP 404 and SHALL NOT cause the backend to read or write any object in the photo bucket.

#### Scenario: Reject a What's New request at the backend

- **GIVEN** the Python function receives an HTTP API event for `POST /api/whatsNew` with the body `{"version": "1.6.1", "locale": "zh-TW"}`
- **WHEN** `lambda_handler` processes the event
- **THEN** the response status is 404 and the body's `error` is `未知的路徑: /api/whatsNew`
- **AND** the function makes no call to the photo bucket

#### Scenario: Define no What's New route in the templates

- **WHEN** the API template is evaluated with the test parameter file and with the production parameter file
- **THEN** no route key in either result contains `/api/whatsNew`
- **AND** the template defines no `HasWhatsNewRoute` condition

#### Scenario: Reject a What's New request at the production API

- **GIVEN** the release containing this change has been deployed to production
- **WHEN** a client sends `POST /api/whatsNew` to the production API base URL
- **THEN** the response status is 404
- **AND** submitting an article, polling its status, and packaging photos through the same base URL still succeed


<!-- @trace
source: 03-remove-whats-new
updated: 2026-12-04
code:
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - apps/backend/src/job_store/__init__.py
  - apps/backend/src/routes/__init__.py
  - apps/backend/tests/api.http
  - infra/README.md
  - infra/api-gateway.yaml
  - infra/photo-resources.yaml
tests:
  - apps/backend/tests/test_routes.py
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->

---
### Requirement: Project identities cannot access retired What's New data

After the retirement, the production photo bucket SHALL hold no objects under the `whatsnew/` prefix. No Lambda execution role defined by the shared templates and no operator policy created for this project SHALL grant read or write access to objects under that prefix or any listing permission limited to that prefix.

#### Scenario: Grant no What's New access in the templates

- **WHEN** the photo resources template is evaluated for test and for production
- **THEN** no policy statement of the Python execution role names a resource under `whatsnew/` or an `s3:prefix` condition for `whatsnew/`

#### Scenario: Remove the retired data

- **GIVEN** the `whatsnew/` objects have been copied to a backup location outside the repository
- **WHEN** the operator lists the production bucket under `whatsnew/`
- **THEN** the listing contains no objects

#### Scenario: Revoke operator access to the retired prefix

- **WHEN** an IAM policy simulation evaluates `s3:GetObject` and `s3:PutObject` on a `whatsnew/` key for `naver-prod-deployer`
- **THEN** both actions are implicitly denied

<!-- @trace
source: 03-remove-whats-new
updated: 2026-12-04
code:
  - apps/backend/.env.example
  - apps/backend/CLAUDE.md
  - apps/backend/README.md
  - apps/backend/docs/README_en-US.md
  - apps/backend/docs/README_zh-TW.md
  - apps/backend/pyproject.toml
  - infra/README.md
  - infra/api-gateway.yaml
  - infra/photo-resources.yaml
tests:
  - infra/contract/account/account_bootstrap_test.go
  - infra/contract/shared/api_gateway_test.go
  - infra/contract/shared/helpers_test.go
  - infra/contract/shared/photo_resources_test.go
-->