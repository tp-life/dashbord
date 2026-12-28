/** 开发模块只接收结构化接口定义，复用现有集合导入、同步及备份，不执行网络请求。 */
import type { ModuleFrontendManifest, WorkbenchModuleContext } from '@workbench/sdk'

export const devtoolsManifest: ModuleFrontendManifest = {
  id: 'devtools',
  provides: [
    { id: 'devtools.import_routes.v1', title: '导入 HTTP 路由', description: '将源码中的静态路由保存到新的调试集合' },
  ],
}

/** 注册可选的路由导入能力。参数 ctx 为模块上下文，返回注销函数，注册冲突由宿主报告。 */
export function setupDevtools(ctx: WorkbenchModuleContext) {
  return ctx.capabilities.provide<{ title: string; routes: { method: string; path: string }[] }, { count: number }>(
    'devtools.import_routes.v1',
    /** 将请求中的路径和方法转换为 OpenAPI。返回已保存的请求数，非法路径或存储失败时拒绝。 */
    async ({ title, routes }) => {
      if (!routes.length || routes.length > 500) throw new Error('每次可导入 1 至 500 条路由')
      const paths: Record<string, Record<string, unknown>> = Object.create(null)
      for (const { method, path } of routes) {
        if (!/^(GET|HEAD|POST|PUT|DELETE|OPTIONS|PATCH)$/.test(method) || !/^\/(?!\/)[^\s?#]*$/.test(path))
          throw new Error('无效的 HTTP 路由')
        const ops = (paths[path] ??= {})
        ops[method.toLowerCase()] = { summary: method + ' ' + path, responses: { default: { description: '响应' } } }
      }
      // 不从源码推断服务器和鉴权信息，使用者须在集合中明确填写 base_url。
      const { devtoolsApi } = await import('./api')
      const result = await devtoolsApi.importFile(
        JSON.stringify({ openapi: '3.0.3', info: { title, version: '1' }, paths }),
        true,
      )
      return { count: result.requests }
    },
  )
}
