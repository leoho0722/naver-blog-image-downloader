"""任務規則的具名例外，共九個：前四個給讀取規則用，後五個給寫入操作用

前四個（JobNotFoundError、JobConflictError、MalformedJobError、JobNotReadyError）分別表示：
任務不存在、條件寫入一直被搶先、任務資料格式錯誤、任務還不能打包。
後五個（JobRequestMismatchError、JobNotProcessingError、JobAlreadyClaimedError、ClaimMismatchError、JobExpiredError）
是寫入操作（建立、確認派送、認領、寫回結果）才會遇到的情況。
建立（create_submission）與認領（claim）會拋出 JobRequestMismatchError；
認領還會拋出 JobAlreadyClaimedError；寫回結果（complete_claimed、fail_claimed）與保存擷取 log（save_extraction_log_claimed）
會拋出 ClaimMismatchError；
認領與寫回結果都會拋出 JobNotProcessingError 與 JobExpiredError。

JobNotProcessingError、ClaimMismatchError、JobExpiredError 另外帶 parser：已保存任務的 parser，任務文件沒有 parser 欄位
或它不是字串時是 None。parser 只給內部 API 寫 job_result_ignored 紀錄用（看被丟掉的結果是 AI 任務還是一般任務），
不會進到回給呼叫端的內容。三個例外的 parser 都是有預設值 None 的關鍵字參數，原本不帶 parser 的建立方式照常可用。

這個檔只能匯入標準函式庫，目前什麼都不用匯入。任務服務的客戶端只要匯入這裡，
就不會連帶載入任務儲存（jobs.repository、storage）。
jobs.service 從這裡匯入它用到的例外（九個全部都有用到），
所以 jobs.service.JobNotFoundError 這類寫法照常可用。
"""


class JobNotFoundError(Exception):
    """任務不存在，或逾時收斂的過程中（競爭後重讀）讀不到任務"""


class JobConflictError(RuntimeError):
    """任務的條件寫入連續 3 次都被別人搶先，呼叫端稍後重試才有機會成功

    有兩種情況會拋出：
    - get 收斂逾期任務（AI 任務或一般任務）時，3 次寫入都被搶先，最後一次重讀時仍然逾期，請呼叫端稍後再查詢
    - 寫入操作（create_submission、confirm_dispatch、reject_dispatch、claim、complete_claimed、fail_claimed）
      讀任務、判斷、條件寫入，每次寫入都被搶先，嘗試 3 次就用完了。內部 API 對前四個同步操作回 unavailable；
      complete_claimed 與 fail_claimed 不轉成錯誤代號，讓這次呼叫以函式錯誤結束，Lambda 才會重試非同步事件
    """


class MalformedJobError(ValueError):
    """任務文件的 AI 欄位格式錯誤，無法判斷是否逾期

    例如 expires_at 缺少、是字串或布林值、逾期任務缺少 ETag，或競爭後重讀時 JSON 解析失敗。
    一般任務的期限欄位格式不對時，改用 created_at 推算，不會拋出這個例外；
    一般任務只有逾期卻缺少 ETag 這種實際上不會發生的情況才會拋出。
    提交與確認派送、拒絕派送這幾個寫入操作讀到不認得的任務狀態（不是處理中、已完成、已失敗），
    以及認領與寫回結果讀到處理中任務的 expires_at 不是整數時，也用它回報。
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


class JobRequestMismatchError(Exception):
    """請求與已保存的任務不符：同一個任務 ID 已經存在，但這次提交的 parser 或網址和保存的不一樣

    不符的是哪一個欄位，記在 field 裡，呼叫端據此回報。
    """

    def __init__(self, field: str):
        """建立例外並記下不符的欄位

        Args:
            field (str): 不符的欄位，只會是 "parser" 或 "blog_url"
        """
        super().__init__(field)
        # 不符的欄位，值是 parser 或 blog_url
        self.field = field


class JobNotProcessingError(Exception):
    """任務已經不是處理中（已完成或已失敗），所以不能再認領或寫入結果

    已保存的狀態原樣記在 status 裡。任務文件被寫壞時，狀態可能不是字串，
    轉成 null 這件事由內部 API 負責，這裡不先轉。
    已保存任務的 parser 記在 parser 裡，只給內部 API 寫 job_result_ignored 紀錄用。
    """

    def __init__(self, status: object, *, parser: str | None = None):
        """建立例外並記下任務保存的狀態與 parser

        Args:
            status (object): 已保存的任務狀態，原樣保存，不一定是字串
            parser (str | None): 已保存任務的 parser；任務文件沒有 parser 欄位或它不是字串時為 None（預設）
        """
        super().__init__(status)
        # 已保存的任務狀態，原樣保存；不是字串時由內部 API 轉成 null
        self.status = status
        # 已保存任務的 parser，任務文件沒有 parser 欄位或它不是字串時為 None；只給 job_result_ignored 紀錄用
        self.parser = parser


class JobAlreadyClaimedError(Exception):
    """任務已被別的認領代號認領，同一個任務只能由一個 worker 認領"""


class ClaimMismatchError(Exception):
    """任務不是由這個認領代號認領，所以不能寫回結果

    寫回結果（complete_claimed、fail_claimed）與保存擷取 log（save_extraction_log_claimed）才會拋出。
    任務還沒有人認領、舊的認領沒有記認領代號，也算不符。
    已保存任務的 parser 記在 parser 裡，只給內部 API 寫 job_result_ignored 紀錄用。
    """

    def __init__(self, message: str = "", *, parser: str | None = None):
        """建立例外並記下說明文字與已保存任務的 parser

        Args:
            message (str): 說明文字，供呼叫端寫進 debug log；沒有給時是空字串
            parser (str | None): 已保存任務的 parser；任務文件沒有 parser 欄位或它不是字串時為 None（預設）
        """
        super().__init__(message)
        # 已保存任務的 parser，任務文件沒有 parser 欄位或它不是字串時為 None；只給 job_result_ignored 紀錄用
        self.parser = parser


class JobExpiredError(Exception):
    """任務已到期限，已收斂成逾時失敗

    認領（claim）與寫回結果（complete_claimed、fail_claimed）把逾時結果條件寫入成功之後才會拋出；
    寫入被別人搶先時，會先重讀任務重新判斷，不會直接拋出。
    已保存任務的 parser（記的是那次寫入成功的任務）記在 parser 裡，只給內部 API 寫 job_result_ignored 紀錄用。
    """

    def __init__(self, message: str = "", *, parser: str | None = None):
        """建立例外並記下說明文字與已保存任務的 parser

        Args:
            message (str): 說明文字，供呼叫端寫進 debug log；沒有給時是空字串
            parser (str | None): 已保存任務的 parser；任務文件沒有 parser 欄位或它不是字串時為 None（預設）
        """
        super().__init__(message)
        # 已保存任務的 parser，任務文件沒有 parser 欄位或它不是字串時為 None；只給 job_result_ignored 紀錄用
        self.parser = parser
