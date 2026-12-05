## ADDED Requirements

### Requirement: Model configuration is validated before any request

Before collecting threads or planning, the review SHALL read the provider and model of the `review` profile in `.github/lkai.json`, where the profile's fields override the fields of `default`. The name `fallback` SHALL be reserved for the fallback setting and SHALL NOT be accepted as a profile. The provider SHALL be one of `anthropic`, `openai`, `google`, or `codex`, and the model SHALL be non-empty and consist only of ASCII letters, digits, `.`, `_`, and `-`. When `.github/lkai.json` defines `fallback`, its `provider` SHALL satisfy the same provider rule, its `models` object SHALL map the primary model to a fallback model, and that fallback model SHALL satisfy the same model rule. The fallback pair SHALL differ from the primary pair in its provider, its model, or both. When any of these checks fails, the workflow SHALL fail with an error that names the setting to fix, SHALL NOT send any model request, and SHALL NOT publish a review. When `.github/lkai.json` does not define `fallback`, the review SHALL run without a fallback.

#### Scenario: Fallback model is resolved from the primary model

- **WHEN** the `review` profile and the `fallback` setting are valid
- **THEN** the review uses the profile's provider and model as the primary pair and the fallback provider with the model mapped from the primary model as the fallback pair

##### Example: Opus maps to Astra

- **GIVEN** `.github/lkai.json` has `review` with provider `anthropic` and model `claude-opus-5-5`, and `fallback` with provider `codex` and models `{"claude-opus-5-5": "gpt-6.2-astra", "claude-sonnet-5-5": "gpt-6.2-sol"}`
- **WHEN** the review reads its configuration
- **THEN** the primary pair is `anthropic / claude-opus-5-5` and the fallback pair is `codex / gpt-6.2-astra`

#### Scenario: Missing fallback mapping stops the review

- **WHEN** `.github/lkai.json` defines `fallback` but its `models` object has no entry for the primary model
- **THEN** the workflow fails with an error naming the primary model, no model request is sent, and no review is published

#### Scenario: Fallback identical to the primary pair stops the review

- **WHEN** the fallback provider equals the primary provider and the model mapped from the primary model equals the primary model
- **THEN** the workflow fails with an error naming that pair, no model request is sent, and no review is published

##### Example: Opus mapped to itself

- **GIVEN** `.github/lkai.json` has `review` with provider `anthropic` and model `claude-opus-5-5`, and `fallback` with provider `anthropic` and models `{"claude-opus-5-5": "claude-opus-5-5"}`
- **WHEN** the review reads its configuration
- **THEN** the configuration check fails with an error naming `anthropic / claude-opus-5-5`

#### Scenario: Unsupported provider stops the review

- **WHEN** the primary provider or the fallback provider is not `anthropic`, `openai`, `google`, or `codex`
- **THEN** the workflow fails with an error naming the provider value, no model request is sent, and no review is published

#### Scenario: Configuration without fallback keeps a single attempt

- **WHEN** `.github/lkai.json` does not define `fallback`
- **THEN** the configuration check succeeds and every model request is sent once with the primary pair

### Requirement: Failed model requests are retried once with the fallback model

Each chunk request and the synthesis request SHALL first be sent with the primary pair. When that attempt ends without an answer, meaning lkai exits with any code other than `0` and `2`, and a fallback pair is configured, the review SHALL send the same prompt with the same options once more with the fallback pair, and SHALL use the outcome of that second attempt as the outcome of the request. The review SHALL NOT retry a request whose primary attempt returned an incomplete answer (exit code `2`), SHALL NOT retry a request that succeeded, and SHALL NOT try any provider after the fallback pair. A request SHALL count as failed only when its final attempt fails, so the outcome rules for failed chunk requests and failed synthesis requests apply to the final attempt. For every request that used the fallback pair, the review SHALL print the primary attempt's messages, then a line that names the primary pair, its exit code, and the fallback pair, then the fallback attempt's messages, and the workflow SHALL emit a warning that names the request and the fallback pair. The heading of the published review body SHALL list each distinct pair that produced a successful chunk result or a successful synthesis result, in the order the requests were sent; when no request succeeded, the heading SHALL show the primary pair.

#### Scenario: Primary failure is answered by the fallback model

- **WHEN** a chunk request with the primary pair exits with code `1` and a fallback pair is configured
- **THEN** the same chunk is sent once with the fallback pair, its answer becomes the chunk's result, and the workflow emits a warning naming that chunk and the fallback pair

##### Example: Anthropic credits are exhausted

- **GIVEN** the primary pair is `anthropic / claude-opus-5-5`, the fallback pair is `codex / gpt-6.2-astra`, and the pull request produces one chunk
- **WHEN** the Anthropic request for chunk 1 exits with code `1` and the Codex request for chunk 1 exits with code `0` with a valid answer
- **THEN** the review is built from the Codex answer, the workflow emits a warning naming chunk 1 and `codex / gpt-6.2-astra`, and the review heading shows `codex / gpt-6.2-astra`

#### Scenario: Mixed providers are all named in the heading

- **WHEN** some requests succeed with the primary pair and others succeed only with the fallback pair
- **THEN** the review heading lists both pairs in the order the requests were sent

##### Example: second chunk falls back

- **GIVEN** the primary pair is `anthropic / claude-opus-5-5`, the fallback pair is `codex / gpt-6.2-astra`, and the pull request produces two chunks
- **WHEN** chunk 1 succeeds with the primary pair and chunk 2 succeeds only with the fallback pair
- **THEN** the review heading shows `anthropic / claude-opus-5-5、codex / gpt-6.2-astra`

#### Scenario: Incomplete answer is not retried

- **WHEN** a chunk request with the primary pair exits with code `2`
- **THEN** no fallback request is sent for that chunk and the chunk counts as failed

#### Scenario: Both attempts fail

- **WHEN** a chunk request exits with code `1` with the primary pair and with code `64` with the fallback pair
- **THEN** the chunk counts as failed, the log shows the messages of both attempts separated by the line naming both pairs, and the workflow fails
