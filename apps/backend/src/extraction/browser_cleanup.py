"""擷取用的瀏覽器清理：停止前一次留下的瀏覽器行程、刪除專用暫存目錄與 core dump、量測暫存空間並印出資源紀錄

為什麼要清：
擷取一旦被 Lambda 中止（例如逾時），瀏覽器不會有機會收尾，它的暫存檔與行程都還留著。
Lambda 會把同一個執行環境留給下一次呼叫使用，這些東西會一次一次累積下去，
最後可能把 /tmp 塞滿，或讓下一次擷取的瀏覽器啟動不了。
所以擷取開始前與結束後各清理一次：瀏覽器的暫存檔都集中在一個專用目錄裡，整個刪掉就乾淨了。

順序是先停止行程，再刪檔案：留下的瀏覽器可能還在寫檔，先刪目錄的話，刪除途中又冒出新檔案，會因為「目錄不是空的」而失敗。

為什麼只在 Lambda 裡停止行程、刪別人留下的檔案：
Lambda 的同一個執行環境一次只跑一個呼叫，所以擷取開始時找到的瀏覽器行程與專用目錄，一定是之前的呼叫留下的，可以放心處理。
在開發機或 CI 上不一樣，同時可能有別的擷取在執行，也可能有開發者自己開著的瀏覽器：
那裡一律不停止任何行程，每次擷取用自己的目錄、只刪自己的，也不列出系統暫存目錄的內容（裡面的檔名是別的工作的）。

core dump：
瀏覽器當掉時，Linux 核心會在系統暫存目錄寫出名稱像 core.<程式名稱>.<行程編號> 的檔案（core dump），
測試環境實測過，一個就佔了約 260 MB。這是核心寫的檔案，不是 Playwright 或 Chromium 的暫存檔，
不受 TMPDIR 影響，所以專用目錄的清理刪不到。處理分兩層：
1. 不寫：核心寫 core dump 時以行程的 core 檔案大小上限（RLIMIT_CORE 的 soft limit）為準，上限是 0 就不寫。
   driver 啟動的那段時間把 soft limit 設成 0（見 core_dumps_disabled），driver 與它啟動的瀏覽器都繼承 0。
2. 刪掉已經留下的：在 Lambda 裡，每次清理也刪掉系統暫存目錄第一層、名稱以 core. 開頭的一般檔案（見 remove_core_dumps）。
   這處理部署之前就已經留在執行環境裡的檔案，也處理第 1 層沒有生效的情況。
   只在 Lambda 裡刪，因為 Lambda 的 /tmp 只有這支函式在用，不會誤刪別人的東西；
   開發機與 CI 的系統暫存目錄可能有別的程式留下的同名檔案，所以那裡不刪。

每次清理完都會以 helper.log_event 印出一行 extraction_resources 紀錄（不受 DEBUG_MODE 控制，也會收進擷取 log），
部署後可以用它確認暫存空間有沒有累積。刪除、停止行程或量測失敗，都只記進 log，不影響擷取結果。
"""

import contextlib
import os
import resource
import shutil
import signal
import stat
import tempfile
import time
from collections.abc import Callable, Iterator
from typing import Any

import playwright

import helper

# 專用暫存目錄的名稱：位於系統暫存目錄底下，擷取時瀏覽器與 Playwright driver 的暫存檔都集中放在這裡。
# 在 Lambda 裡就是這個固定名稱，下一次呼叫才清得到；Lambda 以外再接上「-」與隨機文字，每次擷取各用一個
DEDICATED_DIR_NAME = "naver-extraction"

# 刪除專用暫存目錄失敗之後，再刪一次之前等待的秒數：剛被停止的行程可能還在寫最後幾個檔案
_REMOVE_RETRY_DELAY_SECONDS = 0.1

# core dump 檔案的名稱開頭：Linux 核心寫的檔名是 core.<程式名稱>.<行程編號>
CORE_DUMP_PREFIX = "core."

