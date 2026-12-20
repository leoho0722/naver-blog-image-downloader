import { useTranslation } from "react-i18next";

import type { FetchPhase } from "../../lib/stores/use-blog-input-store";

/** FetchProgress 的屬性 */
interface FetchProgressProps {
  /** 目前的擷取階段 */
  phase: FetchPhase;
}

/** 進度列上的一個步驟 */
interface FetchStep {
  /** 這個步驟對應的擷取階段 */
  key: FetchPhase;
  /** 步驟名稱的翻譯 key */
  labelKey: string;
  /** 進行到這一步時，下方說明文字的翻譯 key */
  messageKey: string;
}

/** 進度列依序顯示的三個步驟：送出、處理中、完成 */
const STEPS: FetchStep[] = [
  {
    key: "submitting",
    labelKey: "fetchStepSubmitting",
    messageKey: "statusSubmitting",
  },
  {
    key: "processing",
    labelKey: "fetchStepProcessing",
    messageKey: "statusProcessing",
  },
  {
    key: "completed",
    labelKey: "fetchStepCompleted",
    messageKey: "statusCompleted",
  },
];

/** 擷取進度：顯示目前走到哪一步與對應的說明；還沒開始或出錯時不顯示 */
export default function FetchProgress({ phase }: FetchProgressProps) {
  const { t } = useTranslation();

  if (phase === "idle" || phase === "error") return null;

  const currentIndex = STEPS.findIndex((s) => s.key === phase);
  const message = t(STEPS[Math.max(0, currentIndex)].messageKey);

  return (
    <div className="animate-fade-in mt-10 flex flex-col items-center gap-4">
      {/*
        三個步驟是有順序的清單；目前進行中的那一步標上 aria-current="step"。
        加上 role="list"：Safari 會把改成 flex 排版的清單當成一般區塊，少了清單語意。
      */}
      <ol role="list" className="flex items-center gap-2.5">
        {STEPS.map((step, i) => {
          const reached = i <= currentIndex;
          const passed = i < currentIndex;
          const active = i === currentIndex;
          return (
            <li
              key={step.key}
              aria-current={active ? "step" : undefined}
              className="flex items-center gap-2.5"
            >
              <div className="flex flex-col items-center gap-1.5">
                <span
                  className={`h-[11px] w-[11px] rounded-full transition-colors duration-500 ${
                    reached
                      ? "bg-[var(--color-primary)]"
                      : "bg-[var(--color-outline-variant)]"
                  } ${active ? "animate-pulse-dot" : ""}`}
                />
                <span
                  className={`text-xs ${
                    reached
                      ? "text-[var(--color-on-surface)]"
                      : "text-[var(--color-on-surface-variant)]"
                  }`}
                >
                  {t(step.labelKey)}
                </span>
              </div>
              {i < STEPS.length - 1 && (
                // 步驟之間的連接線只是裝飾，不讓螢幕報讀器讀到
                <span
                  aria-hidden="true"
                  className={`mb-[22px] h-0.5 w-[46px] rounded-full transition-colors duration-500 ${
                    passed
                      ? "bg-[var(--color-primary)]"
                      : "bg-[var(--color-outline-variant)]"
                  }`}
                />
              )}
            </li>
          );
        })}
      </ol>
      <p className="text-[13.5px] text-[var(--color-on-surface-variant)]">
        {message}
      </p>
    </div>
  );
}
