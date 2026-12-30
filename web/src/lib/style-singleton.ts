import { useEffect } from "react";

/**
 * 替换 react-style-singleton（见 vite.config.js 的 alias）。
 * 原版插入 <style> 标签来锁定弹层背后的滚动，会被面板的 CSP 拦截；这里改用 adoptedStyleSheets。
 */
export function stylesheetSingleton() {
  let count = 0;
  let sheet: CSSStyleSheet | null = null;
  return {
    add(css: string) {
      if (count++ > 0) return;
      sheet = new CSSStyleSheet();
      sheet.replaceSync(css);
      document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
    },
    remove() {
      if (--count > 0) return;
      document.adoptedStyleSheets = document.adoptedStyleSheets.filter((s) => s !== sheet);
      sheet = null;
    },
  };
}

export function styleHookSingleton() {
  const sheet = stylesheetSingleton();
  return (styles: string, dynamic?: boolean) => {
    useEffect(() => {
      sheet.add(styles);
      return () => sheet.remove();
    }, [styles && dynamic]);
  };
}

export function styleSingleton() {
  const useStyle = styleHookSingleton();
  return function Sheet({ styles, dynamic }: { styles: string; dynamic?: boolean }) {
    useStyle(styles, dynamic);
    return null;
  };
}
