## ADDED Requirements

### Requirement: Release lines take stack files and the Dockerfile from fixed names

The shared deployment workflow SHALL accept, for each stack, only the production parameter file `infra/params/<stack name>.json` and only the template whose file name is the stack name without its `prod-` prefix followed by `.yaml`, located in `infra/` or `infra/platform/`. It SHALL fail before building an image or obtaining AWS credentials when a stack names any other parameter file or template, or when a template with that file name exists in both `infra/` and `infra/platform/`. For a release line that builds an image, it SHALL accept only the file named `Dockerfile` directly in the build context as the Dockerfile and SHALL fail before building otherwise. Each of these failures SHALL name the stack or input, the path the caller passed, and the path the rule requires. The contract checks SHALL reject a caller whose stacks break these rules, and the current stacks and Dockerfiles of Backend CD, Backend Go CD, and Platform CD SHALL pass them.

#### Scenario: Reject a stack that switches to another existing parameter file

- **GIVEN** `infra/params/prod-photo-resources.json` and `infra/params/prod-ai-parser.json` both exist
- **WHEN** a deployment passes the stack line `prod-photo-resources|infra/photo-resources.yaml|infra/params/prod-ai-parser.json|PythonImageUri`
- **THEN** the build fails before building an image, and its error names `prod-photo-resources`, `infra/params/prod-ai-parser.json`, and `infra/params/prod-photo-resources.json`

#### Scenario: Reject a template that does not match the stack name

- **GIVEN** `infra/platform/photo-storage.yaml` and `infra/platform/api-gateway.yaml` both exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/api-gateway.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names `infra/platform/api-gateway.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject a template name found in both template directories

- **GIVEN** both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml` exist
- **WHEN** a deployment passes the stack line `prod-photo-storage|infra/platform/photo-storage.yaml|infra/params/prod-photo-storage.json|`
- **THEN** the build fails before obtaining AWS credentials, and its error names both `infra/photo-storage.yaml` and `infra/platform/photo-storage.yaml`

#### Scenario: Reject another Dockerfile in the build context

- **GIVEN** `apps/backend/Dockerfile` and `apps/backend/Dockerfile.alt` both exist
- **WHEN** a deployment that builds an image from `apps/backend` passes `apps/backend/Dockerfile.alt` as its Dockerfile
- **THEN** the build fails before building an image, and its error names `apps/backend/Dockerfile.alt` and `apps/backend/Dockerfile`

#### Scenario: Accept the current release lines

- **WHEN** Backend CD, Backend Go CD, and Platform CD pass their current stacks and image inputs
- **THEN** the input validation passes, and the deployed content of Backend CD lists `apps/backend/Dockerfile.dockerignore` right after `apps/backend/.dockerignore`

## MODIFIED Requirements

### Requirement: Release workflows deploy only the latest content of a version

