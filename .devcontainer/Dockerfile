# Dev Container 的映像：在 Dev Container 的基底映像上放進固定版本的 uv。
# Node.js、pnpm、Python、Go 與 AWS CLI 仍由 devcontainer.json 的 features 安裝；uv 沒有官方的 feature，所以在這裡安裝。
FROM mcr.microsoft.com/devcontainers/base:bookworm

# 從固定版本的 uv 映像複製 uv 與 uvx 執行檔，做法和 apps/backend/Dockerfile 相同。
# 映像參照（標籤與 @sha256 摘要）必須和 apps/backend/Dockerfile 的 uv 映像逐字相同，
# 版本也就等於 apps/backend/pyproject.toml 的 [tool.uv] required-version；版本不同時，uv 會拒絕處理這個專案。
# apps/backend/tests/test_build_config_dockerfile.py 會檢查兩份 Dockerfile 是否相同，所以升級 uv 時要三處一起改：
# required-version、apps/backend/Dockerfile 與這裡。
COPY --from=ghcr.io/astral-sh/uv:0.14.0@sha256:63f073253f2826c7776cfd6072c08003422c4ada0ed87c7edc734ad2358f2c7f /uv /uvx /usr/local/bin/
