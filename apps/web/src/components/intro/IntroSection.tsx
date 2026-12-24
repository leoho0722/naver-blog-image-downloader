import { Grid3x3, Images, Languages, Link2, Package } from "lucide-react";
import { useTranslation } from "react-i18next";

import FeatureCard from "./FeatureCard";

/**
 * 首頁下載器下方的產品介紹：圖示、標題與兩行說明，接四張功能卡與技術說明。
 *
 * 不放前往下載器的按鈕，因為下載器就在同一頁上方。
 * 左右留白由 AppLayout 提供，這裡不再另外加。
 */
export default function IntroSection() {
  const { t } = useTranslation();

  return (
    <div className="mx-auto max-w-3xl pt-16 md:pt-24">
      <section className="mb-14 text-center">
        <div className="mx-auto mb-6 inline-flex h-20 w-20 items-center justify-center rounded-3xl bg-[var(--color-primary-container)] text-[var(--color-on-primary-container)]">
          <Images size={40} strokeWidth={1.75} />
        </div>

        <h2
          className="animate-fade-in-up mb-4 text-3xl tracking-tight sm:text-4xl md:text-5xl"
          style={{ fontFamily: "var(--font-display)", fontWeight: 700 }}
        >
          {t("intro.root.title")}
        </h2>

        <p className="animate-fade-in-up stagger-1 mx-auto max-w-xl text-base leading-relaxed text-[var(--color-on-surface-variant)] md:text-lg">
          {t("intro.root.taglineLine1")}
          <br />
          {t("intro.root.taglineLine2")}
        </p>
      </section>

      <section className="animate-fade-in-up stagger-2 mb-14 grid gap-4">
        <FeatureCard
          icon={<Link2 size={22} strokeWidth={1.75} />}
          title={t("intro.root.featureUrl.title")}
          desc={t("intro.root.featureUrl.desc")}
        />
        <FeatureCard
          icon={<Grid3x3 size={22} strokeWidth={1.75} />}
          title={t("intro.root.featureGrid.title")}
          desc={t("intro.root.featureGrid.desc")}
        />
        <FeatureCard
          icon={<Package size={22} strokeWidth={1.75} />}
          title={t("intro.root.featureBatch.title")}
          desc={t("intro.root.featureBatch.desc")}
        />
        <FeatureCard
          icon={<Languages size={22} strokeWidth={1.75} />}
          title={t("intro.root.featureI18n.title")}
          desc={t("intro.root.featureI18n.desc")}
        />
      </section>

      <section className="text-center text-sm text-[var(--color-on-surface-variant)]">
        {t("intro.root.tech")}
      </section>
    </div>
  );
}
