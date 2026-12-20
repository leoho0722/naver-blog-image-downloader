"""背景打包 worker：下載圖片、打包成 ZIP、上傳至 S3，並登記為 `package` 類型的 worker

由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。
這個模組只負責串起流程；取任務（經 jobs.client 向任務服務詢問）、選圖、下載、寫 ZIP 與存取 S3 都交給各自的模組；
打包的結果怎麼寫進打包文件（要不要寫、寫不進去怎麼辦），一律交給 packager.service.store_worker_result 決定。
"""

import asyncio
import os
import tempfile
import uuid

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

# 打包因非預期的失敗而結束時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_PACKAGE_FAILED_EVENT = "package_failed"

# 這次執行沒有認領到打包而直接結束時，在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_WORKER_SKIPPED_EVENT = "package_worker_skipped"

# 這次執行的結果沒有寫進打包文件（打包已被收斂成失敗、已過期限、被別次執行認領、打包文件不見了，或寫入一直被搶先）時，
# 在標準輸出印出的那一行紀錄的事件名稱，CloudWatch Logs Insights 可以用 event 欄位篩選
_RESULT_IGNORED_EVENT = "package_result_ignored"


def _store_outcome(
    package_id: str,
    *,
    job_id: str,
    claim_token: str,
    status: PackageStatus,
    result: dict,
) -> bool:
    """把打包的結束結果經 packager.service.store_worker_result 以條件寫入保存；沒有寫進去時印一行 package_result_ignored

    沒有寫進去不是錯誤：打包可能已被收斂成失敗、已過期限、被別次執行認領、打包文件已經不見，或寫入一直被搶先。
    已過期限時，store_worker_result 這次已把打包收斂成 1004 的失敗；其他情況下打包文件維持判斷當下的樣子
    （收斂的寫入成功、回應卻遺失的極少數情況除外，見 store_worker_result）。
    不論哪一種，這次執行都不拋錯、不重做，由呼叫端照常往下走（最後仍會保存打包 log）。
    讀寫 S3 遇到條件衝突以外的錯誤（例如 SlowDown）不攔截，原樣往外拋。

    Args:
        package_id (str): 打包任務 ID
        job_id (str): 打包所屬的任務 ID，只用在紀錄；只能用關鍵字傳入，避免和同為字串的 package_id 放反
        claim_token (str): 這次執行的認領代號；只能用關鍵字傳入
        status (PackageStatus): 要寫入的狀態（完成或失敗）；只能用關鍵字傳入
        result (dict): 要寫入的結果；只能用關鍵字傳入

    Returns:
        bool: 結果已經在打包文件裡時為 True；沒有寫進去時為 False
    """
    outcome = service.store_worker_result(package_id, claim_token=claim_token, status=status, result=result)
    if outcome == service.PackageResultOutcome.STORED:
        return True
    # status 印這次想寫入的狀態（例如 completed），reason 印沒有寫進去的原因；不受 DEBUG_MODE 影響，一定會印出
    helper.log_event(
        {
            "event": _RESULT_IGNORED_EVENT,
            "package_id": package_id,
            "job_id": job_id,
            "status": status.value,
            "reason": outcome.value,
        }
    )
    return False