# Linux 的行程資訊目錄，每個行程在底下有一個以行程編號命名的子目錄；放在模組層級，是為了讓測試能換成假的目錄
PROC_ROOT = "/proc"

# 資源紀錄的「最大暫存項目」最多列出幾筆
LARGEST_ENTRY_LIMIT = 5

# 資源紀錄 phase 欄位的值之一：擷取開始前的清理
PHASE_START = "start"

# 資源紀錄 phase 欄位的值之一：擷取結束、瀏覽器關閉之後的清理
PHASE_END = "end"

# 資源紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
RESOURCE_EVENT = "extraction_resources"


def _is_inside_lambda() -> bool:
    """判斷是不是在 Lambda 裡：環境變數 AWS_LAMBDA_FUNCTION_NAME 不是空字串就是

    Returns:
        bool: 在 Lambda 裡為 True；開發機與 CI 為 False
    """
    return bool(os.environ.get("AWS_LAMBDA_FUNCTION_NAME"))


@contextlib.contextmanager
def core_dumps_disabled() -> Iterator[None]:
    """在區塊內把 core 檔案大小的 soft limit（RLIMIT_CORE）設成 0，離開區塊時（含例外）還原成原本的 soft limit

    Linux 核心在行程當掉時，依該行程的 core 檔案大小上限決定要不要寫 core dump，上限是 0 就不寫。
    行程建立時會繼承父行程的上限：Playwright 的 driver 在區塊內啟動，繼承到 0，
    driver 啟動的 Chromium 也是 0，所以瀏覽器當掉時不會寫 core dump。
    離開區塊時還原的只是 Python 行程自己的上限，已經啟動的 driver 仍然帶著 0 在執行。
    降低 soft limit 不需要任何權限；hard limit 全程不變。

    讀取或設定失敗（OSError、ValueError）時，只以 helper.debug_print 記下，當作沒設定，
    照常執行區塊（和沒有這個保護時一樣，會寫 core dump，不會更糟），離開時也不還原。
    還原失敗同樣只記 log，不往外拋。

    Yields:
        None: 區塊內 core 檔案大小的 soft limit 是 0（設定成功時）
    """
    # 設定成功時，離開區塊要還原成的（soft limit, hard limit）；None 代表沒有成功設定，不需要還原
    original_limits = None
    try:
        soft_limit, hard_limit = resource.getrlimit(resource.RLIMIT_CORE)
        resource.setrlimit(resource.RLIMIT_CORE, (0, hard_limit))
        original_limits = (soft_limit, hard_limit)
    except (OSError, ValueError) as e:
        helper.debug_print(f"把 core 檔案大小的上限設成 0 失敗，照常啟動 driver: {e}")
    try:
        yield
    finally:
        if original_limits is not None:
            try:
                resource.setrlimit(resource.RLIMIT_CORE, original_limits)
            except (OSError, ValueError) as e:
                helper.debug_print(f"還原 core 檔案大小的上限失敗: {e}")


def stop_process(pid: int) -> None:
    """強制停止指定編號的行程（SIGKILL）

    獨立成一個函式，是為了讓測試能換成替身，不會真的停止任何行程。
    其他函式一律經由這個模組的全域名稱呼叫它。

    Args:
        pid (int): 要停止的行程編號

    Raises:
        ProcessLookupError: 行程已經不存在
        PermissionError: 沒有權限停止這個行程
    """
    os.kill(pid, signal.SIGKILL)


def dedicated_dir() -> str:
    """回傳在 Lambda 裡使用的專用暫存目錄的路徑：系統暫存目錄底下的 naver-extraction

    系統暫存目錄每次呼叫時才讀取，不在匯入時存下來。Lambda 以外每次擷取各用一個目錄，路徑以 prepare_dedicated_dir 回傳的為準。

    Returns:
        str: 專用暫存目錄的路徑，不保證目錄已經存在
    """
    return os.path.join(tempfile.gettempdir(), DEDICATED_DIR_NAME)


