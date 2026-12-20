import i18n from "i18next";
import { initReactI18next } from "react-i18next";

import en from "./messages/en.json";
import ja from "./messages/ja.json";
import ko from "./messages/ko.json";
import zhTW from "./messages/zh-TW.json";

/** 使用者上次選擇的語系（由設定 store 存進 localStorage）；沒選過時是 null */
const stored = localStorage.getItem("locale");
/** 沒選過語系，或目前語系缺少某段翻譯時改用的語系 */
const fallbackLng = "zh-TW";

i18n.use(initReactI18next).init({
  resources: {
    "zh-TW": { translation: zhTW },
    en: { translation: en },
    ja: { translation: ja },
    ko: { translation: ko },
  },
  lng: stored ?? fallbackLng,
  fallbackLng,
  interpolation: { escapeValue: false },
});

export default i18n;
