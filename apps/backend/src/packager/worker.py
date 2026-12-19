"""背景打包 worker：下載圖片、打包成 ZIP、上傳至 S3，並登記為 `package` 類型的 worker

由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。
這個模組只負責串起流程；取任務（經 jobs.client 向任務服務詢問）、選圖、下載、寫 ZIP 與存取 S3 都交給各自的模組。
"""

import asyncio
import os
import tempfile

import helper
from data_models import PackageStatus
from jobs import client as job_client
from jobs.errors import JobNotFoundError, JobNotReadyError, MalformedJobError
from packager import archive, error_codes, fetcher, repository, selection, service
from workers import ServiceThrottledError, worker

# 打包 log 存不進 S3 時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_LOG_NOT_SAVED_EVENT = "package_log_not_saved"

# 向任務服務取得任務時發生節流以外的失敗（任務服務執行失敗、回傳內容不對、呼叫被拒絕、環境變數沒設定），
# 打包文件裡給使用者看的固定訊息。例外本身的說明可能帶函式名稱、任務服務的呼叫堆疊，
# 呼叫權限有問題時還會帶帳號 ID 與角色 ARN，所以只寫進打包 log，不放進打包文件
_JOB_UNAVAILABLE_MESSAGE = "暫時無法讀取任務資料，請稍後再試。"

# 打包時發生沒有其他訊息可用的非預期失敗（例如寫入 ZIP 失敗、暫存空間不足、上傳失敗、IMAGE_HOSTS 設定不能用），
# 打包文件裡給使用者看的固定訊息的前半句。完整的訊息會在後面用全形括號附上錯誤代碼，
# 例如「打包時發生錯誤，請稍後再試。（錯誤代碼：1001）」。例外本身的說明可能帶暫存路徑、bucket 名稱或 S3 key，
# 所以不放進打包文件，也不印到一定會輸出的紀錄，只寫進打包 log
_PACKAGING_FAILED_MESSAGE = "打包時發生錯誤，請稍後再試。"

# 打包因非預期的失敗而結束時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_PACKAGE_FAILED_EVENT = "package_failed"