Backend CD, Backend Go CD, and Platform CD through their shared deployment workflow, and Web CD, SHALL compare the deployed content of the verified commit, not only its version. The deployed content of a release line SHALL consist of the template and the production parameter file of every stack the line updates and, for a release line that builds an image, the image sources the line declares: for Backend CD `apps/backend/Dockerfile`, `apps/backend/.dockerignore`, `apps/backend/Dockerfile.dockerignore`, `apps/backend/pyproject.toml`, `apps/backend/uv.lock`, and `apps/backend/src`; for Backend Go CD everything under `apps/backend-go` except files ending in `_test.go`, the `testdata` directory, and files ending in `.md`. An image source that exists in neither compared commit SHALL count as unchanged, and adding it SHALL count as a change of the deployed content. The deployed content of Web CD, which updates no stack, SHALL be everything under `apps/web` except the `apps/web/src/__tests__` directory, `apps/web/CLAUDE.md`, and `apps/web/.env.example`. When the version of the verified commit has no release tag and equals the version declared on the latest `main`, the build SHALL fail before building or pushing an image, or before building the GitHub Pages artifact, when the deployed content of the verified commit differs from that of the latest `main`. For a release line that updates stacks, the deployment SHALL check again before obtaining AWS credentials and SHALL fail without pushing an image or updating a stack when it differs. Web CD SHALL NOT check again before deploying GitHub Pages, because its deployment job checks out no repository content. A failed run SHALL create no tag or Release, and its error SHALL list the differing files and tell the operator that the CD run of the latest `main` commit deploys that version. After the stacks are updated or GitHub Pages is deployed, and before the release tag is created, the release SHALL fetch the latest `main` once more. When that `main` declares a different version and the release runs in the same attempt as the deployment, the release SHALL create the release tag and Release of the deployed version. When only the release is re-run and that `main` declares a different version, the release SHALL compare the deployed content with that of the last later commit on `main` that still declares the deployed version, create the release tag and Release when it is the same, and fail without creating them when it differs, with an error that lists the differing files and tells the operator to confirm which run last updated the stacks for that version. When it declares the same version, the release SHALL compare the deployed content with that of that `main` and, when it differs, SHALL fail without creating the release tag or Release; its error SHALL state that production already runs the content of the verified commit and that the CD run of a later commit on `main` deploys that version and creates the release tag, and SHALL list the differing files. When `main` cannot be fetched, its version cannot be read, or the content cannot be compared, the release SHALL fail without creating the release tag or Release, and its error SHALL tell the operator to re-run the release after fixing the cause. A commit with the same version and different deployed content that reaches `main` after that last fetch is not part of the comparison; its CD run skips and reports the warning described below. When the version of the verified commit already has a release tag, the run SHALL still skip and succeed. It SHALL report one warning that names the release tag, states that the listed files differ from the released content and need another version bump to be deployed, and lists those files, when the commit the release tag points to is an ancestor of the verified commit and the deployed content of the two commits differs. It SHALL NOT report that warning when the deployed content is the same, or when the verified commit is an ancestor of the commit the release tag points to; in the latter case it SHALL state that the release tag already contains the content of the verified commit. A release line that declares image sources outside its build context, declares image sources without building an image, or builds an image without declaring image sources SHALL fail before building.

#### Scenario: Do not deploy content that main has replaced under the same version

- **GIVEN** commit A declares a version without a release tag and commit B, merged to `main` after A, declares the same version and changes the deployed content
- **WHEN** the CD run for commit A starts after commit B is on `main`
- **THEN** the run for A fails without building or pushing an image, updating a stack, building or deploying GitHub Pages, or creating a tag, its error lists the files B changed, and the run for B deploys and creates the release tag on B

##### Example: A parameter fix merged before the platform release

- **GIVEN** commit A bumps `infra/platform/VERSION` to `1.0.1`, commit B changes `infra/params/prod-api-gateway.json` and keeps `1.0.1`, both are on `main`, and no `platform-v1.0.1` tag exists
- **WHEN** Platform CD runs for commit A
- **THEN** it fails, updates no stack, creates no `platform-v1.0.1` tag, and its error lists `infra/params/prod-api-gateway.json`

##### Example: A .dockerignore fix merged before the backend release

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and changes only `apps/backend/.dockerignore`, both are on `main`, and no `backend-v2.1.8` tag exists
- **WHEN** Backend CD runs for commit A
- **THEN** it fails before building an image, creates no `backend-v2.1.8` tag, and its error lists `apps/backend/.dockerignore`

##### Example: A Dockerfile.dockerignore added before the backend release

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and only adds `apps/backend/Dockerfile.dockerignore`, both are on `main`, and no `backend-v2.1.8` tag exists
- **WHEN** Backend CD runs for commit A
- **THEN** it fails before building an image, creates no `backend-v2.1.8` tag, and its error lists `apps/backend/Dockerfile.dockerignore`

