## REMOVED Requirements

### Requirement: Release workflows run only for commits pushed to main

**Reason**: Release workflow rules move to the new `delivery-pipelines` capability, which owns CI checks, version gates, deployments, and releases; `infrastructure-environments` keeps only environments, stacks, roles, and resource adoption.

**Migration**: The requirement continues unchanged as "Release workflows run only for commits pushed to main" in `delivery-pipelines`.

### Requirement: Backend CD deploys production through CloudFormation

**Reason**: Backend release rules move to the new `delivery-pipelines` capability, and the move changes one behavior: a backend version that already has a release tag is skipped with notices instead of failing the workflow.

**Migration**: The requirement continues as "Backend CD deploys production through CloudFormation" in `delivery-pipelines`; the scenario "Fail on an unchanged backend version" is replaced by "Skip an unchanged backend version", and Backend CI uses the same path filters for pushes as for pull requests.