@worker("package")
def handle_package_worker(event, context):
    """背景 worker：下載圖片、打包為 ZIP、上傳至 S3

    由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。

    取任務經 jobs.client 向任務服務詢問。任務服務被節流時，打包標成失敗、不下載圖片：
    打包文件沒有期限，也沒有收斂機制，如果讓例外往外拋交給 Lambda 重試，重試都失敗後事件會被丟棄，
    打包會一直停在處理中。其他取任務的失敗（任務服務執行失敗、回傳內容不對、呼叫被拒絕、環境變數沒設定）
    同樣標成失敗、不下載圖片，但打包文件只放固定訊息，例外的說明只寫進打包 log：
    說明可能帶函式名稱、呼叫堆疊，甚至帳號 ID 與角色 ARN，不能顯示給使用者。
    其他沒有訊息可用的非預期失敗（寫入 ZIP 失敗、暫存空間不足、上傳失敗、IMAGE_HOSTS 設定不能用等）也一樣：
    打包文件只放固定訊息加上錯誤代碼，標準輸出印一行 package_failed（不帶例外原文），例外的說明只寫進打包 log。
    不論結果如何，結束時都保存打包 log。

    Args:
        event (dict): 包含 package_id、job_id、indices 的 worker 事件
        context: Lambda context，由 workers.dispatch 傳入；打包 worker 用不到，只是收下
    """
    package_id = event["package_id"]
    job_id = event["job_id"]
    indices = event.get("indices")
    helper.clear_logs()
    helper.debug_print(f"打包 Worker 開始: {package_id}，job: {job_id}，indices: {indices}")

    try:
        try:
            job = job_client.get_packageable(job_id)
        except JobNotFoundError:
            repository.update_package(package_id, PackageStatus.FAILED, {"error": "原始任務不存在或無結果"})
            return
        except JobNotReadyError as error:
            # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定失敗訊息，
            # 和打包入口拒絕時的訊息相同；這時不下載任何圖片，也不會有 ZIP
            repository.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": service.rejection_message(error.status, is_ai=error.is_ai)},
            )
            return
        except MalformedJobError as error:
            # 任務文件的欄位無法解析（例如 expires_at）：把打包標為失敗，不下載圖片
            helper.debug_print(f"任務 {job_id} 的資料格式錯誤: {error}")
            repository.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": service.PACKAGE_MALFORMED_MESSAGE},
            )
            return
        except ServiceThrottledError as error:
            # 任務服務沒有並行名額：把打包標為失敗，不下載圖片，使用者看到忙碌訊息後可以重新打包。
            # 不讓例外往外拋：交給 Lambda 重試的話，重試都失敗後事件會被丟棄，打包會一直停在處理中
            helper.debug_print(f"任務服務被節流，打包標為失敗: {error}")
            repository.update_package(package_id, PackageStatus.FAILED, {"error": service.PACKAGE_BUSY_MESSAGE})
            return
        except Exception as error:
            # 其他失敗不重試、不往外拋（理由同節流）：把打包標為失敗，不下載圖片。
            # 打包文件只放固定訊息；例外類別與說明寫進打包 log，維運從 S3 的打包 log 或任務服務的日誌群組查原因
            helper.debug_print(f"向任務服務取得任務失敗（{type(error).__name__}），打包標為失敗: {error}")
            repository.update_package(package_id, PackageStatus.FAILED, {"error": _JOB_UNAVAILABLE_MESSAGE})
            return

        if not job.get("result"):
            repository.update_package(package_id, PackageStatus.FAILED, {"error": "原始任務不存在或無結果"})
            return

        # 所有任務都只能從核准的圖片主機下載；設定缺少或不合法時這裡直接拋出錯誤，
        # 由下方的錯誤處理把打包標成失敗，此時還沒建立下載用戶端，也沒有發出任何圖片請求
        allowed_image_hosts = fetcher.get_image_hosts()

        image_urls = job["result"].get("image_urls", [])
        selected = selection.select_images(image_urls, indices)
        if selected.skipped_count:
            helper.debug_print(
                f"打包 Worker 略過 {selected.skipped_count} 個無效或超出範圍的索引（含負數），相簿共 {len(image_urls)} 張"
            )

        if not selected.image_urls:
            repository.update_package(package_id, PackageStatus.FAILED, {"error": "沒有可打包的圖片"})
            return

        with tempfile.TemporaryDirectory(prefix="pkg_") as tmp_dir:
            zip_path = os.path.join(tmp_dir, "images.zip")
            # 先開好 ZIP 再下載：每一批下載完就直接寫進 ZIP，暫存目錄裡不會有獨立的圖片檔，只有這一個 ZIP；
            # 離開 with 區塊時 ZIP 才會關閉，之後才讀得到它的大小
            with archive.StoredZipWriter(zip_path) as zip_writer:
                written_filenames = asyncio.run(
                    fetcher.download_images(
                        selected.image_urls,
                        zip_writer.add,
                        image_hosts=allowed_image_hosts,
                        album_positions=selected.album_positions,
                        # 被擋的圖片網址會以這些欄位寫成 image_host_blocked 紀錄，方便依打包、任務與任務種類篩選
                        log_fields={
                            "package_id": package_id,
                            "job_id": job_id,
                            "parser": "ai" if job.get("parser") == "ai" else "regular",
                        },
                    )
                )

            if not written_filenames:
                # 這時暫存目錄裡只有一個沒有任何項目的 ZIP，不上傳，離開暫存目錄時一併刪除
                repository.update_package(package_id, PackageStatus.FAILED, {"error": "所有圖片下載失敗"})
                return

            repository.upload_zip(package_id, zip_path)
            file_size = zip_writer.size

        download_url = repository.download_url(package_id)
        repository.update_package(
            package_id,
            PackageStatus.COMPLETED,
            {
                "file_count": len(written_filenames),
                "file_size": file_size,
                "download_url": download_url,
            },
        )
        helper.debug_print(f"打包完成: {package_id}，{len(written_filenames)} 張圖片，{file_size} bytes")

    except Exception as error:
        # 沒有其他訊息可用的失敗：把例外歸到一個錯誤代碼，打包文件與紀錄都只放代碼，不放例外的原文
        # 這次失敗的錯誤代碼，只由例外的種類決定
        error_code = error_codes.classify_packaging_error(error)
        # 錯誤代碼的整數值，寫進打包文件的訊息與紀錄（紀錄裡是 JSON 整數）
        error_code_value = int(error_code)
        # 例外的說明照舊只寫進打包 log，供開發者查看；它可能帶暫存路徑、bucket 或 key，所以不放進下面兩處
        helper.debug_print(f"打包失敗: {package_id}，錯誤: {error}")
        # 先印紀錄再更新打包文件：就算更新打包文件時又出錯，這一行也已經留下；不受 DEBUG_MODE 影響，
        # 只放例外的類別名稱、代碼與代碼的意思，不放例外的原文，這一行也會跟著打包 log 存到 S3
        helper.log_event(
            {
                "event": _PACKAGE_FAILED_EVENT,
                "package_id": package_id,
                "job_id": job_id,
                "error_type": type(error).__name__,
                "error_code": error_code_value,
                "error_meaning": error_codes.packaging_error_meaning(error_code_value),
            }
        )
        repository.update_package(
            package_id,
            PackageStatus.FAILED,
            {"error": f"{_PACKAGING_FAILED_MESSAGE}（錯誤代碼：{error_code_value}）"},
        )
    finally:
        try:
            repository.save_package_log(package_id, helper.get_logs())
        except Exception as error:
            # 打包 log 只是除錯資料，打包結果早就寫進打包文件了。如果讓例外往外拋，
            # Lambda 會重試，把整個打包（下載、打包、上傳）重做一遍，所以只印一行紀錄、照常結束。
            # 紀錄只放例外的類別名稱，不放錯誤訊息，避免把 bucket、key 這類內容帶進日誌
            helper.log_event(
                {"event": _LOG_NOT_SAVED_EVENT, "package_id": package_id, "error_type": type(error).__name__}
            )
