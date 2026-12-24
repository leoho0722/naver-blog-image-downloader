import { Home, MapPinOff } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { usePageMeta } from "../lib/hooks/use-page-meta";

/**
 * NotFoundPage——一等 404 頁面，套用 PublicLayout 視覺：
 * hero 大號 404 + icon + 主副標 + 「回首頁」按鈕。
 */
export default function NotFoundPage() {
  const { t } = useTranslation();

  // 離開時會還原分頁標題，回到首頁就不會還顯示 404
  usePageMeta(`404 — ${t("intro.root.title")}`);

  return (
    <div className="mx-auto flex min-h-[70vh] max-w-3xl flex-col items-center justify-center px-5 py-16 text-center">
      <div className="relative mb-6 inline-flex items-center justify-center">
        <span
          className="text-[120px] leading-none text-[var(--color-outline-variant)] sm:text-[160px]"
          style={{ fontFamily: "var(--font-display)", fontWeight: 700 }}
          aria-hidden
        >
          404
        </span>
        <MapPinOff
          size={56}
          strokeWidth={1.5}
          className="absolute -right-6 -top-2 text-[var(--color-primary)]"
        />
      </div>

      <h1
        className="mb-3 text-2xl tracking-tight sm:text-3xl"
        style={{ fontFamily: "var(--font-display)", fontWeight: 700 }}
      >
        {t("notFound.title")}
      </h1>
      <p className="mb-10 max-w-xl text-sm leading-relaxed text-[var(--color-on-surface-variant)] sm:text-base">
        {t("notFound.desc")}
      </p>

      <Link
        to="/"
        className="inline-flex w-full items-center justify-center gap-2 rounded-2xl bg-[var(--color-primary)] px-6 py-3 text-sm font-semibold text-[var(--color-on-primary)] shadow-[var(--shadow-soft)] transition-transform duration-200 hover:-translate-y-0.5 sm:w-auto"
      >
        <Home size={18} />
        {t("notFound.ctaHome")}
      </Link>
    </div>
  );
}
