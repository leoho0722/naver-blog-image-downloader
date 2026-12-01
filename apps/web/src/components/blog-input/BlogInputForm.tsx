import {
  useCallback,
  useId,
  useState,
  type DragEvent,
  type FormEvent,
} from "react";
import { useTranslation } from "react-i18next";

import LeoKitBlogControls from "./LeoKitBlogControls";
import { isAiPhotoParserEnabled } from "../../lib/config/api";
import { useColorScheme } from "../../lib/hooks/use-color-scheme";
import { isValid } from "../../lib/services/url-validator";
import { useBlogInputStore } from "../../lib/stores/use-blog-input-store";

export default function BlogInputForm() {
  const { t } = useTranslation();
  const { blogUrl, setUrl, fetchPhotos, fetchPhase, error } =
    useBlogInputStore();
  const [isDragOver, setIsDragOver] = useState(false);
  const [aiPhotoParserEnabled, setAiPhotoParserEnabled] = useState(false);
  const isLoading = fetchPhase === "submitting" || fetchPhase === "processing";
  const inputId = useId();
  const errorId = useId();
  const { resolvedScheme } = useColorScheme();
  // 只有建置旗標開啟（測試部署）時才有「使用 AI 解析」開關；送出時是否走 AI 解析也以這個為準
  const aiPhotoParserAvailable = isAiPhotoParserEnabled();

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!isLoading) {
      void fetchPhotos(aiPhotoParserAvailable && aiPhotoParserEnabled);
    }
  };

  const handlePaste = async () => {
    try {
      const text = await navigator.clipboard.readText();
      if (text.trim()) {
        setUrl(text.trim());
      }
    } catch {
      // 剪貼簿權限未授權
    }
  };

  const handleDrop = useCallback(
    (e: DragEvent) => {
      e.preventDefault();
      setIsDragOver(false);
      const text = e.dataTransfer.getData("text/plain").trim();
      if (text && isValid(text)) {
        setUrl(text);
      }
    },
    [setUrl],
  );

  const handleDragOver = (e: DragEvent) => {
    e.preventDefault();
    setIsDragOver(true);
  };

  const handleDragLeave = () => setIsDragOver(false);

  const ERROR_KEYS: Record<string, string> = {
    emptyUrl: "errorEmptyUrl",
    invalidUrl: "errorInvalidUrl",
    timeout: "errorTimeout",
    serverUnavailable: "errorServerUnavailable",
    serverError: "errorServerError",
    networkError: "errorNetworkError",
    unknown: "errorGeneric",
  };

  const errorMessage = error
    ? (error.message ?? t(ERROR_KEYS[error.type] ?? "errorGeneric"))
    : null;
  // 只有「沒填」與「格式不對」是輸入框本身的問題；網路或伺服器錯誤不標成輸入錯誤
  const isInputInvalid =
    error?.type === "emptyUrl" || error?.type === "invalidUrl";

  return (
    <form
      // 關掉瀏覽器內建的網址格式檢查：不然輸入少了 https:// 的網址時，
      // 會先跳出瀏覽器自己的提示泡泡，而不是 App 的多語系錯誤訊息
      noValidate
      onSubmit={handleSubmit}
      onDrop={handleDrop}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      className="w-full"
    >
      <div
        className={`flex items-center rounded-[22px] border p-[7px] transition-all duration-300 ${
          isDragOver
            ? "scale-[1.01] border-[var(--color-primary)] bg-[var(--color-primary-container)]/50"
            : "border-[var(--color-outline-variant)] bg-[var(--color-surface-container)]"
        }`}
        style={{ boxShadow: "var(--shadow-elevated)" }}
      >
        {/* 視覺上隱藏、但螢幕報讀器會唸的欄位名稱；placeholder 只是格式提示，打字後就消失了 */}
        <label htmlFor={inputId} className="sr-only">
          {t("blogInputUrlLabel")}
        </label>
        {/* 輸入框、「貼上」、「擷取圖片」與（旗標開啟時的）AI 開關都是 LeoKit 元件；
            這個區塊在 <form> 裡面，「擷取圖片」才能送出表單 */}
        <LeoKitBlogControls
          value={blogUrl}
          onValueChange={setUrl}
          inputId={inputId}
          inputLabel={t("blogInputUrlLabel")}
          placeholder={t("blogInputUrlHint")}
          errorId={errorId}
          hasInputError={isInputInvalid}
          hasErrorMessage={Boolean(errorMessage)}
          disabled={isLoading}
          pasteLabel={t("blogInputPaste")}
          onPaste={handlePaste}
          fetchLabel={
            isLoading ? t("blogInputFetching") : t("blogInputFetchButton")
          }
          aiPhotoParserAvailable={aiPhotoParserAvailable}
          aiPhotoParserLabel={t("blogInputAiPhotoParser")}
          aiPhotoParserEnabled={aiPhotoParserEnabled}
          onAiPhotoParserChange={setAiPhotoParserEnabled}
          resolvedScheme={resolvedScheme}
        />
      </div>
      {errorMessage && (
        // role="alert"：錯誤一出現就主動唸給螢幕報讀器使用者聽；輸入框也透過 aria-describedby 連到這段文字
        <p
          id={errorId}
          role="alert"
          className="animate-fade-in mt-4 text-center text-[13.5px] text-[var(--color-error)]"
        >
          {errorMessage}
        </p>
      )}
    </form>
  );
}