def prepare_dedicated_dir() -> str:
    """建立這次擷取的專用暫存目錄並回傳路徑，要在 Playwright driver 啟動之前呼叫

    driver 啟動時會依 TMPDIR 在裡面建立設定檔目錄，所以目錄必須事先存在。
    在 Lambda 裡是固定的目錄（已經存在就沿用），前一次呼叫沒刪掉的檔案才清得到；
    Lambda 以外每次都建立一個名稱不重複的新目錄，同時執行的擷取才不會互刪。那裡的擷取中途被強制結束時會留下一個目錄，由作業系統清理。

    Returns:
        str: 專用暫存目錄的路徑；呼叫端用完要交給 remove_dedicated_dir 刪除
    """
    if not _is_inside_lambda():
        return tempfile.mkdtemp(prefix=f"{DEDICATED_DIR_NAME}-")
    path = dedicated_dir()
    os.makedirs(path, exist_ok=True)
    return path


def _directory_size(path: str) -> int:
    """算出目錄底下所有檔案的大小加總（位元組）

    只加總檔案本身的大小，不算資料夾本身；不跟隨符號連結。單一檔案讀不到大小時略過。

    Args:
        path (str): 目錄的路徑

    Returns:
        int: 底下所有檔案的大小加總；目錄不存在或讀不到時為 0
    """
    total = 0
    for current_dir, _subdirs, file_names in os.walk(path):
        for file_name in file_names:
            try:
                total += os.lstat(os.path.join(current_dir, file_name)).st_size
            except OSError:
                continue
    return total


def _entry_size(path: str) -> int:
    """算出單一項目的大小（位元組）：檔案是自己的大小，資料夾是底下所有檔案的大小加總

    符號連結只算連結本身的大小，不會跟過去。

    Args:
        path (str): 項目的路徑

    Returns:
        int: 項目的大小

    Raises:
        OSError: 讀不到這個項目的資訊
    """
    status = os.lstat(path)
    if stat.S_ISDIR(status.st_mode):
        return _directory_size(path)
    return status.st_size


def remove_dedicated_dir(path: str) -> int:
    """刪除整個專用暫存目錄，並回報刪掉的大小；第一次刪除失敗時等 0.1 秒再刪一次

    刪除途中有行程還在裡面寫檔時，會因為「目錄不是空的」而失敗；行程停止後很快就寫完，再刪一次通常就成功。

    Args:
        path (str): 要刪除的目錄，由 prepare_dedicated_dir 或 dedicated_dir 回傳

    Returns:
        int: 第一次刪除之前，目錄底下所有檔案的大小加總（位元組）；目錄不存在時為 0

    Raises:
        OSError: 第二次刪除也失敗；由呼叫端接住並記進 log
    """
    if not os.path.lexists(path):
        return 0
    removed_bytes = _directory_size(path)
    try:
        shutil.rmtree(path)
    except OSError:
        time.sleep(_REMOVE_RETRY_DELAY_SECONDS)
        # 等待期間目錄可能已經不在了，那就不必再刪
        if os.path.lexists(path):
            shutil.rmtree(path)
    return removed_bytes


def remove_leftover_dedicated_directory() -> int:
    """刪除前一次呼叫留下的專用暫存目錄，只在 Lambda 裡做；Lambda 以外的目錄是別的擷取正在用的，不刪

    Returns:
        int: 刪掉的檔案大小加總（位元組）；不在 Lambda 裡或目錄不存在時為 0

    Raises:
        OSError: 刪除兩次都失敗；由 clean_up_and_report 接住並記進 log
    """
    if not _is_inside_lambda():
        return 0
    return remove_dedicated_dir(dedicated_dir())


