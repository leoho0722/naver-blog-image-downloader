FROM mcr.microsoft.com/playwright/python:v1.65.3-noble

# 從固定版本的 uv 映像只複製 uv 執行檔，用來依 uv.lock 安裝依賴。
# 版本必須等於 pyproject.toml 的 [tool.uv] required-version（tests/test_build_config.py 會檢查）。
COPY --from=ghcr.io/astral-sh/uv:0.13.10 /uv /bin/uv

# 設置環境變數
ENV PYTHONUNBUFFERED=1
ENV PLAYWRIGHT_BROWSERS_PATH=/ms-playwright
ENV LAMBDA_TASK_ROOT=/var/task
# 虛擬環境的固定位置，和 /var/task 的程式碼分開
ENV UV_PROJECT_ENVIRONMENT=/opt/venv
# 以基底映像的系統 Python 3.12 建立虛擬環境；必須等於 .python-version（tests/test_build_config.py 會檢查）
ENV UV_PYTHON=3.12
# 不讓 uv 另外下載 Python：基底映像沒有 3.12 時建置直接失敗，不會悄悄換成別的 Python
ENV UV_PYTHON_DOWNLOADS=never
# 安裝時先把套件編譯成 .pyc（和原本 pip 安裝的預設行為相同）：Lambda 的檔案系統唯讀，執行時無法再寫入，先編譯可縮短冷啟動
ENV UV_COMPILE_BYTECODE=1
# 虛擬環境的 bin 放在 PATH 最前面，方便在映像裡直接執行 python 與工具；Lambda 入口點另以絕對路徑執行，不依賴 PATH。
# 路徑取自上面的 UV_PROJECT_ENVIRONMENT，改虛擬環境位置時不必再改這一行
ENV PATH="${UV_PROJECT_ENVIRONMENT}/bin:${PATH}"

# 設置工作目錄
WORKDIR ${LAMBDA_TASK_ROOT}

# 依 uv.lock 安裝正式依賴（不含只在開發使用的 ruff）：
# --frozen 只照 uv.lock 安裝、不重新解析版本；--no-install-project 只裝依賴、不把這個專案本身當套件安裝；
# --no-cache 不在映像裡留下下載快取
COPY pyproject.toml uv.lock ./
RUN uv sync --frozen --no-dev --no-install-project --no-cache

# 複製主程式（從 src/ 展開至 LAMBDA_TASK_ROOT）
COPY src/ ${LAMBDA_TASK_ROOT}/

# 設置工作目錄權限
RUN chmod -R 777 /ms-playwright

# Lambda 入口點：以虛擬環境 python 的絕對路徑執行。awslambdaric 只裝在虛擬環境，函式的環境變數若覆寫了 PATH，
# 只寫 python 會改用沒有 awslambdaric 的系統 Python；路徑必須等於 UV_PROJECT_ENVIRONMENT 的 bin/python（tests/test_build_config.py 會檢查）
ENTRYPOINT [ "/opt/venv/bin/python", "-m", "awslambdaric" ]
CMD [ "app.lambda_handler" ]
