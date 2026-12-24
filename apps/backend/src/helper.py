"""工具函式：debug 輸出、log 收集、時間計算"""

import json
import os
import time

# 收集紀錄的清單（log list）：debug_print、log_entry、log_event 都會把紀錄加進這裡。
# 每次 Lambda 呼叫開始時，由入口（app.lambda_handler、job_service_app.lambda_handler、packager_app.lambda_handler）清空；
# 背景 worker 開始時也會清空，所以清單只會有目前這一次呼叫的紀錄。
# 新增 Lambda 入口時，也要在入口的開頭呼叫 clear_logs() 清空。
_logs: list[dict] = []


def is_debug_mode() -> bool:
    """判斷是否為 Debug 模式

    Returns:
        bool: 是否為 Debug 模式
    """

    return bool(os.environ.get("DEBUG_MODE"))


def debug_print(message: str):
    """輸出 debug 訊息並收集到 log list（不受 DEBUG_MODE 控制）

    Args:
        message (str): 要輸出的訊息
    """

    _logs.append({"timestamp": time.time(), "message": message})
    if is_debug_mode():
        print(f"[DEBUG] {message}")


def log_entry(data: dict):
    """記錄結構化 log entry（非純文字訊息），附加 timestamp 後直接存入 log list

    Args:
        data (dict): 結構化資料（如 response statusCode + body）
    """
    entry = {"timestamp": time.time(), **data}
    _logs.append(entry)
    if is_debug_mode():
        print(f"[DEBUG] {entry}")


def log_event(entry: dict) -> None:
    """記錄一筆要能用欄位篩選的事件：一律印出一行 JSON，並收進 log list

    和 debug_print、log_entry 不同，這裡不受 DEBUG_MODE 控制，每次都會印出，
    而且印出的是純 JSON（沒有 [DEBUG] 前綴），CloudWatch Logs Insights 才能依欄位篩選。
    收進 log list 的內容多一個 timestamp，打包結束時會跟著寫進打包 log。

    印出前會把 UTF-8 無法編碼的字元（落單的代理字元，例如 \\ud800）換成 JSON 的 \\uXXXX 跳脫文字。
    標準輸出是 UTF-8 編碼，遇到這種字元時 print 會拋出 UnicodeEncodeError；印紀錄不應該因為內容出錯，
    否則呼叫它的程式（例如 workers.dispatch 忽略事件時）也會跟著失敗。跳脫後整行仍是合法 JSON，
    json.loads 解回的內容與傳入的 entry 相同；中文、韓文等其他字元照舊原樣印出。
    唯一的例外是值裡有「高位代理字元緊接著低位代理字元」這樣的兩個字元（例如 \\ud83d 接 \\ude00）：
    JSON 把連在一起的這一對跳脫讀成一個字元，所以解回的是合成後的那一個字元（😀），不是原本的兩個。
    收進 log list 的仍是原本的值，不是跳脫後的文字。

    Args:
        entry (dict): 事件內容，值必須能轉成 JSON（例如 event、package_id、host）
    """
    # 先組出一行 JSON；ensure_ascii=False 讓中文、韓文等字元原樣保留，方便直接閱讀
    json_line = json.dumps(entry, ensure_ascii=False)
    # 把 UTF-8 無法編碼的字元換成 \ud800 這類跳脫文字（backslashreplace），印出時才不會拋出 UnicodeEncodeError
    printable_line = json_line.encode("utf-8", "backslashreplace").decode("utf-8")
    print(printable_line)
    _logs.append({"timestamp": time.time(), **entry})


def get_logs() -> list[dict]:
    """取得收集的 log list

    Returns:
        包含 timestamp 與 message 的 dict 列表（副本）
    """
    return list(_logs)


def clear_logs():
    """清空收集的 log list

    每次 Lambda 呼叫開始時由入口呼叫，背景 worker 開始時也會呼叫
    """
    _logs.clear()


def get_current_time() -> float:
    """獲取當前時間戳

    Returns:
        float: 當前時間戳
    """

    return time.time()


def calculate_elapsed_time(start_time: float) -> float:
    """計算經過的時間

    Args:
        start_time (float): 開始時間戳

    Returns:
        float: 經過的時間（秒）
    """

    return time.time() - start_time
