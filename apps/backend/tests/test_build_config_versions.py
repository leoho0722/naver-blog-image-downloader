"""看守 Python 與 uv 的版本，以及專案本身的版號：pyproject.toml、.python-version 與 uv.lock 寫的版本必須互相對得上。

這幾個檔案各自寫著同一件事的版本。只改其中一處、忘了改另一處時，本機、CI 與映像的環境就會不一致，
而且不會立刻出錯，要等到部署後才發現。例如：
- Python：.python-version 決定本機與 CI 用的 Python 次版本；
  pyproject.toml 的 requires-python 下限與 ruff 的 target-version 也必須和它一致。Dockerfile 的 UV_PYTHON 也要一致，由 test_build_config_dockerfile.py 檢查。
- uv 與依賴：pyproject.toml 的 [tool.uv] required-version 與 dependencies 裡的 playwright 都必須用 == 固定成完整的三段版本號；
  CI 依 required-version 安裝 uv，它和 Dockerfile 的 uv 映像是否一致由 test_build_config_dockerfile.py 檢查。
- 專案版號：uv.lock 除了記錄各依賴套件的版本，也記錄專案本身的版號，必須和 pyproject.toml 的 project.version 相同；
  只改 pyproject.toml 的版號而沒有重新鎖定時，CI 的 uv sync --locked 會失敗，但它的訊息不直覺，所以在本機測試就先擋下來並說清楚怎麼修。

路徑與讀檔函式等共用內容放在 build_config_support.py。
找不到、格式不對或有重複時一律以 ValueError 大聲失敗，不會因為「找不到」而默默通過。
"""

import re
import unittest

from build_config_support import (
    PLAYWRIGHT_PIN_REASON,
    _find_requirement,
    _pinned_version,
    _python_version_file_value,
    _read_pyproject,
    _read_python_version,
    _read_uv_lock,
    _toml_value,
    _uv_required_version,
)

# UV_LOCK_VERSION_REASON 說明 uv.lock 記錄的專案版號為什麼必須和 pyproject.toml 相同，以及怎麼修，會附在錯誤訊息後面。
UV_LOCK_VERSION_REASON = (
    "uv.lock 除了記錄各依賴套件的版本，也記錄專案本身的版號；只改 pyproject.toml 的版號而沒有重新鎖定，兩邊就會對不上，"
    "CI 的 uv sync --locked 會失敗，而它的訊息（lockfile needs to be updated）很難看出是版號造成的。"
    "改後端版號請在 apps/backend 執行 uv version --bump patch（或 minor、major），它會一併更新 uv.lock；"
    "如果是手動改了 pyproject.toml 的版號，請接著在 apps/backend 執行 uv lock。"
)

# _REQUIRES_PYTHON_FLOOR 比對剛好是 >=X.Y 形式的 requires-python，並取出下限 X.Y。
_REQUIRES_PYTHON_FLOOR = re.compile(r"\s*>=\s*(\d+\.\d+)\s*")

# _RUFF_TARGET 比對 ruff 的 target-version（例如 py312），第一個群組是主版號、第二個群組是次版號。
_RUFF_TARGET = re.compile(r"py(\d)(\d{1,2})")

# _PACKAGE_NAME_SEPARATORS 比對 Python 套件名稱裡連續出現的分隔字元（-、_、.），正規化名稱時要把它們換成單一個 -（PEP 503）。
_PACKAGE_NAME_SEPARATORS = re.compile(r"[-_.]+")


def _requires_python_floor(requires_python):
    """從 requires-python 取出 Python 版本下限 X.Y；必須剛好是 >=X.Y 形式，否則丟出 ValueError。"""
    match = _REQUIRES_PYTHON_FLOOR.fullmatch(requires_python)
    if match is None:
        raise ValueError(
            f"pyproject.toml 的 requires-python「{requires_python}」格式不對，必須剛好是 >=X.Y（例如 >=3.12）。"
        )
    return match.group(1)


