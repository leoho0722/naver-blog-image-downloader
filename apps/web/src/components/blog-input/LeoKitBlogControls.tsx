import { useLayoutEffect, useRef } from "react";
import { Button, TextField, Toggle } from "@leoho0722/leokit";

import "@leoho0722/leokit/tokens.css";
import "@leoho0722/leokit/leokit.css";
import "./leokit-blog-controls.css";

type LeoKitBlogControlsProps = {
  // 網址輸入框目前的內容（受控值，以這個為準）
  value: string;
  // 使用者在輸入框打字時呼叫，參數是目前整段文字
  onValueChange: (value: string) => void;
  // 輸入框本體的 id，讓表單裡的隱藏 <label htmlFor> 能指到它
  inputId: string;
  // 輸入框的欄位名稱（螢幕報讀器會唸的文字）
  inputLabel: string;
  // 輸入框沒有內容時顯示的格式提示
  placeholder: string;
  // 錯誤訊息元素的 id，有錯誤訊息時輸入框用 aria-describedby 指向它
  errorId: string;
  // 輸入框本身有問題（沒填或格式不對）時為 true，輸入框會標成錯誤狀態
  hasInputError: boolean;
  // 畫面上是否正顯示錯誤訊息；為 true 時輸入框才會關聯到 errorId
  hasErrorMessage: boolean;
  // 請求進行中時為 true，輸入框、兩個按鈕與開關全部停用
  disabled: boolean;
  // 「貼上」按鈕的文字
  pasteLabel: string;
  // 使用者按下「貼上」時呼叫
  onPaste: () => void;
  // 「擷取圖片」按鈕目前該顯示的文字（請求進行中時是「擷取中」的文字）
  fetchLabel: string;
  // 是否顯示「使用 AI 解析」開關；建置旗標沒開時為 false，整個開關不會建立
  aiPhotoParserAvailable: boolean;
  // 「使用 AI 解析」開關的文字
  aiPhotoParserLabel: string;
  // 「使用 AI 解析」開關目前是否開啟
  aiPhotoParserEnabled: boolean;
  // 使用者切換開關時呼叫，參數是切換後是否開啟
  onAiPhotoParserChange: (enabled: boolean) => void;
  // 目前畫面實際是亮色還是暗色，LeoKit 元件依此套用對應的配色
  resolvedScheme: "light" | "dark";
};

type MountedControls = {
  // LeoKit 輸入框的外層容器，錯誤狀態的樣式加在這一層
  field: HTMLDivElement;
  // 輸入框本體，網址內容與各種原生屬性都設在這裡
  input: HTMLInputElement;
  // 「貼上」按鈕
  pasteButton: HTMLButtonElement;
  // 「擷取圖片」按鈕，type 為 submit，按下會送出外層表單
  fetchButton: HTMLButtonElement;
  // 「使用 AI 解析」開關；建置旗標沒開時沒有建立，所以是 null
  toggle: HTMLButtonElement | null;
};

/**
 * 網址輸入區塊的 LeoKit 控制項：輸入框、「貼上」、「擷取圖片」，
 * 以及只在建置旗標開啟時才有的「使用 AI 解析」開關。
 *
 * LeoKit 的元件是原生 DOM 元素，不是 React 元件，
 * 所以這裡用 effect 把它們放進容器，再在每次渲染後把最新的文字與狀態同步上去。
 * 容器必須放在 `<form>` 裡面，「擷取圖片」按鈕才能送出表單。
 */
