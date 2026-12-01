## MODIFIED Requirements

### Requirement: Empty gallery state

The gallery SHALL display a centered message when no photos are available. A successfully completed fetch with an empty photo list SHALL open the gallery and show the localized empty state without download actions. Opening the gallery without an available result for the requested article SHALL return to the blog input. A failed fetch SHALL show its error on the blog input and SHALL NOT open the empty gallery.

#### Scenario: No photos returned from fetch

- **WHEN** the gallery page loads with an empty photos array from a completed fetch
- **THEN** a centered localized "No photos" message is displayed and download actions are unavailable

#### Scenario: Open the gallery without a result

- **WHEN** the user opens a gallery URL without a result for that article
- **THEN** the Web app returns to the blog input

##### Example: Open a gallery URL in a fresh tab

- **GIVEN** the tab has no result for `sample-post`
- **WHEN** the user opens `/app/gallery/sample-post`
- **THEN** the Web app returns to `/app`

#### Scenario: Show a failed read on the blog input

- **WHEN** the user submits an article and extraction reports failure
- **THEN** the Web app stays on the blog input and displays the extraction error

##### Example: Display the failed task error

- **GIVEN** the user has submitted a public article with the AI switch enabled
- **WHEN** the status response contains `status: "failed"` and `result.errors: ["無法讀取文章"]`
- **THEN** the blog input displays `無法讀取文章`