##### Example: A page fix merged before the web release

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2`, commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`, both are on `main`, and no `web-v1.8.2` tag exists
- **WHEN** Web CD runs for commit A
- **THEN** it fails before building the GitHub Pages artifact, deploys nothing, creates no `web-v1.8.2` tag, and its error lists `apps/web/src/App.tsx`

#### Scenario: Check the content again before deploying

- **GIVEN** the build of commit A found the same deployed content as the latest `main`, and A belongs to a release line that updates stacks
- **WHEN** commit B with the same version and different deployed content reaches `main` before the deployment of A obtains AWS credentials
- **THEN** the deployment of A fails without pushing an image, updating a stack, or creating a tag

#### Scenario: Do not create the release when main changed during the deployment

- **GIVEN** the deployment of commit A passed its content checks and updated the stacks or deployed GitHub Pages, and its version has no release tag
- **WHEN** the `main` that the release of A fetches before creating the release tag contains commit B with the same version and different deployed content
- **THEN** the release of A fails without creating the release tag or Release, its error lists the files B changed, and the run for B deploys and creates the release tag on B

##### Example: A Go fix merged during the stack update

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.7`, the deployment of A updated `prod-ai-parser`, and commit B keeps `1.0.7` and changes `apps/backend-go/article.go`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it fails, creates no `backend-go-v1.0.7` tag or Release, and its error lists `apps/backend-go/article.go`

##### Example: A page fix merged during the GitHub Pages deployment

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2`, Web CD deployed A to GitHub Pages, and commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it fails, creates no `web-v1.8.2` tag or Release, and its error lists `apps/web/src/App.tsx`, and the Web CD run for B deploys B and creates `web-v1.8.2` on B

#### Scenario: Release the deployed version when main moved to a newer version

- **GIVEN** the deployment of commit A updated the stacks for a version without a release tag
- **WHEN** the `main` that the release of A, running in the same attempt as the deployment, fetches contains commit B that declares a different version
- **THEN** the release of A creates the release tag and Release of its version on A

##### Example: A Go version bump merged during the stack update

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.7`, the deployment of A updated `prod-ai-parser`, and commit B bumps `apps/backend-go/VERSION` to `1.0.8` and changes `apps/backend-go/article.go`
- **WHEN** the release of A runs after commit B is on `main`
- **THEN** it creates `backend-go-v1.0.7` on commit A, and the run for B deploys `1.0.8`

#### Scenario: Do not release a superseded commit when only the release is re-run

- **GIVEN** the deployments of commit A and of the later commit B both updated the stacks for the same version, B changed the deployed content, neither release created the release tag, and commit C then declared a different version on `main`
- **WHEN** only the release of A is re-run
- **THEN** the release of A fails without creating the release tag or Release and its error lists the files B changed, while a re-run of only the release of B creates the release tag on B

##### Example: Re-run an older Go release after the version moved on

- **GIVEN** commits A and B declare `apps/backend-go/VERSION` `1.0.7`, B changes `apps/backend-go/article.go`, the deployments of A and B both updated `prod-ai-parser`, no `backend-go-v1.0.7` tag exists, and commit C bumps `apps/backend-go/VERSION` to `1.0.8`
- **WHEN** only the release of A is re-run
- **THEN** it fails, creates no `backend-go-v1.0.7` tag, and its error lists `apps/backend-go/article.go`

#### Scenario: Deploy when only content outside the deployed content changed

- **GIVEN** commit A declares a version without a release tag and commit B, merged after A with the same version, changes only files outside the deployed content
- **WHEN** the CD run for commit A starts after commit B is on `main`
- **THEN** the run for A deploys and creates the release tag on A

##### Example: A Go test change after the Go version bump

- **GIVEN** commit A bumps `apps/backend-go/VERSION` to `1.0.6` and commit B keeps `1.0.6` and changes only `apps/backend-go/parser_test.go` and `apps/backend-go/README.md`
- **WHEN** Backend Go CD runs for commit A after commit B is on `main`
- **THEN** it deploys commit A and creates `backend-go-v1.0.6` on commit A

##### Example: A web test change after the web version bump

- **GIVEN** commit A bumps `apps/web/package.json` to `1.8.2` and commit B keeps `1.8.2` and changes only `apps/web/src/__tests__/routes.test.tsx` and `apps/web/CLAUDE.md`
- **WHEN** Web CD runs for commit A after commit B is on `main`
- **THEN** it deploys commit A to GitHub Pages and creates `web-v1.8.2` on commit A

#### Scenario: Warn when a released version's deployed content changed

- **GIVEN** the release tag of the version points to commit A and commit B, merged after A, keeps that version and changes the deployed content
- **WHEN** the CD run for commit B skips because the release tag exists
- **THEN** the run succeeds without building an image or a GitHub Pages artifact, updating a stack, deploying GitHub Pages, or creating a tag, and reports one warning that names the release tag and lists the files B changed

##### Example: A template fix after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and changes `infra/photo-resources.yaml` and `apps/backend/src/app.py`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-v2.1.7` and lists `infra/photo-resources.yaml` and `apps/backend/src/app.py`