def _ruff_target_to_python(target):
    """把 ruff 的 target-version（例如 py312）換算成 Python 版本（例如 3.12）；格式不對時丟出 ValueError。"""
    match = _RUFF_TARGET.fullmatch(target)
    if match is None:
        raise ValueError(f"ruff 的 target-version「{target}」格式不對，必須是 pyXY 形式（例如 py312）。")
    return f"{match.group(1)}.{match.group(2)}"


def _normalize_package_name(name):
    """把 Python 套件名稱換成正規化的寫法（PEP 503）：全部小寫，連續的 -、_、. 都視同一個 -。

    例如 Naver_Blog.Image 與 naver-blog-image 指的是同一個套件，比對套件名稱前都要先經過這個換算。
    """
    return _PACKAGE_NAME_SEPARATORS.sub("-", name).lower()


def _uv_lock_project_version(lock, project_name):
    """從 uv.lock 解析後的內容取出專案本身的版號；找不到、找到不只一筆或格式不對時丟出 ValueError。

    uv.lock 的 [[package]] 清單裡，專案自己也有一筆：name 是 pyproject.toml 的 project.name，version 是專案版號，
    source 是 { virtual = "." }。這裡只用名稱找（不看 source，因為專案有打包設定時 source 會寫成別的形式）；
    名稱依 Python 套件名稱的正規化規則比對，大小寫與 -、_、. 的差異不影響，其他套件就算版號剛好相同也不會被誤認。
    """
    packages = lock.get("package") if isinstance(lock, dict) else None
    if not isinstance(packages, list):
        raise ValueError(
            "uv.lock 找不到 [[package]] 清單，檔案可能已損壞或格式不對。請在 apps/backend 執行 uv lock 重新產生。"
        )
    wanted = _normalize_package_name(project_name)
    found = [
        package
        for package in packages
        if isinstance(package, dict)
        and isinstance(package.get("name"), str)
        and _normalize_package_name(package["name"]) == wanted
    ]
    if len(found) != 1:
        raise ValueError(
            f"uv.lock 必須剛好有一筆名稱為 {project_name} 的專案 [[package]]，但實際找到 {len(found)} 筆。"
            "uv.lock 可能過期或格式不對，請在 apps/backend 執行 uv lock 重新產生。"
        )
    version = found[0].get("version")
    if not isinstance(version, str):
        raise ValueError(
            f"uv.lock 裡專案 {project_name} 那一筆沒有字串形式的 version（實際是 {version!r}）。"
            "uv.lock 可能過期或格式不對，請在 apps/backend 執行 uv lock 重新產生。"
        )
    return version


class VersionConsistencyTest(unittest.TestCase):
    """讀取真正的 pyproject.toml、.python-version 與 uv.lock，確認 Python 版本與專案版號各處寫的一致。"""

    def test_python_version_matches_requires_python(self):
        """.python-version 的版本必須等於 pyproject.toml 的 requires-python 下限。"""
        python_version = _read_python_version()
        floor = _requires_python_floor(_toml_value(_read_pyproject(), "project", "requires-python"))
        self.assertEqual(
            python_version,
            floor,
            f".python-version 是 {python_version}，但 pyproject.toml 的 requires-python 下限是 {floor}。"
            "兩邊必須相同：請改 .python-version，或改 pyproject.toml 的 requires-python。",
        )

    def test_python_version_matches_ruff_target(self):
        """.python-version 的版本必須等於 ruff 的 target-version 換算出來的 Python 版本。"""
        python_version = _read_python_version()
        target = _toml_value(_read_pyproject(), "tool", "ruff", "target-version")
        ruff_python = _ruff_target_to_python(target)
        self.assertEqual(
            python_version,
            ruff_python,
            f".python-version 是 {python_version}，但 pyproject.toml 的 ruff target-version「{target}」代表 {ruff_python}。"
            "兩邊必須相同：請改 .python-version，或改 pyproject.toml 的 [tool.ruff] target-version。",
        )

    def test_uv_lock_project_version_matches_pyproject_version(self):
        """uv.lock 記錄的專案版號必須等於 pyproject.toml 的 project.version，否則 CI 的 uv sync --locked 會失敗。"""
        pyproject = _read_pyproject()
        project_version = _toml_value(pyproject, "project", "version")
        lock_version = _uv_lock_project_version(_read_uv_lock(), _toml_value(pyproject, "project", "name"))
        self.assertEqual(
            lock_version,
            project_version,
            f"uv.lock 記錄的專案版號是 {lock_version}，但 pyproject.toml 的 project.version 是 {project_version}。"
            f"兩邊必須相同。{UV_LOCK_VERSION_REASON}",
        )