export default function LeoKitBlogControls(props: LeoKitBlogControlsProps) {
  // 放 LeoKit 元件的容器；React 只負責這個空容器，裡面的元件由 effect 放入
  const containerRef = useRef<HTMLDivElement>(null);
  // 目前掛在容器裡的 LeoKit 元件；尚未掛上或已經移除時是 null
  const mountedControlsRef = useRef<MountedControls | null>(null);
  // 永遠指向最新的 props，讓 LeoKit 元件的事件回呼不會拿到過期的函式
  const latestPropsRef = useRef(props);
  latestPropsRef.current = props;
  // 開關有沒有存在是建置時就決定的事；它變了就要重建整組控制項，所以單獨拿出來當 effect 的依賴
  const { aiPhotoParserAvailable } = props;

  useLayoutEffect(() => {
    const container = containerRef.current;
    if (!container) return;

    const initialProps = latestPropsRef.current;
    const field = TextField({
      ariaLabel: initialProps.inputLabel,
      class: "leokit-blog-controls__field",
      disabled: initialProps.disabled,
      id: initialProps.inputId,
      onInput: (value) => latestPropsRef.current.onValueChange(value),
      placeholder: initialProps.placeholder,
      type: "url",
      value: initialProps.value,
    });
    const input = field.querySelector<HTMLInputElement>("input");
    if (!input) return;

    // 「貼上」是次要動作，用沒有底色的文字按鈕（plain），最接近原本的文字按鈕外觀；
    // 刻意不加 aria-label，避免和畫面上看得到的文字重複
    const pasteButton = Button({
      class: "leokit-blog-controls__paste",
      disabled: initialProps.disabled,
      label: initialProps.pasteLabel,
      onClick: () => latestPropsRef.current.onPaste(),
      variant: "plain",
    });
    // 「擷取圖片」是這一列唯一的主要動作；type 為 submit，點下去由外層表單處理送出
    const fetchButton = Button({
      class: "leokit-blog-controls__fetch",
      disabled: initialProps.disabled,
      label: initialProps.fetchLabel,
      type: "submit",
      variant: "primary",
    });
    const toggle = aiPhotoParserAvailable
      ? Toggle({
          checked: initialProps.aiPhotoParserEnabled,
          class: "leokit-blog-controls__toggle",
          disabled: initialProps.disabled,
          label: initialProps.aiPhotoParserLabel,
          onChange: (enabled) =>
            latestPropsRef.current.onAiPhotoParserChange(enabled),
        })
      : null;

    mountedControlsRef.current = {
      field,
      input,
      pasteButton,
      fetchButton,
      toggle,
    };
    // 順序就是畫面上的順序：輸入框、「貼上」、「擷取圖片」同一列，開關在下一列
    container.append(field, pasteButton, fetchButton);
    if (toggle) container.append(toggle);

    return () => {
      mountedControlsRef.current = null;
      container.replaceChildren();
    };
  }, [aiPhotoParserAvailable]);

  // 沒有依賴陣列：每次渲染後都把最新的 props 同步到已建立的 LeoKit 元件
  useLayoutEffect(() => {
    const controls = mountedControlsRef.current;
    if (!controls) return;

    const current = latestPropsRef.current;
    const { field, input, pasteButton, fetchButton, toggle } = controls;

    if (input.value !== current.value) input.value = current.value;
    input.setAttribute("aria-label", current.inputLabel);
    input.setAttribute("name", "blogUrl");
    input.setAttribute("type", "url");
    input.setAttribute("required", "");
    input.setAttribute("autocapitalize", "none");
    input.setAttribute("autocorrect", "off");
    input.setAttribute("spellcheck", "false");
    input.setAttribute("enterkeyhint", "go");
    input.setAttribute("placeholder", current.placeholder);
    input.disabled = current.disabled;

    if (current.hasInputError) {
      input.setAttribute("aria-invalid", "true");
      field.classList.add("lk-field--error");
    } else {
      input.removeAttribute("aria-invalid");
      field.classList.remove("lk-field--error");
    }
    if (current.hasErrorMessage) {
      input.setAttribute("aria-describedby", current.errorId);
    } else {
      input.removeAttribute("aria-describedby");
    }

    // 按鈕裡沒有圖示，文字就是唯一的子節點，語系切換或進入「擷取中」時直接換掉整段文字
    if (pasteButton.textContent !== current.pasteLabel) {
      pasteButton.textContent = current.pasteLabel;
    }
    pasteButton.disabled = current.disabled;
    if (fetchButton.textContent !== current.fetchLabel) {
      fetchButton.textContent = current.fetchLabel;
    }
    fetchButton.disabled = current.disabled;

    if (toggle) {
      const toggleLabel = toggle.querySelector<HTMLElement>(".body");
      if (toggleLabel) toggleLabel.textContent = current.aiPhotoParserLabel;
      toggle.setAttribute("aria-checked", String(current.aiPhotoParserEnabled));
      toggle.disabled = current.disabled;
    }
  });

  return (
    <div
      ref={containerRef}
      className="leokit-blog-controls"
      data-theme={props.resolvedScheme}
    />
  );
}
