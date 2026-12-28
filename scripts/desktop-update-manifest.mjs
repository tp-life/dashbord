/**
 * 为已签名的桌面安装包生成 Tauri 静态清单，仅写标准输出，不读取私钥、不联网、不发布。
 * 参数依次为稳定版标签和若干“平台=文件路径”。文件、配套签名缺失或平台冲突时退出失败。
 */
import { basename } from 'node:path'
import { readFileSync, statSync } from 'node:fs'

const [tag, ...artifacts] = process.argv.slice(2)
if (!/^v\d+\.\d+\.\d+$/.test(tag) || !artifacts.length) throw new Error('需要稳定版标签和至少一个已签名安装包')
const platforms = {}
const sources = new Map()
for (const spec of artifacts) {
  const index = spec.indexOf('=')
  const target = spec.slice(0, index)
  const file = spec.slice(index + 1)
  // 同一份通用 macOS 包可供两种架构使用。Linux 按安装形式区分，防止把 AppImage 覆盖到系统包。
  const suffix = target.startsWith('darwin-')
    ? '.app.tar.gz'
    : target.endsWith('-appimage')
      ? '.AppImage'
      : '.' + target.split('-').at(-1)
  if (
    index < 1 ||
    !/^(darwin-(aarch64|x86_64)|linux-(aarch64|x86_64)-(appimage|deb|rpm))$/.test(target) ||
    !file.endsWith(suffix) ||
    platforms[target]
  ) {
    throw new Error('平台重复或包类型不匹配 ' + spec)
  }
  const name = basename(file)
  const info = statSync(file)
  if (!info.isFile() || !info.size || (sources.has(name) && sources.get(name) !== file))
    throw new Error('安装包为空或重名 ' + name)
  sources.set(name, file)
  const signature = readFileSync(file + '.sig', 'utf8').trim()
  if (!signature || !/^[A-Za-z0-9+/]+=*$/.test(signature)) throw new Error('签名文件格式错误 ' + name)
  platforms[target] = {
    signature,
    url: 'https://github.com/tp-life/dashbord/releases/download/' + tag + '/' + encodeURIComponent(name),
  }
}
process.stdout.write(JSON.stringify({ version: tag.slice(1), platforms }, null, 2) + '\n')
