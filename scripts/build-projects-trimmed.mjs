#!/usr/bin/env node
/** Q8、Q40、Q75 验收用的完整宿主裁剪构建。只从当前提交导出临时源码，不读取开发中的模块改动。
 * 物理排除部署与本机服务目录，再撤下宿主侧的装配点。保留项目、内核、权限、同步和历史迁移逻辑。
 * 临时源码和验收程序属于可再生构建产物，不写入用户数据库、同步或备份。 */
import { execFileSync } from 'node:child_process'
import { constants } from 'node:fs'
import { copyFile, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fingerprint } from './lib/project-sampling.mjs'

const repo = fileURLToPath(new URL('..', import.meta.url))

/** 接收 root（导出根目录）、name（宿主文件相对路径）及 edits（匹配规则、替换文本和可选次数的数组）。
 * 只写本轮临时文件，无返回值。明确核对匹配次数，装配方式变更后必须重新审视缺席路径，禁止静默跳过。 */
async function adjust(root, name, edits) {
  const path = join(root, name)
  let text = await readFile(path, 'utf8')
  for (const [pattern, replacement = '', count = 1] of edits) {
    if (Array.from(text.matchAll(pattern)).length !== count) throw new Error('请核对宿主装配位置 ' + name + ' ' + pattern)
    text = text.replace(pattern, replacement)
  }
  await writeFile(path, text)
}

/** 接收 root（临时源码根目录），撤下宿主 Go 构造器及存储工厂，无返回值。文件或装配位置不匹配即中止。
 * 不调用已移除模块的适配器。保留原有缺席时解除绑定及意外出现提供者时暂停同步的分支。 */
async function backend(root) {
  await adjust(root, 'cmd/dashbord/modules.go', [
    [/^\t"dashbord\/(?:internal\/(?:features|integrations)|modules\/(?:deploy(?:\/deployer)?|localsvc))"\n/gm, '', 5],
    [/\tdeployRecs := st\.DeployRecords\(\)[\s\S]*?\tdeployMod\.RemoteSync = deployRemoteSync\(st\)\n/g],
    [/projectsMod, deployMod, localMod, /g, 'projectsMod, ', 2],
  ])
  await adjust(root, 'cmd/dashbord/hostenv.go', [
    [/^\t"dashbord\/modules\/deploy"\n/gm],
    [/\/\/ deployRemoteSync [\s\S]*?(?=\/\/ deviceInfo )/g],
  ])
  await adjust(root, 'cmd/dashbord/project_sync.go', [
    [/^\tdeploystore "dashbord\/modules\/deploy\/store"\n/gm],
    [/var provider \*deploystore\.HostsAdapter/g, 'var provider projects.DeploymentSyncV1'],
    [/^\t+provider, _ = entry\.Adapter\.\(\*deploystore\.HostsAdapter\)\n/gm],
    [/provider\.DeploymentPartitionV1\(\)/g, 'provider'],
  ])
  await adjust(root, 'internal/store/module_stores.go', [
    [/^\t(?:deployrecords|deploystore|modlocal|hostmodel) "dashbord\/modules\/[^"]+"\n/gm, '', 4],
    [/func \(s \*Store\) LocalServicesStore\(\)[\s\S]*?(?=func \(s \*Store\) PracticeStore)/g],
    [/\/\/ DeployStore [\s\S]*?(?=func \(s \*Store\) FrpStore)/g],
  ])
}

/** 接收 root（临时源码根目录），撤下页面贡献与依赖运维的宿主控件，无返回值。其他模块有残余导入会由构建直接拒绝。
 * 组网页仍保留穿透与远程访问，机器选择、凭据和安装端口明确缺席，避免产生可点击但无提供者的入口。 */
