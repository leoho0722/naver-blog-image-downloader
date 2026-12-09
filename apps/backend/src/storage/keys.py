"""S3 存放位置的唯一定義：所有檔案放在 bucket 裡的哪個路徑，都只在這裡決定

要調整存放位置（例如 GitHub issue #72）時，只需要改這個檔案。
"""


def job_result_key(job_id: str) -> str:
    """任務結果文件的 S3 key

    格式：jobs/{job_id}/{job_id}_results.json

    Args:
        job_id (str): 任務 ID

    Returns:
        str: S3 object key
    """
    return f"jobs/{job_id}/{job_id}_results.json"


def extraction_log_key(job_id: str) -> str:
    """擷取 debug log 的 S3 key

    格式：jobs/{job_id}/{job_id}_logs.json

    Args:
        job_id (str): 任務 ID

    Returns:
        str: S3 object key
    """
    return f"jobs/{job_id}/{job_id}_logs.json"


def package_result_key(package_id: str) -> str:
    """打包任務結果文件的 S3 key

    格式：packages/{package_id}/{package_id}_results.json

    Args:
        package_id (str): 打包任務 ID

    Returns:
        str: S3 object key
    """
    return f"packages/{package_id}/{package_id}_results.json"


def package_zip_key(package_id: str) -> str:
    """打包完成的 ZIP 檔案的 S3 key

    格式：packages/{package_id}/images.zip

    Args:
        package_id (str): 打包任務 ID

    Returns:
        str: S3 object key
    """
    return f"packages/{package_id}/images.zip"


def cache_index_key(cache_key: str) -> str:
    """打包快取索引的 S3 key

    格式：packages/cache/{cache_key}.json

    Args:
        cache_key (str): 快取鍵（SHA-256 前 16 字元）

    Returns:
        str: S3 object key
    """
    return f"packages/cache/{cache_key}.json"


def package_log_key(package_id: str) -> str:
    """打包 debug log 的 S3 key

    格式：jobs/{package_id}/{package_id}_logs.json

    這個位置放在 jobs/ 底下是放錯的（打包的資料應該放在 packages/ 底下），
    照現況保留，改到 packages/ 由 GitHub issue #72 處理。

    Args:
        package_id (str): 打包任務 ID

    Returns:
        str: S3 object key
    """
    return f"jobs/{package_id}/{package_id}_logs.json"
