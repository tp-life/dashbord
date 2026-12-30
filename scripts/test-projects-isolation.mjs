/**
 * 分别只装配项目和部署，随后移除两者验证消费方。临时目录不复制旗舰组合根，
 * 使 Go 包、测试、前端类型和异步导入无法借用缺席模块。每轮独立清理，不改动开发工作区。
 */
import { execFileSync } from 'node:child_process'
import { cpSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { basename, join, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { build } from '../web/node_modules/vite/dist/node/index.js'

const root = realpathSync(fileURLToPath(new URL('../', import.meta.url)))
const web = join(root, 'web')
const config = JSON.parse(readFileSync(join(web, 'tsconfig.json'), 'utf8'))
const consumers = ['assets', 'codelab', 'localsvc', 'frp', 'github']

/** 接收目录项路径 file（string），返回是否复制。排除本地依赖和构建缓存，保留测试样本，无异常。 */
function sourceOnly(file) {
  return !['node_modules', 'dist', '.git', '.vite'].includes(basename(file))
}

/** 检查 file（string，类型或打包依赖路径）是否逃逸到原工作区，无返回值，发现借用业务源码时中止。 */
function checkDependency(file) {
  // 类型清单和打包器都可能保留符号链接。解析真实路径，避免借助依赖目录回到工作区里的业务实现。
  // 打包器的虚拟模块没有磁盘路径，只检查原始标识；组件查询参数不参与文件寻址。
  const source = file.split('?')[0]
  const resolved = source.startsWith(sep) ? realpathSync(source) : source
  if (resolved.startsWith(join(root, 'modules') + sep) || file.split(sep).join('/').includes('/node_modules/@workbench-modules/')) {
    throw new Error('隔离构建意外读取工作区业务模块 ' + file)
  }
}

/** 接收 cwd（临时工作区）与 owner（模块名），均为字符串。异步构建页面与注册入口，无返回值，解析和打包错误向外传播。 */
async function bundleOwner(cwd, owner) {
  // 保留两个入口的导出，避免构建工具删除尚未被宿主调用的能力或异步分包。
  const source = join(cwd, 'modules', owner, 'web/src')
  const bundles = await build({
    root: cwd,
    configFile: false,
    logLevel: 'error',
    esbuild: { jsx: 'automatic' },
    build: {
      write: false,
      minify: false,
      lib: { cssFileName: owner, entry: { index: join(source, 'index.tsx'), setup: join(source, 'setup.tsx') }, formats: ['es'] },
    },
  })
  for (const bundle of [bundles].flat()) {
    for (const chunk of bundle.output) {
      if (chunk.type === 'chunk') for (const id of chunk.moduleIds) checkDependency(id)
    }
  }
}

/**
 * 接收要复制的模块 included（string[]）及参与验收的目标 targets（string[]），无返回值。
 * 关闭 Go 工作区解析，前端只复用通用依赖。任一构建、启动测试或文件操作失败立即报告。
 */
async function verify(included, targets) {
  const cwd = mkdtempSync(join(tmpdir(), 'dashbord-isolation-'))
  const options = { cwd, stdio: 'inherit', env: { ...process.env, GOWORK: 'off' } }
  try {
    console.log('独立验收', targets.join('、'))
    for (const file of ['go.mod', 'go.sum', 'web/tsconfig.json']) cpSync(join(root, file), join(cwd, file))
    for (const name of included) {
      cpSync(join(root, 'modules', name), join(cwd, 'modules', name), { recursive: true, filter: sourceOnly })
    }
    const packages = []
    const include = []
    for (const name of targets) {
      packages.push('./modules/' + name + '/...')
      include.push('../modules/' + name + '/web/src/**/*')
    }
    execFileSync('go', ['test', '-count=1', '-timeout=180s', ...packages], options)

    // 移除缺席模块的路径别名。即使本机安装过同名工作区包，也不允许通过 node_modules 回到仓库。
    const paths = { ...config.compilerOptions.paths }
    for (const key of Object.keys(paths)) {
      if (key.startsWith('@workbench-modules/') && !included.includes(key.split('/')[1])) delete paths[key]
    }
    symlinkSync(join(web, 'node_modules'), join(cwd, 'web/node_modules'), 'dir')
    symlinkSync(join(web, 'node_modules'), join(cwd, 'node_modules'), 'dir')
    writeFileSync(join(cwd, 'web/tsconfig.json'), JSON.stringify({ compilerOptions: { ...config.compilerOptions, paths }, include }))
    const files = execFileSync(join(web, 'node_modules/.bin/tsc'), ['-p', 'web', '--listFiles'], {
      ...options, stdio: 'pipe', encoding: 'utf8', maxBuffer: 16 * 1024 * 1024,
    })
    for (const file of files.split('\n')) checkDependency(file)
    if (targets.length === 1) await bundleOwner(cwd, targets[0])
  } catch (err) {
    // 类型检查同时输出文件清单，失败时只展示诊断，避免淹没真正的缺失依赖。
    if (err.stdout) console.error(err.stdout.split('\n/')[0])
    throw err
  } finally {
    rmSync(cwd, { recursive: true, force: true })
  }
}

/** 接收 owner（独立装配的模块名），核对其前端依赖声明，无返回值。
 * 未使用的业务包不会出现在打包产物里，需在编译前检查声明及 npm 别名。读取错误或违规依赖直接终止。 */
function checkManifest(owner) {
  const manifest = JSON.parse(readFileSync(join(root, 'modules', owner, 'web/package.json'), 'utf8'))
  for (const section of ['dependencies', 'devDependencies', 'optionalDependencies', 'peerDependencies']) {
    for (const [name, spec] of Object.entries(manifest[section] ?? {})) {
      if (name.startsWith('@workbench-modules/') || String(spec).includes('@workbench-modules/')) {
        throw new Error(owner + ' 的 ' + section + ' 引用了业务包 ' + name)
      }
    }
  }
}

for (const owner of ['projects', 'deploy']) checkManifest(owner)
for (const owner of ['projects', 'deploy']) await verify(['hostkit', owner], [owner])
const remaining = []
for (const entry of readdirSync(join(root, 'modules'), { withFileTypes: true })) {
  if (entry.isDirectory() && !['projects', 'deploy'].includes(entry.name)) remaining.push(entry.name)
}
await verify(remaining, consumers)