async function frontend(root) {
  await adjust(root, 'web/src/App.tsx', [
    [/^import .* from '@workbench-modules\/(?:deploy|localsvc)\/(?:setup|manifest)'\n/gm, '', 4],
    [/^  projects: \[\n(?:    \(\) => import\('@workbench-modules\/(?:deploy|localsvc)\/NavSection'\),\n){2}  \],\n/gm],
    [/^  (?:deploy|local): (?:setupDeploy|setupLocal|deployManifest|localManifest),\n/gm, '', 4],
  ])
  await adjust(root, 'web/src/workbench/GettingStarted.tsx', [
    [/projectsOn \? count\(api<unknown\[\]>\('\/api\/hosts'\)\) : Promise\.resolve\(null\)/g, 'Promise.resolve(null)'],
    [/  if \(facts\.hosts !== null\) \{[\s\S]*?(?=  if \(facts\.projects !== null\))/g],
  ])
  await adjust(root, 'web/src/components/settings/flagshipPanes.tsx', [
    [/^import .* from '\.\/LocalSudoSection'\n/gm], [/^ +<LocalSudoSection .*\/>\n/gm],
  ])
  await adjust(root, 'web/src/shell/NetworkPage.tsx', [
    [/^import .* from '@workbench-modules\/deploy\/networkPorts'\n/gm],
    [/^  const (?:directory = useNetworkMachinesV1\(\)|machines = network .*?)\n/gm, '', 2],
    [/value=\{(?:available && machines \? machines.readCredentialChoices : null|machines\?\.(?:navigation|installers) \?\? null)\}/g, 'value={null}', 3],
  ])
  await adjust(root, 'web/src/modules/connectorKit.tsx', [
    [/^import .* from '@workbench-modules\/localsvc\/[^']+'\n/gm, '', 3],
    [/\/\*\*\n \* Links an integration[\s\S]*?(?=\/\*\* Loads the integration's spec)/g],
  ])
  await adjust(root, 'web/src/modules/tailscale/TailscaleModule.tsx', [
    [/ServiceLinkCard, /g], [/^ +\{!st.remote && <ServiceLinkCard .*\/>\}\n/gm],
  ])
  await adjust(root, 'web/src/modules/proxyd/OverviewPage.tsx', [
    [/^import \{ ServiceLinkCard \} .*\n/gm], [/^ +<ServiceLinkCard .*\/>\n/gm],
  ])
}

/** 接收 output（验收程序绝对路径），返回源码提交与程序摘要。导出或构建失败只清理临时目录，不覆盖已有文件。
 * 使用固定提交避免两次读取 HEAD 期间分支变化。编译前检查包依赖，确保项目仍在、两个被裁剪模块均不在。 */
async function build(output) {
  const root = await mkdtemp(join(tmpdir(), 'projects-trimmed-'))
  const cwd = join(root, 'source')
  try {
    const commit = execFileSync('git', ['rev-parse', 'HEAD'], { cwd: repo, encoding: 'utf8' }).trim()
    const archive = join(root, 'source.tar')
    execFileSync('git', ['archive', '--format=tar', '--prefix=source/', '--output', archive, commit, '.',
      ':(exclude)modules/deploy', ':(exclude)modules/localsvc', ':(exclude)internal/integrations/runtime.go',
      ':(exclude)web/src/components/settings/LocalSudoSection.tsx'], { cwd: repo })
    execFileSync('tar', ['-xf', archive], { cwd: root })
    await backend(cwd)
    await frontend(cwd)
    const deps = execFileSync('go', ['list', '-deps', './cmd/dashbord'], { cwd, encoding: 'utf8' })
    if (!/^dashbord\/modules\/projects$/m.test(deps) || /^dashbord\/modules\/(deploy|localsvc)(\/|$)/m.test(deps)) {
      throw new Error('裁剪后的模块依赖不符')
    }
    execFileSync('make', ['build', 'VERSION=projects-trimmed-' + commit.slice(0, 8)], { cwd, stdio: ['ignore', 2, 2] })
    await copyFile(join(cwd, 'bin/dashbord'), output, constants.COPYFILE_EXCL)
    return { commit, build: await fingerprint(output) }
  } finally {
    await rm(root, { recursive: true, force: true, maxRetries: 3 })
  }
}

if (process.argv.length !== 3) throw new Error('请指定未被占用的验收程序输出路径')
console.log(JSON.stringify(await build(resolve(process.argv[2]))))
