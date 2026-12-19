## MODIFIED Requirements

### Requirement: The job service loads only job code

The job service entry and every module it imports, directly or indirectly, including imports written inside functions and the parent packages loaded with a submodule, SHALL NOT import the photo extraction package, the packaging package, or Playwright, and the only modules of the route package it SHALL import are the package itself (`routes`) and the job route module (`routes.jobs`). The package route module (`routes.packages`) and any route module added later SHALL NOT be imported.

#### Scenario: Check the imports of the job service entry

- **WHEN** the architecture boundary tests read the import chain starting at the job service entry
- **THEN** the chain contains no module under `extraction` or `packager` and no `playwright` import, and the only modules under `routes` in the chain are `routes` and `routes.jobs`
