# 基底映像以「標籤@摘要」固定：標籤（例如 v1.65.3-noble）可以被映像發布者重新指向別的內容，同一個標籤今天和明天建出來的映像可能不一樣；
# 摘要（digest，@sha256: 加上 64 碼小寫十六進位）鎖定的是映像的確切內容，正式映像才能重現。標籤只是讓人看得懂版本，實際拉到的內容以摘要為準。
# 升級時版號與摘要要一起改：標籤的版號必須等於 pyproject.toml 的 playwright==X.Y.Z，摘要則要換成新標籤對應的摘要；
# tests/test_build_config_dockerfile.py 會檢查版號是否一致，也會檢查這裡有帶摘要。
# 查摘要：執行 docker buildx imagetools inspect mcr.microsoft.com/playwright/python:<新標籤>，取輸出最上方（Manifests 清單之前）的 Digest 那一行；
# 要用「多架構 index」的摘要（就是最上方那一個），不要用 Manifests 清單裡各個單一架構的摘要，否則只有那個架構的機器拉得到映像。
# 目前的摘要是 2026-12-05 以上述指令查到的，內容和 v1.65.3-noble 標籤相同。
FROM mcr.microsoft.com/playwright/python:v1.65.3-noble@sha256:480ed4660a817474a498c4d4f8cd58871a6d4354e57aa048d8ed53c3f2cc17f6

# 從固定版本的 uv 映像只複製 uv 執行檔，用來依 uv.lock 安裝依賴。
# 版本必須等於 pyproject.toml 的 [tool.uv] required-version（tests/test_build_config_dockerfile.py 會檢查）。
# 和基底映像一樣以「標籤@摘要」固定：標籤可以被重新指向別的內容，摘要鎖定確切內容，映像才能重現；
# 升級時版號與摘要要一起改，測試也會檢查這裡有帶摘要。
# 查摘要：執行 docker buildx imagetools inspect ghcr.io/astral-sh/uv:<新版號>，取輸出最上方的 Digest（多架構 index 的摘要，不是 Manifests 清單裡單一架構的）。
# 目前的摘要是 2026-12-05 以上述指令查到的，內容和 0.13.10 標籤相同。
COPY --from=ghcr.io/astral-sh/uv:0.13.10@sha256:a3ea1357342c1a4bf9a0c53a3deb1b55379aefa037338d8113d5771efa01774f /uv /bin/uv

# 設置環境變數
ENV PYTHONUNBUFFERED=1
ENV PLAYWRIGHT_BROWSERS_PATH=/ms-playwright
ENV LAMBDA_TASK_ROOT=/var/task
# 虛擬環境的固定位置，和 /var/task 的程式碼分開
ENV UV_PROJECT_ENVIRONMENT=/opt/venv
# 以基底映像的系統 Python 3.12 建立虛擬環境；必須等於 .python-version（tests/test_build_config_dockerfile.py 會檢查）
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

# 預先把應用程式碼編譯成 .pyc：上面的 UV_COMPILE_BYTECODE 只會編譯虛擬環境裡的套件，從 src/ 複製進來的程式碼還沒有 .pyc。
# Lambda 的檔案系統唯讀，沒有預先編譯好的 .pyc，每次冷啟動都得在記憶體裡把程式碼重新編譯一遍（編譯結果也存不下來），所以要在建置時先編譯好。
# 必須放在 COPY src/ 之後（先有程式碼才能編譯），並用虛擬環境的 python 而不是系統 python，編譯出來的 .pyc 才和執行時用的 Python 一致；
# 路徑取自 UV_PROJECT_ENVIRONMENT，和 PATH 那一行同一個來源。-q 是安靜模式，只在出錯時才印訊息，程式碼有語法錯誤會讓建置直接失敗。
# --invalidation-mode unchecked-hash：讓 .pyc 記錄原始檔的內容雜湊，載入時不再比對檔案修改時間。
# 預設的比對修改時間做法，一旦映像被重新打包、檔案時間被改寫（例如為了可重現建置統一時間戳記），.pyc 就會被當成過期，冷啟動又得重新編譯；
# 映像建好之後程式碼不會再變動（Lambda 的檔案系統唯讀），所以不再檢查是安全的。
# tests/test_build_config_dockerfile.py 會檢查這一步存在、排在 COPY src/ 之後、使用虛擬環境的 python，且編譯的是 LAMBDA_TASK_ROOT。
RUN ${UV_PROJECT_ENVIRONMENT}/bin/python -m compileall -q \
    --invalidation-mode unchecked-hash \
    ${LAMBDA_TASK_ROOT}

# 設置工作目錄權限
RUN chmod -R 777 /ms-playwright

# Lambda 入口點：以虛擬環境 python 的絕對路徑執行。awslambdaric 只裝在虛擬環境，函式的環境變數若覆寫了 PATH，
# 只寫 python 會改用沒有 awslambdaric 的系統 Python；路徑必須等於 UV_PROJECT_ENVIRONMENT 的 bin/python（tests/test_build_config_dockerfile.py 會檢查）
ENTRYPOINT [ "/opt/venv/bin/python", "-m", "awslambdaric" ]
CMD [ "app.lambda_handler" ]
