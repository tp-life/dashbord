/** 仅在本机读取当前文件的静态路由声明，不运行仓库代码，不发送文件内容。 */
export interface HTTPRoute {
  method: string
  path: string
}

/**
 * 从 source（源码字符串）识别常用 Go 和 JS 路由注册语句，返回去重后的 HTTPRoute 数组。
 * 无异常。动态模板、分组前缀和未指明 HTTP 方法的注册无法可靠推导，因此跳过动态路径。
 */
export function extractRoutes(source: string): HTTPRoute[] {
  const result = new Map<string, HTTPRoute>()
  for (const line of source.split(/\r?\n/)) {
    const match =
      line.match(/^\s*[\w$.]+\.(get|post|put|patch|delete|head|options)\s*\(\s*["'](\/(?!\/)[^"'\s?#]*)["']\s*[,)]/i) ||
      line.match(/^\s*[\w$.]+\.Handle(?:Func)?\s*\(\s*"(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) (\/(?!\/)[^"\s?#]*)"\s*,/)
    if (!match) continue
    const method = match[1].toUpperCase()
    const path = match[2].replace(/\/:([\w]+)(?=\/|$)/g, '/{$1}')
    result.set(method + ' ' + path, { method, path })
  }
  return [...result.values()]
}
