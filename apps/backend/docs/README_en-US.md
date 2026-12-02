# Naver Blog Image Downloader Lambda

[繁體中文](README_zh-TW.md)

A utility API deployed on AWS Lambda with a modular routing architecture supporting multiple endpoints. Currently includes extracting high-quality image URLs from Naver Blog articles and a What's New feature. Uses **API Gateway v2 (HTTP API)** + **async polling** architecture.

## Project Structure

```text
.
├── src/                        # Source code
│   ├── app.py                  #   Lambda entry point, route dispatching
│   ├── router.py               #   Lightweight router (@route decorator)
│   ├── routes/                 #   Route module package
│   │   ├── __init__.py         #     Import all route modules
│   │   ├── photos.py           #     /api/photos — image extraction
│   │   └── whats_new.py        #     /api/whatsNew — What's New
│   ├── data_models.py          #   JobStatus enum, DownloadResult dataclass
│   ├── job_store/              #   S3 storage package (OOP architecture)
│   │   ├── base.py             #     BaseStore (ABC)
│   │   ├── job.py              #     JobStore — job CRUD
│   │   ├── log.py              #     LogStore — debug logs
│   │   └── whats_new.py        #     WhatsNewStore — What's New data
│   ├── helper.py               #   Helper functions (time, debug output)
│   └── response_builder.py     #   HTTP Response Builder
├── tests/                      # Tests
│   └── api.http                #   REST Client API test file
├── mock/                       # Mock data for testing
├── scripts/                    # Management scripts
│   └── manage_whats_new.py     #   Manage whatsNew JSON files in S3 (upload, list)
├── Dockerfile                  # Container image definition
├── requirements.txt            # Python dependencies
└── pyproject.toml              # Ruff linter configuration and backend version
```

> The backend has no deployment scripts or Makefile deploy targets. Lambda, S3, IAM and API Gateway are all defined by the CloudFormation templates in the monorepo's [`infra/`](../../../infra/README.md) directory; see "Deployment" below.

## Environment Variables

In `apps/backend`, copy `.env.example` to `.env` (`.env` is not committed) and fill in only the values used by local development and the management tools:

```bash
# AWS region (used by tests/api.http and scripts/manage_whats_new.py)
AWS_REGION=your_aws_region

# API Gateway ID (used by the REST Client tests in tests/api.http)
API_GATEWAY_ID=your_api_gateway_id

# S3 configuration (async job storage; also read by scripts/manage_whats_new.py)
S3_BUCKET_NAME=your_s3_bucket_name
```

**Do not put AWS keys in `.env`.** Deployment now goes entirely through CloudFormation and GitHub OIDC, so no deployment keys are needed on your machine. The environment variables the Lambda function uses at runtime (`S3_BUCKET_NAME`, `DEBUG_MODE`, `AI_IMAGE_HOSTS`, and so on) are set by `infra/photo-resources.yaml`, not by this file.

## Deployment

The backend is not deployed from a local machine. Every AWS resource is managed by the CloudFormation templates in [`infra/`](../../../infra/README.md), and deployment is done by GitHub Actions or by an approved local identity:

| Environment | How it is deployed | Notes |
|-------------|--------------------|-------|
| Production | Merge to `main`; **Backend CD** deploys automatically | Assumes the production deployment role through GitHub OIDC, builds the image, then updates `prod-photo-resources` and `prod-api-gateway` through CloudFormation in that order. The tag and Release are created only after both stacks succeed |
| Test | Run the **Deploy Test** workflow manually (`.github/workflows/deploy-test.yml`) | Enter the branch or commit to deploy. The images are built from that commit; the templates and parameter files always come from `main`. Merging to `main` does not deploy the test environment |
| Account base (deployment roles, execution roles, ECR repositories) | Deployed locally with a temporarily enabled `naver-prod-deployer` | Not deployed by CD; see [`infra/README.md`](../../../infra/README.md) |

To start a test deployment:

```bash
gh workflow run deploy-test.yml --ref main -f ref=<branch or commit to deploy>
```

For rollback, emergency procedures and the pre-release checklist, see the sections "Rollback and emergency procedures" (回復與緊急程序) and "Release checklist" (發版檢查清單) in [`infra/README.md`](../../../infra/README.md), which is written in Traditional Chinese.

### Managing What's New content

The content for `/api/whatsNew` lives under `whatsnew/` in S3 and is managed with `scripts/manage_whats_new.py`. It needs write access, so use a temporarily enabled `naver-prod-deployer` (disabled by default; get approval before using it):

1. **First remove any old AWS keys from your local `.env`** (`AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`). The script loads `.env` first, and keys in `.env` override the `AWS_PROFILE` below, so `naver-prod-deployer` would not actually be used.
2. Temporarily enable the `naver-prod-deployer` access key (see the section "Local operator identities" (本機操作身分) in [`infra/README.md`](../../../infra/README.md) for how to enable and disable it).
3. From `apps/backend`, run the script with `AWS_PROFILE`:

```bash
AWS_PROFILE=naver-prod-deployer uv run --with boto3 scripts/manage_whats_new.py list
AWS_PROFILE=naver-prod-deployer uv run --with boto3 scripts/manage_whats_new.py upload -v 1.5.0 -d mock/
```

