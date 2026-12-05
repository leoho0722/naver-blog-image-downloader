"""確認 apps/backend/.dockerignore 只讓建置映像需要的檔案進入 Docker 的 build context。

本機的 .env 可能還留著舊的 AWS 金鑰；.dockerignore 以「先排除全部、再列出需要的檔案」的白名單寫法，
確保它不會被送進 build context，也就不可能被打包進推送到 ECR 的映像。
"""

import pathlib
import unittest

# DOCKERIGNORE 是要檢查的 .dockerignore 檔案路徑（與 Dockerfile 同一個資料夾）。
DOCKERIGNORE = pathlib.Path(__file__).resolve().parent.parent / ".dockerignore"

# ALLOWED_ENTRIES 是唯一可以重新放行（以 ! 開頭）的項目：Dockerfile 只複製 pyproject.toml、uv.lock 與 src/。
ALLOWED_ENTRIES = {"!Dockerfile", "!pyproject.toml", "!uv.lock", "!src/"}


def _patterns():
    """讀出 .dockerignore 中實際生效的規則（略過空行與註解）。"""
    lines = DOCKERIGNORE.read_text(encoding="utf-8").splitlines()
    return [line.strip() for line in lines if line.strip() and not line.strip().startswith("#")]


class DockerignoreTest(unittest.TestCase):
    """檢查 .dockerignore 維持白名單寫法，不會放行 .env 或其他多餘的檔案。"""

    def test_excludes_everything_first(self):
        """第一條規則必須是排除全部的 *，之後的放行規則才是白名單。"""
        self.assertEqual(_patterns()[0], "*")

    def test_only_allows_build_inputs(self):
        """以 ! 放行的項目只能是 Dockerfile、pyproject.toml、uv.lock 與 src/。"""
        allowed = {pattern for pattern in _patterns() if pattern.startswith("!")}
        self.assertEqual(allowed, ALLOWED_ENTRIES)

    def test_never_allows_env_files(self):
        """任何規則都不能重新放行 .env 類檔案。"""
        for pattern in _patterns():
            if pattern.startswith("!"):
                self.assertNotIn(".env", pattern)


if __name__ == "__main__":
    unittest.main()