def remove_core_dumps() -> tuple[int, int]:
    """刪除系統暫存目錄第一層、名稱以 core. 開頭的一般檔案（core dump），只在 Lambda 裡做

    只有環境變數 AWS_LAMBDA_FUNCTION_NAME 不是空字串（代表在 Lambda 裡）才動作；
    否則直接回傳兩個 0，連系統暫存目錄都不列出。Lambda 的 /tmp 只有這支函式在用，不會誤刪別人的檔案；
    開發機與 CI 的系統暫存目錄可能有別的程式留下的同名檔案，所以那裡不刪。

    以 lstat 判斷項目種類，只刪一般檔案：資料夾不刪，符號連結也不刪（不跟隨它）。
    單一項目讀不到資訊、剛好已經不存在就略過；刪除失敗記進 log、略過，繼續處理下一個。

    回報的大小是檔案標示的大小（lstat 的 st_size），和專用目錄的算法一致。
    core dump 是稀疏檔案，標示的大小可能遠大於實際佔用的空間（測試環境實測：標示約 1.25 GB，實際佔用約 260 MB），
    所以回報的大小可能大於 tmp_used_bytes 的減少量；實際佔用的空間看 tmp_used_bytes。

    Returns:
        tuple[int, int]: （實際刪掉的檔案大小加總，實際刪掉的檔案數量）；不在 Lambda 裡或沒有可刪的檔案時都是 0

    Raises:
        OSError: 列出系統暫存目錄失敗；由 clean_up_and_report 接住並記進 log
    """
    if not _is_inside_lambda():
        return 0, 0

    tmp_root = tempfile.gettempdir()
    removed_bytes = 0
    removed_count = 0
    for entry_name in os.listdir(tmp_root):
        if not entry_name.startswith(CORE_DUMP_PREFIX):
            continue
        entry_path = os.path.join(tmp_root, entry_name)
        try:
            entry_status = os.lstat(entry_path)
        except OSError:
            continue
        if not stat.S_ISREG(entry_status.st_mode):
            continue
        try:
            os.remove(entry_path)
        except FileNotFoundError:
            continue
        except OSError as e:
            helper.debug_print(f"刪除 core dump 檔案 {entry_name} 失敗: {e}")
            continue
        removed_bytes += entry_status.st_size
        removed_count += 1
    return removed_bytes, removed_count


def _browser_directories() -> list[str]:
    """列出「命令列提到它就代表是擷取留下的瀏覽器行程」的目錄

    有兩個來源：
    - 環境變數 PLAYWRIGHT_BROWSERS_PATH 指定的瀏覽器目錄（正式映像是 /ms-playwright）。
      只在它是絕對路徑、而且去掉結尾斜線後不是根目錄 / 時才採用。
      這是安全上的限制：Playwright 允許把它設成 0 這類特殊值，照字面比對會誤停幾乎所有行程；
      設成 / 的話，每個行程的命令列都會「提到」它，同樣會誤停所有行程。
    - Playwright 套件內附的 driver 目錄（Node.js 的 driver 與它的指令檔都在這裡）。

    Returns:
        list[str]: 目錄路徑清單，結尾都沒有斜線
    """
    directories = []
    configured_path = os.environ.get("PLAYWRIGHT_BROWSERS_PATH", "")
    trimmed_path = configured_path.rstrip("/")
    if os.path.isabs(configured_path) and trimmed_path:
        directories.append(trimmed_path)
    directories.append(os.path.join(os.path.dirname(playwright.__file__), "driver"))
    return directories


def _refers_to_directory(raw_command_line: bytes, directories: list[str]) -> bool:
    """判斷行程的命令列是不是提到其中一個目錄

    先把命令列依 NUL 拆成參數清單（忽略空字串），只要有任何一個參數符合下列其中一種，就算提到：
    - 參數剛好等於目錄
    - 參數以「目錄 + /」開頭（例如 /ms-playwright/chromium-1234/chrome-linux/headless_shell）
    - 參數含有「= + 目錄 + /」（例如 --browser-subprocess-path=/ms-playwright/...）

    刻意不對整串命令列做子字串比對：那樣 /opt/ms-playwright/x 這類只是「結尾剛好相同」的路徑
    也會被誤判成瀏覽器目錄，造成誤停無關的行程。

    Args:
        raw_command_line (bytes): 讀到的 /proc/<pid>/cmdline 內容，參數之間以 NUL 分隔
        directories (list[str]): 要比對的目錄，結尾沒有斜線

    Returns:
        bool: 提到任何一個目錄時為 True
    """
    arguments = [argument for argument in raw_command_line.decode("utf-8", errors="replace").split("\0") if argument]
    return any(
        argument == directory or argument.startswith(f"{directory}/") or f"={directory}/" in argument
        for argument in arguments
        for directory in directories
    )