4. Disable the access key again as soon as you are done.

## API Usage

### `POST /api/photos` — Image Extraction

#### Submit a Download Request

```json
{
  "action": "download",
  "blog_url": "https://blog.naver.com/username/post_id"
}
```

Response (HTTP 202):

```json
{
  "job_id": "uuid-string",
  "status": "processing"
}
```

#### Query Job Status

```json
{
  "action": "status",
  "job_id": "uuid-string"
}
```

Response (completed, HTTP 200):

```json
{
  "job_id": "uuid-string",
  "status": "completed",
  "result": {
    "total_images": 10,
    "successful_downloads": 10,
    "failure_downloads": 0,
    "image_urls": [
      "https://postfiles.pstatic.net/...",
      "https://postfiles.pstatic.net/..."
    ],
    "errors": [],
    "elapsed_time": 15.23
  }
}
```

### `POST /api/whatsNew` — What's New

Retrieves What's New data from S3 based on app version and locale.

S3 path format: `whatsnew/<version>/whats_new_<locale>.json`

```json
{
  "version": "1.4.0",
  "locale": "zh-TW"
}
```

Response (HTTP 200):

```json
{
  "version": "1.4.0",
  "onboarding": [...],
  "whatsNew": [...]
}
```

### Response Fields (photos)

| Field                         | Description                                      |
| ----------------------------- | ------------------------------------------------ |
| `job_id`                      | Job ID (used for polling)                        |
| `status`                      | Job status (`processing` / `completed` / `failed`) |
| `result.total_images`         | Total number of images found in the article      |
| `result.successful_downloads` | Number of images with URLs successfully retrieved |
| `result.failure_downloads`    | Number of images that failed to process          |
| `result.image_urls`           | List of image URLs                               |
| `result.errors`               | List of error messages                           |
| `result.elapsed_time`         | Processing time (in seconds)                     |

## CI/CD (GitHub Actions)

- **Backend CI** (`.github/workflows/backend-ci.yml`): Runs when `apps/backend/**`, the two shared templates (`infra/photo-resources.yaml`, `infra/api-gateway.yaml`), their four parameter files, or `infra/contract/shared/**` change. It has three jobs:
  - Ruff lint + format checks (on PRs a failed check is auto-fixed and committed back to the PR branch; on `push` unformatted code fails the job).
  - Python unit tests.
  - Template checks: `cfn-lint` on the two shared templates plus the `shared` contract tests in `infra/contract`, as a gate before anything reaches production.
- **Backend CD** (`.github/workflows/backend-cd.yml`): Triggered through `workflow_run` after Backend CI succeeds. All three jobs only handle commits that this repository pushed to `main`: CI must have succeeded, the trigger must be a `push`, the source repository must be this repository (not a fork), the branch must be `main`, and the checked-out commit must be an ancestor of `origin/main`, otherwise the job fails.
  1. **build** (only `contents: read`, no AWS permissions): reads `project.version` from `apps/backend/pyproject.toml` to form the `backend-v<semver>` tag; fails if that tag already exists (bump the version before releasing); builds the Docker image and stores it as an artifact (kept for 1 day).
  2. **deploy** (`environment: production`, the only job that can request an OIDC token): loads the image built by `build`, pushes it to the production ECR repository with the tag `<version>-<first 12 characters of the commit>`, then updates `prod-photo-resources` and `prod-api-gateway` in that order using the image digest, the parameter files in `infra/params/`, and the production CloudFormation execution role. This job installs no packages and runs no scripts from the commit.
  3. **release** (only `contents: write`): collects the commits since the previous tag; generates release notes with LKAIKit's `lkai` CLI on a macOS runner (provider and model configured in `.github/lkai.json`); creates the git tag `backend-v<semver>` on the deployed commit and publishes the GitHub Release.

**GitHub settings**: the `production` environment (deployment branches limited to `main`) holds the secret `AWS_ACCOUNT_ID` and the variable `AWS_REGION`; the repository secret `LKAI_ANTHROPIC_API_KEY` is used for release notes. Backend CD no longer uses any AWS keys.

**Release flow**: bump `project.version` in `apps/backend/pyproject.toml` → merge to main through a PR → Backend CI passes → Backend CD deploys and creates the `backend-v<version>` release. Any change to the code, the shared templates or their parameter files needs a version bump; without one, Backend CD fails in the build job and deploys nothing.

## Lambda Function Configuration

The function's memory, timeout, environment variables and execution role permissions are all managed by `infra/photo-resources.yaml`, and every deployment applies the template's values. Do not change them in the console or with `aws lambda update-function-configuration`; the next deployment will overwrite the change. To adjust a setting, edit the template, review it in a PR, and deploy it with a backend version bump.

- **Memory**: 2048 MB
- **Timeout**: 120 seconds
- **Ephemeral storage**: 512 MB
- **Runtime**: Container Image

## Notes

1. This service only extracts image URLs and does not download image files
2. Uses a Chromium browser for web operations, which consumes more memory
3. Processing time depends on the number of images in the article
4. Job records in S3 are automatically expired and cleaned up after 1 day
