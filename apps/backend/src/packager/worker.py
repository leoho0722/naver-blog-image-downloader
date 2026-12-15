"""背景打包 worker：下載圖片、打包成 ZIP、上傳至 S3，並登記為 `package` 類型的 worker

由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。
這個模組只負責串起流程；取任務、選圖、下載、寫 ZIP 與存取 S3 都交給各自的模組。
"""

import asyncio
import os
import tempfile

import helper
from data_models import PackageStatus
from jobs import service as job_service
from packager import archive, fetcher, repository, selection, service
from workers import worker

# 打包 log 存不進 S3 時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_LOG_NOT_SAVED_EVENT = "package_log_not_saved"


@worker("package")
def handle_package_worker(event, context):
    """背景 worker：下載圖片、打包為 ZIP、上傳至 S3

    由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。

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
            job = job_service.get_packageable(job_id)
        except job_service.JobNotFoundError:
            repository.update_package(package_id, PackageStatus.FAILED, {"error": "原始任務不存在或無結果"})
            return
        except job_service.JobNotReadyError as error:
            # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定失敗訊息，
            # 和打包入口拒絕時的訊息相同；這時不下載任何圖片，也不會有 ZIP
            repository.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": service.rejection_message(error.status, is_ai=error.is_ai)},
            )
            return
        except job_service.MalformedJobError as error:
            # 任務文件的 AI 欄位無法解析（例如 expires_at）：把打包標為失敗，不下載圖片
            helper.debug_print(f"任務 {job_id} 的 AI 欄位格式錯誤: {error}")
            repository.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": service.AI_PACKAGE_MALFORMED_MESSAGE},
            )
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
            downloaded = asyncio.run(
                fetcher.download_images(
                    selected.image_urls,
                    tmp_dir,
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

            if not downloaded:
                repository.update_package(package_id, PackageStatus.FAILED, {"error": "所有圖片下載失敗"})
                return

            zip_path = os.path.join(tmp_dir, "images.zip")
            file_size = archive.write_zip(zip_path, downloaded)
            repository.upload_zip(package_id, zip_path)

        download_url = repository.download_url(package_id)
        repository.update_package(
            package_id,
            PackageStatus.COMPLETED,
            {
                "file_count": len(downloaded),
                "file_size": file_size,
                "download_url": download_url,
            },
        )
        helper.debug_print(f"打包完成: {package_id}，{len(downloaded)} 張圖片，{file_size} bytes")

    except Exception as e:
        helper.debug_print(f"打包失敗: {package_id}，錯誤: {e}")
        repository.update_package(package_id, PackageStatus.FAILED, {"error": str(e)})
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