def _always_continue() -> bool:
    """stop_leftover_browsers 沒有指定條件時使用：一律繼續停止下一個行程

    Returns:
        bool: 一律為 True
    """
    return True


def stop_leftover_browsers(should_continue: Callable[[], bool] = _always_continue) -> int:
    """停止前一次擷取留下的瀏覽器行程，只在 Lambda 裡做

    只有環境變數 AWS_LAMBDA_FUNCTION_NAME 不是空的（代表在 Lambda 裡）才動作；
    否則直接回傳 0，連 /proc 都不讀。
    動作時掃描 /proc 底下每個行程的命令列，命令列提到瀏覽器目錄（見 _browser_directories）的就停止，
    自己這個行程不會被停止。讀不到命令列的行程（例如剛好結束）略過。
    停止時行程剛好已經結束就略過、不計數；其他錯誤記進 log、不計數，繼續處理下一個。

    Args:
        should_continue (Callable[[], bool]): 停止每一個行程之前，以及把失敗記進 log 之前都先問一次，回傳 False 就不再做任何事。
            擷取的逾時處理用它：主執行緒等不下去、已經返回之後，這時看到的可能是下一次呼叫的瀏覽器，不能再停止

    Returns:
        int: 實際停止的行程數量；不在 Lambda 裡時為 0

    Raises:
        OSError: 列出 /proc 失敗；由 clean_up_and_report 接住並記進 log
    """
    if not _is_inside_lambda():
        return 0

    directories = _browser_directories()
    own_pid = os.getpid()
    stopped_count = 0
    for entry_name in os.listdir(PROC_ROOT):
        if not (entry_name.isascii() and entry_name.isdigit()) or int(entry_name) == own_pid:
            continue
        try:
            with open(os.path.join(PROC_ROOT, entry_name, "cmdline"), "rb") as command_line_file:
                raw_command_line = command_line_file.read()
        except OSError:
            continue
        if not _refers_to_directory(raw_command_line, directories):
            continue

        if not should_continue():
            break
        pid = int(entry_name)
        try:
            stop_process(pid)
        except ProcessLookupError:
            continue
        except Exception as e:
            if not should_continue():
                break
            helper.debug_print(f"停止瀏覽器行程 {pid} 失敗: {e}")
            continue
        stopped_count += 1
    return stopped_count


def measure_disk_usage() -> tuple[int, int]:
    """量測系統暫存目錄所在檔案系統的已用與剩餘空間

    Returns:
        tuple[int, int]: （已用位元組數, 剩餘位元組數）

    Raises:
        OSError: 量測失敗；由 clean_up_and_report 接住並記進 log
    """
    usage = shutil.disk_usage(tempfile.gettempdir())
    return int(usage.used), int(usage.free)


def largest_tmp_entries() -> list[dict[str, Any]]:
    """找出系統暫存目錄底下第一層最大的幾個項目，只在 Lambda 裡做

    不在 Lambda 裡時回傳空清單，不讀取系統暫存目錄：那裡是共用的，掃描很慢，而且會把別的工作的檔名寫進任務的 log。
    檔案算自己的大小，資料夾算底下所有檔案的大小加總。依大小由大到小排列，
    大小相同時依名稱排序，結果才穩定。單一項目讀不到大小就略過。

    Returns:
        list[dict[str, Any]]: 最多 LARGEST_ENTRY_LIMIT 筆，每筆是 {"name": 項目名稱, "bytes": 大小}；不在 Lambda 裡時是空清單

    Raises:
        OSError: 列出系統暫存目錄失敗；由 clean_up_and_report 接住並記進 log
    """
    if not _is_inside_lambda():
        return []
    tmp_root = tempfile.gettempdir()
    entries = []
    for entry_name in os.listdir(tmp_root):
        try:
            entry_bytes = _entry_size(os.path.join(tmp_root, entry_name))
        except OSError:
            continue
        entries.append({"name": entry_name, "bytes": entry_bytes})
    entries.sort(key=lambda entry: (-entry["bytes"], entry["name"]))
    return entries[:LARGEST_ENTRY_LIMIT]


