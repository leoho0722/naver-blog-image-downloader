## MODIFIED Requirements

### Requirement: The AI route answers cross-origin requests in production

The production API SHALL answer cross-origin preflight requests through its API Gateway CORS configuration, allowing only the origin of the production website `https://naver-blog.leoho.app`, the methods `GET`, `OPTIONS`, and `POST`, and the request headers `content-type` and `idempotency-key`, without invoking the Go function or the Python function. The CORS configuration covers the whole production API, so the Python route `POST /api/photos`, the job status route `GET /api/jobs/{job_id}`, and the package routes `POST /api/packages` and `GET /api/packages/{package_id}` SHALL allow the same origin, methods, and request headers as the AI route `POST /api/photos/agent`. The production API SHALL NOT allow the wildcard origin `*`, and a preflight request from any origin other than `https://naver-blog.leoho.app` SHALL NOT receive an `access-control-allow-origin` header. A request that a browser sends without a preflight from any other origin SHALL NOT receive an `access-control-allow-origin` header either, even though the Python function returns its own CORS headers.

#### Scenario: Answer the AI preflight in production

- **WHEN** a browser on the production website origin `https://naver-blog.leoho.app` sends a preflight `OPTIONS` request for `POST /api/photos/agent` that asks to send `Content-Type` and `Idempotency-Key`
- **THEN** the production API returns HTTP 204 with headers that allow that origin, the `POST` method, and both request headers, and the Go function is not invoked

##### Example: Preflight response headers

- **GIVEN** an `OPTIONS /api/photos/agent` request with `Origin: https://naver-blog.leoho.app`, `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type,idempotency-key`
- **WHEN** the production API responds
- **THEN** the status is 204, `access-control-allow-origin` is `https://naver-blog.leoho.app`, `access-control-allow-methods` lists exactly `GET`, `OPTIONS`, and `POST`, and `access-control-allow-headers` is `content-type,idempotency-key`

#### Scenario: Apply the GitHub Pages origin to the Python routes

- **WHEN** a browser on `https://naver-blog.leoho.app` sends a preflight request for `POST /api/photos` to the production API that asks to send `Content-Type`
- **THEN** the response is HTTP 204, allows the origin `https://naver-blog.leoho.app` and the methods `GET`, `OPTIONS`, and `POST`, and the Python function is not invoked

#### Scenario: Refuse other origins in production

- **WHEN** a browser on any origin other than `https://naver-blog.leoho.app` sends a preflight request for `POST /api/photos` or `POST /api/photos/agent` to the production API
- **THEN** the response does not include an `access-control-allow-origin` header, so the browser does not send the `POST` request

##### Example: Origins the production API refuses

- **GIVEN** a preflight request with `Access-Control-Request-Method: POST` and `Access-Control-Request-Headers: content-type`
- **WHEN** the request carries one of the origins below
- **THEN** the production API response has no `access-control-allow-origin` header

| Origin | Route | Notes |
| ------ | ----- | ----- |
| `http://localhost:5173` | `POST /api/photos` | local `pnpm dev` on its default port |
| `http://localhost:4173` | `POST /api/photos/agent` | local preview; local development calls the test API instead |
| `https://other.example` | `POST /api/photos/agent` | third-party website |
| `https://leoho0722.github.io` | `POST /api/photos/agent` | former website origin, replaced by the custom domain |

#### Scenario: Refuse other origins without a preflight

- **WHEN** a page on any origin other than `https://naver-blog.leoho.app` sends a `POST /api/photos` request that the browser does not preflight, such as one with `Content-Type: text/plain`
- **THEN** the production API response does not include an `access-control-allow-origin` header, even though the Python function returns `Access-Control-Allow-Origin: *`, so the page cannot read the response

##### Example: Simple POST from a third-party website

- **GIVEN** a `POST /api/photos` request with `Origin: https://other.example`, `Content-Type: text/plain` and the body `{}`
- **WHEN** the production API responds
- **THEN** the response has no `access-control-allow-origin` header

#### Scenario: Allow GitHub Pages to read the resource routes

- **WHEN** a page on the listed origin sends `GET /api/jobs/{job_id}` or `GET /api/packages/{package_id}` to the production API without custom request headers, so the browser sends no preflight
- **THEN** the response carries the listed `access-control-allow-origin` value

##### Example: Origins of a simple GET

| Origin | `access-control-allow-origin` |
| --- | --- |
| `https://naver-blog.leoho.app` | `https://naver-blog.leoho.app` |
| `https://leoho0722.github.io` | absent |
| `https://other.example` | absent |
| `http://localhost:5173` | absent |