class VersionParsingTest(unittest.TestCase):
    """直接餵「版本不一致或格式不對」的內容給解析函式，確認不一致會被比對出來、格式不對會大聲失敗。"""

    def test_uv_required_version_must_be_exact(self):
        """required-version 不是 ==X.Y.Z 這種固定版本（例如 >=、省略版本）時，要丟出 ValueError。"""
        for required_version in (">=0.13.10", "~=0.13", "==0.13", ""):
            with self.subTest(required_version=required_version), self.assertRaises(ValueError):
                _uv_required_version(required_version)

    def test_pinned_version_reads_exact_version(self):
        """playwright==X.Y.Z 這種固定版本能取出版本。"""
        self.assertEqual(_pinned_version("playwright==1.65.3", "playwright"), "1.65.3")
        self.assertEqual(_pinned_version(" playwright == 1.65.3 ", "playwright"), "1.65.3")

    def test_pinned_version_rejects_unpinned_requirement(self):
        """寫 >=、~=、省略版本、版本不完整，或名稱不是指定的套件時，都判定為沒有固定版本並丟出 ValueError。"""
        for requirement in (
            "playwright>=1.65.3",
            "playwright~=1.65.3",
            "playwright",
            "playwright==1.65",
            "playwright==1.65.*",
            "pytest-playwright==1.65.3",
        ):
            with self.subTest(requirement=requirement), self.assertRaises(ValueError):
                _pinned_version(requirement, "playwright")

    def test_pinned_version_error_explains_reason(self):
        """沒有固定版本的錯誤訊息，要附上呼叫端給的原因，說明為什麼必須固定。"""
        with self.assertRaises(ValueError) as context:
            _pinned_version("playwright>=1.65.3", "playwright", reason=PLAYWRIGHT_PIN_REASON)
        self.assertIn("瀏覽器版本是跟著 Dockerfile 的 Playwright 基底映像走的", str(context.exception))

    def test_find_requirement_requires_exactly_one_match(self):
        """依賴清單裡沒有或有多個同名套件時要丟出 ValueError，名字相近的其他套件不能被誤認。"""
        self.assertEqual(
            _find_requirement(["boto3", "playwright==1.65.3", "playwright-stealth==2.0.0"], "playwright"),
            "playwright==1.65.3",
        )
        with self.assertRaises(ValueError):
            _find_requirement(["boto3", "httpx"], "playwright")
        with self.assertRaises(ValueError):
            _find_requirement(["playwright-stealth==2.0.0"], "playwright")
        with self.assertRaises(ValueError):
            _find_requirement(["playwright==1.65.3", "playwright>=1.60"], "playwright")

    def test_python_version_file_value_requires_major_minor(self):
        """.python-version 去掉前後空白後必須是 X.Y；空的、含修訂號或寫成其他格式時要丟出 ValueError。"""
        self.assertEqual(_python_version_file_value("3.12\n"), "3.12")
        for text in ("", "\n", "3.12.1\n", "3\n", "cpython-3.12\n", "3.12\n3.13\n"):
            with self.subTest(text=text), self.assertRaises(ValueError):
                _python_version_file_value(text)

    def test_requires_python_floor_requires_lower_bound_only(self):
        """requires-python 必須剛好是 >=X.Y；有上限、用 == 或其他寫法時都要丟出 ValueError。"""
        self.assertEqual(_requires_python_floor(">=3.12"), "3.12")
        for requires_python in (">=3.12,<3.14", "==3.12", ">3.12", ">=3.12.1", "3.12", ""):
            with self.subTest(requires_python=requires_python), self.assertRaises(ValueError):
                _requires_python_floor(requires_python)

    def test_ruff_target_to_python_converts_target(self):
        """ruff 的 target-version 能換算成 Python 版本；格式不對時要丟出 ValueError。"""
        self.assertEqual(_ruff_target_to_python("py312"), "3.12")
        self.assertEqual(_ruff_target_to_python("py39"), "3.9")
        self.assertNotEqual(_ruff_target_to_python("py313"), _python_version_file_value("3.12\n"))
        for target in ("3.12", "py3", "py", "py3.12", "py3123"):
            with self.subTest(target=target), self.assertRaises(ValueError):
                _ruff_target_to_python(target)

    def test_toml_value_requires_existing_setting(self):
        """pyproject.toml 缺少要檢查的設定時要丟出 ValueError，不能當成沒事。"""
        data = {"tool": {"uv": {"required-version": "==0.13.10"}}}
        self.assertEqual(_toml_value(data, "tool", "uv", "required-version"), "==0.13.10")
        with self.assertRaises(ValueError):
            _toml_value(data, "tool", "ruff", "target-version")
        with self.assertRaises(ValueError):
            _toml_value(data, "project", "requires-python")

    def _lock_of(self, *packages):
        """把一組組 (名稱, 版號) 包成 uv.lock 解析後的字典（只保留 [[package]] 清單，其他欄位不影響這裡的測試）。"""
        return {"version": 1, "package": [{"name": name, "version": version} for name, version in packages]}

    def test_normalize_package_name_follows_pep_503(self):
        """套件名稱正規化：全部小寫，連續的 -、_、. 都換成單一個 -；已經正規化的名稱不變。"""
        self.assertEqual(_normalize_package_name("Naver_Blog.Image--Downloader"), "naver-blog-image-downloader")
        self.assertEqual(_normalize_package_name("a-_.b"), "a-b")
        self.assertEqual(_normalize_package_name("ABC"), "abc")
        self.assertEqual(_normalize_package_name("already-normal"), "already-normal")

    def test_uv_lock_project_version_reads_project_entry(self):
        """uv.lock 裡專案那一筆（source 為 virtual）的版號能取出來，同一份清單裡的其他套件不影響結果。"""
        lock = {
            "version": 1,
            "package": [
                {"name": "anyio", "version": "4.16.0", "source": {"registry": "https://pypi.org/simple"}},
                {
                    "name": "naver-blog-image-downloader-lambda",
                    "version": "2.0.1",
                    "source": {"virtual": "."},
                    "dependencies": [{"name": "anyio"}],
                },
                {"name": "zipp", "version": "3.0.0", "source": {"registry": "https://pypi.org/simple"}},
            ],
        }
        self.assertEqual(_uv_lock_project_version(lock, "naver-blog-image-downloader-lambda"), "2.0.1")

    def test_uv_lock_project_version_matches_name_after_normalization(self):
        """專案名稱的大小寫或 -、_、. 寫法和 uv.lock 不同時，仍要找得到同一個專案。"""
        lock = self._lock_of(("naver-blog-image-downloader-lambda", "2.0.1"))
        for project_name in ("Naver_Blog.Image_Downloader.Lambda", "NAVER-BLOG-IMAGE-DOWNLOADER-LAMBDA"):
            with self.subTest(project_name=project_name):
                self.assertEqual(_uv_lock_project_version(lock, project_name), "2.0.1")
        self.assertEqual(_uv_lock_project_version(self._lock_of(("My_Project", "1.0.0")), "my-project"), "1.0.0")

    def test_uv_lock_project_version_differs_from_project_version(self):
        """uv.lock 記錄的版號和 pyproject.toml 的 project.version 不同時，兩邊取出的版號不相等，比對會失敗。"""
        lock_version = _uv_lock_project_version(self._lock_of(("demo", "2.0.1")), "demo")
        self.assertEqual(lock_version, "2.0.1")
        self.assertNotEqual(lock_version, "2.0.2")

    def test_uv_lock_project_version_requires_exactly_one_entry(self):
        """uv.lock 裡找不到專案、名稱只有開頭相同，或重複出現（含正規化後同名）時，都要丟出 ValueError，並說明 uv.lock 的問題。"""
        for lock, project_name in (
            (self._lock_of(), "demo"),
            (self._lock_of(("anyio", "4.16.0")), "demo"),
            (self._lock_of(("demo-extra", "1.0.0"), ("pre-demo", "1.0.0"), ("dem", "1.0.0")), "demo"),
            (self._lock_of(("demo", "1.0.0"), ("demo", "1.0.0")), "demo"),
            (self._lock_of(("demo", "1.0.0"), ("Demo", "1.0.1")), "demo"),
            (self._lock_of(("my_demo", "1.0.0"), ("my.demo", "1.0.0")), "my-demo"),
        ):
            with self.subTest(lock=lock, project_name=project_name):
                with self.assertRaises(ValueError) as context:
                    _uv_lock_project_version(lock, project_name)
                self.assertIn("uv.lock", str(context.exception))

    def test_uv_lock_project_version_requires_package_list(self):
        """uv.lock 沒有 [[package]] 清單、清單格式不對，或整份內容不是字典時，都要丟出 ValueError。"""
        for lock in ({}, {"version": 1}, {"package": "demo"}, {"package": {"name": "demo"}}, None, []):
            with self.subTest(lock=lock):
                with self.assertRaises(ValueError) as context:
                    _uv_lock_project_version(lock, "demo")
                self.assertIn("uv.lock", str(context.exception))

    def test_uv_lock_project_version_requires_string_version(self):
        """專案那一筆沒有 version（例如版號是動態的）或 version 不是字串時，要丟出 ValueError，不能當成沒事。"""
        for package in ({"name": "demo"}, {"name": "demo", "version": 2}, {"name": "demo", "version": None}):
            with self.subTest(package=package):
                with self.assertRaises(ValueError) as context:
                    _uv_lock_project_version({"package": [package]}, "demo")
                self.assertIn("uv.lock", str(context.exception))

    def test_uv_lock_project_version_ignores_other_packages_with_same_version(self):
        """其他套件剛好和專案同版號時不會被誤認：專案版號不同時要取到專案自己的，專案不在清單裡時要丟出 ValueError。"""
        lock = self._lock_of(("anyio", "2.0.1"), ("demo", "2.0.2"), ("zipp", "2.0.1"))
        self.assertEqual(_uv_lock_project_version(lock, "demo"), "2.0.2")
        with self.assertRaises(ValueError):
            _uv_lock_project_version(self._lock_of(("anyio", "2.0.1"), ("zipp", "2.0.1")), "demo")

    def test_uv_lock_version_reason_explains_how_to_fix(self):
        """uv.lock 版號不一致的說明要寫出怎麼修：用 uv version --bump 改版號，手動改了就執行 uv lock，也提到 CI 的 uv sync --locked。"""
        self.assertIn("uv version --bump patch", UV_LOCK_VERSION_REASON)
        self.assertIn("minor、major", UV_LOCK_VERSION_REASON)
        self.assertIn("uv lock", UV_LOCK_VERSION_REASON)
        self.assertIn("uv sync --locked", UV_LOCK_VERSION_REASON)


if __name__ == "__main__":
    unittest.main()
