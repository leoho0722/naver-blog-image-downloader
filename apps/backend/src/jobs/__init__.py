"""任務套件：任務文件與擷取 log 的讀寫（repository）、任務規則（service）、規則失敗的例外（errors），
任務服務函式的內部 API（api，九個操作：get、get_packageable、create、confirm_dispatch、reject_dispatch、claim、
complete、fail、save_extraction_log），一般任務的提交流程（submission，由任務服務的 POST /api/photos 呼叫，
這條路由由 API Gateway 直接送來（平台 1.3.1 起）），以及打包服務與擷取 worker 呼叫任務服務的客戶端（client）
"""
