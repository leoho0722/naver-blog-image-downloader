## Why

路由切換 C（#69）的第五步。04 之後，照片函式收到 `POST /api/photos` 只是把事件原樣轉給任務服務，提交與拒絕都由任務服務決定。

API Gateway 仍把這條路由接到照片函式，造成兩個問題：

- **多一段同步呼叫**：每次提交多一段照片函式到任務服務的同步呼叫，兩支函式同時佔用帳戶的並行名額。
- **06 還不能刪轉送**：照片函式還在接 API 路由，06 不能刪除轉送程式與收回權限。

這一步讓 API Gateway 直接把 `POST /api/photos` 交給任務服務。任務服務收到的事件和轉送時完全相同，所以行為不變。#69 規劃平台 bump patch。

## What Changes

- **平台模板 `infra/platform/api-gateway.yaml`**：`POST /api/photos` 改接任務服務。
  - `PhotosIntegration` 的整合位址改成匯入 `<環境>-JobServiceFunctionArn`。
  - `PhotosInvokePermission` 改成允許這條路由呼叫任務服務（`SourceArn` 不變）。
  - `PhotosIntegration` 加上 `DependsOn: PhotosInvokePermission`：新的呼叫權限建立之後才切換整合，舊權限在 stack 更新的清理階段才刪除。
- **路由表檢查（#158 交接：兩邊的測試一起改）**：
  - `POST /api/photos` 進入任務服務路由表的比對（02 已在 `routes/jobs.py` 加上這個鍵）。
  - 已知的函式匯出從四個減為三個，任何路由匯入 `PythonFunctionArn` 都會失敗。
  - 同時修改 `infra/contract/platform/route_tables_test.go` 與 `apps/backend/tests/test_route_table_template.py`。
- **其他合約測試**：
  - `infra/contract/platform/api_gateway_test.go` 的照片路由改成任務服務的匯出，並看守 `DependsOn`。
  - `infra/contract/platform/exports_test.go` 刪除「`PythonFunctionArn` 必須被 API Gateway 匯入」的檢查（06 才移除這個 export）。
- **合併前確認**：正式環境的 Python 已是 `backend-v3.0.0` 以後，確保拿掉 action 是由 Python major 帶上線，而不是這個平台 patch。
- **文件**：
  - `infra/README.md`：路由表、回復下限（06 部署後平台不能回到 1.3.1 之前）。
  - `apps/backend/CLAUDE.md`：路由與函式的對應。
- **版號**：平台 patch（1.3.0 → 1.3.1）。

## Non-Goals

- **刪除照片函式的轉送、路由程式與 `PythonFunctionArn` 匯出，收回照片函式的 S3 權限、`PACKAGER_FUNCTION_NAME`、`LambdaPackagerInvoke`、`LambdaSelfInvoke`**：`06-retire-photo-function-routes`。
- **任務服務的提交規則**：02 已定，這一步不改。
- **AI 路由與其他三條路由**：不動。

## Capabilities

### New Capabilities

(none)

### Modified Capabilities

- `infrastructure-environments`:
  - 「Environments are defined by shared templates」：`POST /api/photos` 由任務服務處理；照片函式只執行擷取 worker。
  - 「Service routes in the API template have handlers in the service route tables」：`POST /api/photos` 列入任務服務的比對，已知匯出不再包含 `PythonFunctionArn`。

## Impact

- Affected specs: `infrastructure-environments`
- Affected code:
  - Modified:
    - infra/platform/api-gateway.yaml
    - infra/platform/VERSION
    - infra/contract/platform/api_gateway_test.go
    - infra/contract/platform/route_tables_test.go
    - infra/contract/platform/exports_test.go
    - apps/backend/tests/test_route_table_template.py
    - infra/README.md
    - apps/backend/CLAUDE.md
    - apps/backend/README.md
    - apps/backend/docs/README_zh-TW.md
    - apps/backend/docs/README_en-US.md
    - infra/contract/platform/paths.go
