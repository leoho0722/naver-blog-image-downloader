import type { ReactNode } from "react";

/** FeatureCard 要顯示的圖示與文字 */
interface Props {
  /** 卡片左上方的圖示 */
  icon: ReactNode;
  /** 卡片標題（已翻譯好的文字） */
  title: string;
  /** 標題下方的說明文字（已翻譯好的文字） */
  desc: string;
}

/**
 * FeatureCard——feature 區塊的單張卡片，目前由 IntroSection 使用。
 * 外觀為 M3 filled card：icon + 標題 + 描述。
 */
export default function FeatureCard({ icon, title, desc }: Props) {
  return (
    <div className="rounded-2xl border border-[var(--color-outline-variant)]/40 bg-[var(--color-surface-container)] p-6 shadow-[var(--shadow-soft)] transition-transform duration-200 hover:-translate-y-0.5">
      <div className="mb-3 inline-flex h-10 w-10 items-center justify-center rounded-xl bg-[var(--color-primary-container)] text-[var(--color-on-primary-container)]">
        {icon}
      </div>
      <h3
        className="mb-1.5 text-base font-bold text-[var(--color-on-surface)]"
        style={{ fontFamily: "var(--font-display)" }}
      >
        {title}
      </h3>
      <p className="text-sm leading-relaxed text-[var(--color-on-surface-variant)]">
        {desc}
      </p>
    </div>
  );
}
