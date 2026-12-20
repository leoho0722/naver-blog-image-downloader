## ADDED Requirements

### Requirement: Deployment gates decide on one snapshot of main

The build and the deployment of the shared deployment workflow used by Backend CD, Backend Go CD, and Platform CD, and the version job of Web CD, are deployment gates. In each deployment gate, the version check SHALL perform the single fetch of `main` shared by the version check and the content check, record the commit that `main` pointed to, and check the version of the verified commit against that recorded commit, while the content check SHALL compare the deployed content against the same recorded commit (`Verify commit is on main` fetches `main` separately solely to verify that the commit is contained in `main`). The content check of a gate SHALL NOT fetch `main` again. When the content check receives no recorded commit, or a value that is not a full commit SHA, it SHALL fail without building or pushing an image, updating a stack, or building or deploying GitHub Pages, and its error SHALL state that the content could not be compared. A commit that reaches `main` after a gate fetched it SHALL be checked by the next gate or by the release before the release tag is created, as defined by the requirement "Release workflows deploy only the latest content of a version". The release of `release-component.yml` already reads the version and the deployed content from one fetch of `main` and SHALL keep doing so.

#### Scenario: Keep the gate on its snapshot when main bumps only the version file

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that changes only the version file reaches `main` before the content check of that build runs
- **THEN** the content check compares A with the recorded commit, passes, and the deployment of A, which fetches `main` again before obtaining AWS credentials, fails with the error that the version of A is not the version declared on `main`

##### Example: A platform bump during the build of platform 1.0.1

- **GIVEN** commit A declares `infra/platform/VERSION` `1.0.1`, no `platform-v1.0.1` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C changes only `infra/platform/VERSION` to `1.0.2` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `1.0.1` is not the version declared on `main`

#### Scenario: Report the newer version instead of replaced content

- **GIVEN** the build of commit A fetched `main` at a commit that declares the version of A and has the deployed content of A
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that build runs
- **THEN** the content check does not fail with the error that a newer commit of the same version replaced the deployed content, and the deployment of A fails before obtaining AWS credentials with the error that the version of A is not the version declared on `main`

##### Example: A backend bump to 2.1.9 during the build of 2.1.8

- **GIVEN** commit A declares `apps/backend/pyproject.toml` version `2.1.8`, no `backend-v2.1.8` tag exists, and the build of A recorded `main` at A
- **WHEN** commit C bumps the version to `2.1.9` and changes `apps/backend/src/app.py` after the version check and before the content check of that build
- **THEN** the content check passes against A, and the deployment of A fails before obtaining AWS credentials with the error that `2.1.8` is not the version declared on `main`

#### Scenario: Keep the Web version job on its snapshot when main moves to a newer version

- **GIVEN** the version job of Web CD for commit A fetched `main` at a commit that declares the version of A and has the deployed content of A, and that version has no release tag
- **WHEN** commit C that declares a newer version and changes the deployed content reaches `main` before the content check of that version job runs
- **THEN** the content check compares A with the recorded commit and passes, Web CD deploys A to GitHub Pages, and the release of A, running in the same attempt, creates the release tag and Release of the version of A on A

##### Example: A web bump to 1.8.3 during the version job of 1.8.2

- **GIVEN** commit A declares `apps/web/package.json` version `1.8.2`, no `web-v1.8.2` tag exists, and the version job of A recorded `main` at A
- **WHEN** commit C bumps the version to `1.8.3` and changes `apps/web/src/App.tsx` after the version check and before the content check of that version job
- **THEN** the content check passes against A, Web CD deploys A, the release of A creates `web-v1.8.2` on A, and the Web CD run for C deploys `1.8.3`

#### Scenario: Fail the content check without a recorded commit

- **WHEN** the content check of a deployment gate runs without a recorded commit of `main`, or with a value that is not a full commit SHA
- **THEN** it fails without building or pushing an image, updating a stack, or building or deploying GitHub Pages, and its error states that the deployed content could not be compared