def _attempt(step_name: str, phase: str, action: Callable[[], Any]) -> Any:
    """執行清理或量測的一個步驟；失敗時只記進 log 並回傳 None，不往外拋

    Args:
        step_name (str): 步驟的名稱，只用在 log 訊息
        phase (str): 目前是哪一次清理（PHASE_START 或 PHASE_END），只用在 log 訊息
        action (Callable[[], Any]): 要執行的步驟，不帶參數

    Returns:
        Any: 步驟的回傳值；失敗時為 None
    """
    try:
        return action()
    except Exception as e:
        helper.debug_print(f"資源清理（{phase}）的「{step_name}」失敗，這個欄位記為 null: {e}")
        return None


def clean_up_and_report(job_id: str, phase: str) -> dict[str, Any]:
    """清理一次，並以 helper.log_event 印出一行 extraction_resources 紀錄

    依序做五件事：停止留下的瀏覽器行程、刪除前一次留下的專用暫存目錄、刪除系統暫存目錄的 core dump 檔案、
    量測系統暫存目錄的已用與剩餘空間、找出最大的暫存項目；除了量測空間，都只在 Lambda 裡做。
    先停止行程，還在寫檔的行程才不會讓刪除失敗，也不會在刪除之後又寫出檔案；後兩項最後量，反映的是清理之後的狀態。
    每一步各自攔截例外：失敗就記進 log、該欄位填 None（印出來是 null），再繼續下一步，不會往外拋。
    removed_bytes 是兩個刪除步驟的大小加總；其中一步失敗時，另一步的大小仍照常計入，兩步都失敗才是 None。

    Args:
        job_id (str): 任務 ID，寫進紀錄
        phase (str): PHASE_START（擷取開始前）或 PHASE_END（瀏覽器關閉後）

    Returns:
        dict[str, Any]: 印出的紀錄內容，剛好 9 個欄位：event、phase、job_id、removed_bytes、removed_core_dumps、
            stopped_processes、tmp_used_bytes、tmp_free_bytes、largest_tmp_entries
    """
    stopped_processes = _attempt("停止留下的瀏覽器行程", phase, stop_leftover_browsers)
    removed_dir_bytes = _attempt("刪除專用暫存目錄", phase, remove_leftover_dedicated_directory)
    removed_cores = _attempt("刪除 core dump 檔案", phase, remove_core_dumps)
    removed_core_bytes, removed_core_count = removed_cores if removed_cores is not None else (None, None)
    # 兩步各自刪掉的大小；失敗（None）的那一步不計入，兩步都失敗才讓 removed_bytes 是 None
    measured_removed_sizes = [size for size in (removed_dir_bytes, removed_core_bytes) if size is not None]
    removed_bytes = sum(measured_removed_sizes) if measured_removed_sizes else None
    disk_usage = _attempt("量測暫存空間", phase, measure_disk_usage)
    used_bytes, free_bytes = disk_usage if disk_usage is not None else (None, None)
    largest_entries = _attempt("找出最大的暫存項目", phase, largest_tmp_entries)

    record = {
        "event": RESOURCE_EVENT,
        "phase": phase,
        "job_id": job_id,
        "removed_bytes": removed_bytes,
        "removed_core_dumps": removed_core_count,
        "stopped_processes": stopped_processes,
        "tmp_used_bytes": used_bytes,
        "tmp_free_bytes": free_bytes,
        "largest_tmp_entries": largest_entries,
    }
    helper.log_event(record)
    return record
