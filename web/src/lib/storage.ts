/** 读取本机保存的界面偏好；没有或无效时返回第一个可选值。 */
export function load<T extends string>(key: string, options: readonly [T, ...T[]]): T {
  try {
    const value = localStorage.getItem(`nodewatch.${key}`) as T;
    return options.includes(value) ? value : options[0];
  } catch {
    return options[0]; // 浏览器禁用了存储
  }
}

export function store(key: string, value: string) {
  try {
    localStorage.setItem(`nodewatch.${key}`, value);
  } catch {
    // 偏好只在本次访问有效
  }
}
