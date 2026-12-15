"""HTTP 回應格式建構，統一包含 CORS headers 與 JSON body"""

import json
from typing import Any

# 所有回應共用的 CORS 標頭範本：建構回應時只拿它的複本，不直接交給呼叫端，也不修改它
CORS_HEADERS = {
    "Content-Type": "application/json",
    "Access-Control-Allow-Origin": "*",
    "Access-Control-Allow-Methods": "POST, OPTIONS",
    "Access-Control-Allow-Headers": "Content-Type",
}


def build_response(
    status_code: int, body: dict[str, Any], extra_headers: dict[str, str] | None = None
) -> dict[str, Any]:
    """建構 API Gateway 回應格式

    headers 每次都是新的 dict（CORS_HEADERS 的複本），不直接交出模組層級的 CORS_HEADERS 物件。
    原因是：若直接交出那個物件，呼叫端修改回應的 headers 時，同一個 Lambda 執行環境之後的所有回應都會被影響。

    extra_headers 讓路由加上這一次回應才需要的標頭，例如查詢路由的 Cache-Control: no-store。
    它只會新增或覆寫這一次回應的 headers，不會動到 CORS_HEADERS。

    Args:
        status_code (int): HTTP 狀態碼
        body (dict[str, Any]): 回應內容，會被序列化為 JSON 字串
        extra_headers (dict[str, str] | None): 這次回應額外要加的標頭，加在 CORS 標頭之後；
            同名的標頭會覆寫這次回應的 CORS 標頭值。沒給時只有 CORS 標頭

    Returns:
        包含 statusCode、headers（CORS 標頭加上 extra_headers）、body 的 dict
    """
    headers = dict(CORS_HEADERS)
    if extra_headers is not None:
        headers.update(extra_headers)
    return {
        "statusCode": status_code,
        "headers": headers,
        "body": json.dumps(body, ensure_ascii=False),
    }


def build_cors_preflight() -> dict[str, Any]:
    """建構 CORS preflight（OPTIONS）回應

    和 build_response 一樣，headers 每次都是 CORS_HEADERS 的新複本，不直接交出模組層級的 CORS_HEADERS 物件。
    原因同上：呼叫端修改回應的 headers 時，同一個 Lambda 執行環境之後的所有回應都會被影響。

    Returns:
        HTTP 204 空 body 回應，headers 是含完整 CORS 標頭的新 dict
    """
    return {
        "statusCode": 204,
        "headers": dict(CORS_HEADERS),
        "body": "",
    }
