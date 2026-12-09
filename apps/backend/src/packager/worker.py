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


@worker("package")
def handle_package_worker(event):
    """背景 worker：下載圖片、打包為 ZIP、上傳至 S3

    由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。

    Args:
        event (dict): 包含 package_id、job_id、indices 的 worker 事件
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
            # AI 任務尚未完成或已失敗（含逾期收斂一直被搶先），依已保存的狀態決定失敗訊息
            repository.update_package(
                package_id,
                PackageStatus.FAILED,
                {"error": service.rejection_message(error.status)},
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

        allowed_ai_hosts = fetcher.get_ai_image_hosts() if job.get("parser") == "ai" else None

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
                    ai_image_hosts=allowed_ai_hosts,
                    album_positions=selected.album_positions,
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
        repository.save_package_log(package_id, helper.get_logs())
