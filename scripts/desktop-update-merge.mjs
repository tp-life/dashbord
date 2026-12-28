/**
 * 合并三个已验签的发布任务产物，参数为稳定版标签和下载目录。将完整的更新清单写到标准输出。
 * 只接受当前标签、本仓库的安装包，版本不符、平台缺失或两个架构共用错误的 Linux 包时退出失败。
 */
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

const [tag, directory] = process.argv.slice(2)
if (!/^v\d+\.\d+\.\d+$/.test(tag) || !directory) throw new Error('缺少稳定版标签或清单目录')
const version = tag.slice(1)
const prefix = 'https://github.com/tp-life/dashbord/releases/download/' + tag + '/'
const platforms = {}
const names = new Set()
for (const family of ['darwin', 'linux-x86_64', 'linux-aarch64']) {
  const file = join(directory, family, family + '.json')
  const part = JSON.parse(readFileSync(file, 'utf8'))
  const targets = family === 'darwin'
    ? ['darwin-aarch64', 'darwin-x86_64']
    : ['appimage', 'deb', 'rpm'].map(kind => family + '-' + kind)
  if (part.version !== version || Object.keys(part.platforms).length !== targets.length)
    throw new Error('版本或平台数量不符 ' + file)
  for (const target of targets) {
    const entry = part.platforms[target]
    if (!entry?.signature || !entry.url.startsWith(prefix)) throw new Error('缺少签名或包地址错误 ' + target)
    const name = entry.url.slice(prefix.length)
    if (!/^[A-Za-z0-9_.+-]+$/.test(name)) throw new Error('安装包文件名异常 ' + target)
    if (target === 'darwin-x86_64') {
      const universal = platforms['darwin-aarch64']
      if (universal.url !== entry.url || universal.signature !== entry.signature) throw new Error('通用包签名不一致')
    } else if (names.has(name)) throw new Error('安装包文件名冲突 ' + name)
    names.add(name)
    platforms[target] = entry
  }
}
process.stdout.write(JSON.stringify({ version, platforms }, null, 2) + '\n')
