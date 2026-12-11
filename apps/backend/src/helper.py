"""工具函式：debug 輸出、log 收集、時間計算"""

import json
import os
import time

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

    Args:
        entry (dict): 事件內容，值必須能轉成 JSON（例如 event、package_id、host）
    """
    print(json.dumps(entry, ensure_ascii=False))
    _logs.append({"timestamp": time.time(), **entry})


def get_logs() -> list[dict]:
    """取得收集的 log list

    Returns:
        包含 timestamp 與 message 的 dict 列表（副本）
    """
    return list(_logs)


def clear_logs():
    """清空收集的 log list，通常在新任務開始前呼叫"""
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
