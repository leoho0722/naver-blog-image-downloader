/**
 * 網站支援的最低瀏覽器版本，和 Tailwind CSS 4 的要求相同；要調整時，和 `web-app-foundation` spec 一起改。
 *
 * 這裡明列版本，不用 Vite 的預設值：預設值會隨 Vite 主版號提高。
 * 建置時依這份清單，把 `light-dark()` 改寫成舊瀏覽器（Safari 17.5、Chrome 123 之前的版本）也看得懂的寫法；
 * 清單裡的版本都支援 `light-dark()` 時就不會改寫，那些舊瀏覽器的頁面會整個沒有顏色。
 */
export const BROWSER_TARGETS = [
  "chrome111",
  "edge111",
  "firefox128",
  "safari16.4",
  "ios16.4",
];
