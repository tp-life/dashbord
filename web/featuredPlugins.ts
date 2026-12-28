/** 构建随当前版本发布的精选插件，开发与生产共用白名单，不读取其他示例或本机密钥。 */
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { zipSync } from 'fflate'
import type { Plugin } from 'vite'

const ids = ['activity-heatmap', 'pomodoro-player']

/** 按 id 打包插件源码，返回 ZIP 字节数组。文件缺失时构建失败，避免发布无法安装的残包。 */
function archive(id: string) {
  const files = ['manifest.json', 'index.js', 'style.css']
  const root = resolve(__dirname, '../examples/plugins', id)
  return zipSync(Object.fromEntries(files.map((name) => [name, readFileSync(resolve(root, name))])), {
    mtime: new Date(2020, 0, 1),
  })
}

/** 注册 Vite 构建及开发路由。无参数，返回插件对象，读取异常由 Vite 报告。 */
export function featuredPlugins(): Plugin {
  return {
    name: 'dashbord-featured-plugins',
    /** 开发服务器仅匹配精确路径。server 为 Vite 实例，无返回值，文件错误交给中间件。 */
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const id = ids.find((name) => req.url === '/featured/' + name + '.zip')
        if (!id) return next()
        res.setHeader('Content-Type', 'application/zip')
        res.end(archive(id))
      })
    },
    /** 生产构建自动收录两个独立安装包。无参数与返回值，打包失败中止构建。 */
    generateBundle() {
      for (const id of ids) this.emitFile({ type: 'asset', fileName: 'featured/' + id + '.zip', source: archive(id) })
    },
  }
}
