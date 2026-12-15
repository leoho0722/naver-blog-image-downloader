"""任務規則的四個具名例外：任務不存在、逾期任務的更新一直被搶先、任務資料格式錯誤、任務還不能打包

這個檔只能匯入標準函式庫，目前什麼都不用匯入。任務服務的客戶端只要匯入這裡，
就不會連帶載入任務儲存（jobs.repository、storage）。
jobs.service 從這裡匯入這四個例外，所以 jobs.service.JobNotFoundError 這類寫法照常可用。
"""


class JobNotFoundError(Exception):
    """任務不存在，或逾時收斂的過程中（競爭後重讀）讀不到任務"""


class JobConflictError(RuntimeError):
    """逾期任務（AI 任務或一般任務）的收斂寫入連續 3 次都被別人搶先，最後一次重讀時仍然逾期

    只有 get 會拋出這個例外，請呼叫端稍後再查詢。
    """


class MalformedJobError(ValueError):
    """任務文件的 AI 欄位格式錯誤，無法判斷是否逾期

    例如 expires_at 缺少、是字串或布林值、逾期任務缺少 ETag，或競爭後重讀時 JSON 解析失敗。
    一般任務的期限欄位格式不對時，改用 created_at 推算，不會拋出這個例外；
    一般任務只有逾期卻缺少 ETag 這種實際上不會發生的情況才會拋出。
    訊息文字與原本的錯誤相同，供呼叫端寫進 debug log。
    """


class JobNotReadyError(Exception):
    """任務還不能打包（尚未完成、已失敗或讀不到狀態），AI 任務與一般任務都會拋出

    只帶已保存的任務狀態與任務種類，不帶給使用者看的訊息；訊息由打包那一邊依兩者決定。
    """

    def __init__(self, status: str | None, is_ai: bool):
        """建立例外並記下任務目前的狀態與任務種類

        Args:
            status (str | None): 已保存的任務狀態（例如 processing、failed），讀不到任務或無法判斷時為 None
            is_ai (bool): 是否為 AI 任務（任務文件的 parser 為 "ai"）；沒有預設值，呼叫端一定要明確指定
        """
        super().__init__(status, is_ai)
        # 已保存的任務狀態，讀不到任務或無法判斷時為 None
        self.status = status
        # 是否為 AI 任務，打包那一邊依它決定給使用者看的訊息用詞
        self.is_ai = is_ai