@worker("package")
def handle_package_worker(event, context):
    """背景 worker：下載圖片、打包為 ZIP、上傳至 S3

    由 packager.service.request_package 透過 Lambda 非同步呼叫觸發。

    開始向任務服務取任務之前，先以這次執行新產生的認領代號認領打包（packager.service.claim_package），
    認領在最外層的錯誤處理之外：沒有認領到（打包不存在、已經結束、已過期限、已被別次執行認領、寫入認領一直被搶先）時，
    只印一行 package_worker_skipped 就結束，不取任務、不下載圖片、不寫 ZIP，也不保存打包 log
    （保存的話，會把前一次執行留下的 log 換成只有「略過」一行）。認領時讀寫打包文件遇到條件衝突以外的錯誤
    （例如 S3 的 SlowDown），例外直接往外拋，不印 package_failed、不保存打包 log，讓 Lambda 重試這個事件。

    認領之後，打包的每一個結束結果（完成，以及下面每一種失敗）都經 packager.service.store_worker_result
    以條件寫入保存，只有這次執行仍持有這個打包、打包還在處理中而且沒過期限時才寫得進去。
    沒有寫進去時，只印一行 package_result_ignored（帶打包、任務、這次想寫入的狀態與沒寫進去的原因），
    不拋錯、不重做，之後照常保存打包 log（這次執行已經認領，log 屬於它）。沒寫進去的原因是已過期限時，
    寫入時已把打包收斂成 1004 的失敗；其他原因的打包文件維持判斷當下的樣子
    （收斂的寫入成功、回應卻遺失的極少數情況除外，見 store_worker_result）。
    上傳到 S3 的 ZIP 在結果被略過時不會被引用，由 packages/ 的生命週期規則刪除。

    取任務經 jobs.client 向任務服務詢問。任務服務被節流時，打包標成失敗、不下載圖片：
    讓例外往外拋的話，Lambda 的重試只會在認領時得到 already_claimed 而結束，打包要等到期限才會被收斂成失敗；
    直接寫入失敗，使用者馬上就能看到忙碌訊息。其他取任務的失敗（任務服務執行失敗、回傳內容不對、呼叫被拒絕、環境變數沒設定）
    同樣標成失敗、不下載圖片，但打包文件只放固定訊息，例外的說明只寫進打包 log：
    說明可能帶函式名稱、呼叫堆疊，甚至帳號 ID 與角色 ARN，不能顯示給使用者。
    其他沒有訊息可用的非預期失敗（寫入 ZIP 失敗、暫存空間不足、上傳失敗、IMAGE_HOSTS 設定不能用等）也一樣：
    打包文件只放固定訊息加上錯誤代碼，標準輸出印一行 package_failed（不帶例外原文，先印再寫入結果），
    例外的說明只寫進打包 log。期限之後才發生的非預期失敗，寫入結果時會被收斂成 1004，所以同一個打包會有兩行 package_failed，
    使用者看到的是 1004。
    不論結果如何，認領成功之後結束時都保存打包 log。

    Args:
        event (dict): 包含 package_id、job_id、indices 的 worker 事件
        context: Lambda context，由 workers.dispatch 傳入；打包 worker 用它的 aws_request_id 記錄這次呼叫的 request id，
            沒有這個屬性時記成 None
    """
    package_id = event["package_id"]
    job_id = event["job_id"]
    indices = event.get("indices")
    helper.clear_logs()
    helper.debug_print(f"打包 Worker 開始: {package_id}，job: {job_id}，indices: {indices}")

    # 認領代號：每次執行新產生的小寫 UUID 第 4 版，用來分辨這次執行和其他次執行，整個函式裡都用這一個變數；
    # Lambda 重送同一個事件時 request id 可能相同，所以另外記錄 request id，不拿它當認領代號
    claim_token = str(uuid.uuid4())
    request_id = getattr(context, "aws_request_id", None)
    # 認領放在最外層的 try 之外：認領時的 S3 錯誤要讓這次呼叫以錯誤結束（交給 Lambda 重試），
    # 沒有認領到的執行也不能走到下面的 finally 去保存打包 log
    claim_outcome = service.claim_package(package_id, claim_token=claim_token, request_id=request_id)
    if claim_outcome != service.PackageClaimOutcome.CLAIMED:
        helper.log_event(
            {
                "event": _WORKER_SKIPPED_EVENT,
                "package_id": package_id,
                "job_id": job_id,
                "reason": claim_outcome.value,
            }
        )
        return

    try:
        try:
            job = job_client.get_packageable(job_id)
        except JobNotFoundError:
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": "原始任務不存在或無結果"},
            )
            return
        except JobNotReadyError as error:
            # 任務尚未完成或已失敗（AI 任務含逾期收斂一直被搶先），依任務種類與已保存的狀態決定失敗訊息，
            # 和打包入口拒絕時的訊息相同；這時不下載任何圖片，也不會有 ZIP
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": service.rejection_message(error.status, is_ai=error.is_ai)},
            )
            return
        except MalformedJobError as error:
            # 任務文件的欄位無法解析（例如 expires_at）：把打包標為失敗，不下載圖片
            helper.debug_print(f"任務 {job_id} 的資料格式錯誤: {error}")
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": service.PACKAGE_MALFORMED_MESSAGE},
            )
            return
        except ServiceThrottledError as error:
            # 任務服務沒有並行名額：把打包標為失敗，不下載圖片，使用者看到忙碌訊息後可以重新打包。
            # 不讓例外往外拋：交給 Lambda 重試的話，重試只會在認領時得到 already_claimed 而結束，
            # 打包要等到期限才會被收斂成失敗；直接寫入失敗，使用者馬上就能看到忙碌訊息
            helper.debug_print(f"任務服務被節流，打包標為失敗: {error}")
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": service.PACKAGE_BUSY_MESSAGE},
            )
            return
        except Exception as error:
            # 其他失敗同樣不重試、不往外拋（讓例外往外拋，Lambda 的重試也只會在認領時得到 already_claimed，
            # 要等期限才收斂）：把打包標為失敗，不下載圖片。
            # 打包文件只放固定訊息；例外類別與說明寫進打包 log，維運從 S3 的打包 log 或任務服務的日誌群組查原因
            helper.debug_print(f"向任務服務取得任務失敗（{type(error).__name__}），打包標為失敗: {error}")
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": _JOB_UNAVAILABLE_MESSAGE},
            )
            return

        if not job.get("result"):
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": "原始任務不存在或無結果"},
            )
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
            _store_outcome(
                package_id,
                job_id=job_id,
                claim_token=claim_token,
                status=PackageStatus.FAILED,
                result={"error": "沒有可打包的圖片"},
            )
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
                _store_outcome(
                    package_id,
                    job_id=job_id,
                    claim_token=claim_token,
                    status=PackageStatus.FAILED,
                    result={"error": "所有圖片下載失敗"},
                )
                return

            repository.upload_zip(package_id, zip_path)
            file_size = zip_writer.size

        download_url = repository.download_url(package_id)
        stored = _store_outcome(
            package_id,
            job_id=job_id,
            claim_token=claim_token,
            status=PackageStatus.COMPLETED,
            result={
                "file_count": len(written_filenames),
                "file_size": file_size,
                "download_url": download_url,
            },
        )
        # 結果沒有寫進打包文件時（已印 package_result_ignored），不能宣稱打包完成
        if stored:
            helper.debug_print(f"打包完成: {package_id}，{len(written_filenames)} 張圖片，{file_size} bytes")

    except Exception as error:
        # 沒有其他訊息可用的失敗：把例外歸到一個錯誤代碼，打包文件與紀錄都只放代碼，不放例外的原文
        # 這次失敗的錯誤代碼，只由例外的種類決定
        error_code = error_codes.classify_packaging_error(error)
        # 錯誤代碼的整數值，寫進打包文件的訊息與紀錄（紀錄裡是 JSON 整數）
        error_code_value = int(error_code)
        # 例外的說明照舊只寫進打包 log，供開發者查看；它可能帶暫存路徑、bucket 或 key，所以不放進下面兩處
        helper.debug_print(f"打包失敗: {package_id}，錯誤: {error}")
        # 先印紀錄再寫入結果：就算寫入結果時又出錯，這一行也已經留下；寫入結果被略過（例如打包已過期限）時，這一行仍然保留；
        # 不受 DEBUG_MODE 影響，只放例外的類別名稱、代碼與代碼的意思，不放例外的原文，這一行也會跟著打包 log 存到 S3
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
        _store_outcome(
            package_id,
            job_id=job_id,
            claim_token=claim_token,
            status=PackageStatus.FAILED,
            result={"error": error_codes.packaging_failure_message(error_code_value)},
        )
    finally:
        try:
            repository.save_package_log(package_id, helper.get_logs())
        except Exception as error:
            # 打包 log 只是除錯資料，打包結果早就寫進打包文件了（或已經印過 package_result_ignored）。
            # 如果讓例外往外拋，Lambda 會重試，但重試的執行只會在認領時得到 already_claimed 而略過，也補不回這份 log，
            # 所以只印一行紀錄、照常結束。
            # 紀錄只放例外的類別名稱，不放錯誤訊息，避免把 bucket、key 這類內容帶進日誌
            helper.log_event(
                {"event": _LOG_NOT_SAVED_EVENT, "package_id": package_id, "error_type": type(error).__name__}
            )
