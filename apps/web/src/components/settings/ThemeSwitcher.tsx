import {
  useSettingsStore,
  type ThemeMode,
} from "../../lib/stores/use-settings-store";

/** 主題選項，依畫面上由左到右的順序排列 */
const THEMES: {
  /** 選了這個選項後要套用的主題 */
  value: ThemeMode;
  /** 選項上顯示的文字 */
  label: string;
}[] = [
  { value: "system", label: "系統" },
  { value: "light", label: "亮色" },
  { value: "dark", label: "暗色" },
];

/**
 * 設定抽屜裡的三段式主題選擇（系統、亮色、暗色）。
 *
 * 目前只有 SettingsDrawer 用到它，而 SettingsDrawer 已經沒有畫面使用。
 */
export default function ThemeSwitcher() {
  const { theme, updateTheme } = useSettingsStore();

  return (
    <div>
      <p className="mb-2 text-sm font-medium text-[var(--color-on-surface)]">
        主題
      </p>
      <div className="flex gap-1 rounded-lg bg-[var(--color-surface-container)] p-1">
        {THEMES.map((t) => (
          <button
            key={t.value}
            type="button"
            onClick={() => updateTheme(t.value)}
            className={`flex-1 rounded-md px-3 py-1.5 text-sm transition-colors ${
              theme === t.value
                ? "bg-[var(--color-primary)] text-[var(--color-on-primary)]"
                : "text-[var(--color-on-surface-variant)] hover:bg-[var(--color-surface-container-high)]"
            }`}
          >
            {t.label}
          </button>
        ))}
      </div>
    </div>
  );
}