##### Example: A Dockerfile.dockerignore added after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and only adds `apps/backend/Dockerfile.dockerignore`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-v2.1.7` and lists `apps/backend/Dockerfile.dockerignore`

##### Example: A fix merged after the last check before the release tag

- **GIVEN** the release of commit A for `1.0.7` fetched `main` before commit B was merged, commit B keeps `1.0.7` and changes `apps/backend-go/article.go`, and `backend-go-v1.0.7` was created on A
- **WHEN** Backend Go CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports a warning that names `backend-go-v1.0.7` and lists `apps/backend-go/article.go`

##### Example: A page change without a bump after web-v1.8.2

- **GIVEN** the tag `web-v1.8.2` points to commit A and commit B keeps `1.8.2` and changes `apps/web/src/App.tsx`
- **WHEN** Web CD runs for commit B
- **THEN** the run succeeds, deploys nothing to GitHub Pages, and reports a warning that names `web-v1.8.2` and lists `apps/web/src/App.tsx`

#### Scenario: Stay quiet when only content outside the deployed content changed after a release

- **GIVEN** the release tag of the version points to commit A and commit B keeps that version and changes only files outside the deployed content
- **WHEN** the CD run for commit B skips because the release tag exists
- **THEN** the run succeeds and reports no warning that the deployed content changed

##### Example: A Python test change after backend-v2.1.7

- **GIVEN** the tag `backend-v2.1.7` points to commit A and commit B keeps `2.1.7` and changes only `apps/backend/tests/test_workers.py`
- **WHEN** Backend CD runs for commit B
- **THEN** the run succeeds, builds no image, and reports no warning that the deployed content changed

#### Scenario: Stay quiet when the release tag is on a newer commit

- **GIVEN** commit A and commit B, merged after A, declare the same version, B changes the deployed content, and the release tag of that version points to B
- **WHEN** the CD run for commit A skips because the release tag exists
- **THEN** the run succeeds without building an image, updating a stack, or creating a tag, reports no warning that the deployed content changed, and states that the release tag already contains the content of A

##### Example: An older commit skipped after backend-v2.1.8 was created on a newer commit

- **GIVEN** commit A bumps `apps/backend/pyproject.toml` to `2.1.8`, commit B keeps `2.1.8` and changes `apps/backend/src/app.py`, and the tag `backend-v2.1.8` points to commit B
- **WHEN** Backend CD runs for commit A
- **THEN** the run succeeds, builds no image, and reports no warning that the deployed content changed

#### Scenario: Reject image sources outside the build context

- **WHEN** a release line that builds an image from `apps/backend` declares `apps/web/src` as an image source
- **THEN** the build fails before building an image
