#!/usr/bin/env node
/**
 * White-Label Desktop Brand Builder (`scripts/build-desktop-brand.mjs`, Architecture Plan §2.2 & §9 Phase 4).
 *
 * Reads a `BrandConfig` or `distro.json` file (`--brand <path>` or CLI flags) and derives a complete,
 * isolated Tauri v2 desktop configuration + Linux `.desktop` entry + Go sidecar `-ldflags` without
 * modifying `desktop/src-tauri/src/*.rs` or colliding with an existing Dashbord installation.
 *
 * Usage:
 *   node scripts/build-desktop-brand.mjs --dry-run
 *   node scripts/build-desktop-brand.mjs --brand examples/starter-app/distro.example.json --out dist/desktop-brand
 *   node scripts/build-desktop-brand.mjs --brand my-brand.json --build
 */

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

const APP_ID_RE = /^[a-z][a-z0-9-]{1,31}$/

function parseArgs(argv) {
  const out = {
    brandFile: '',
    appId: '',
    appName: '',
    version: '',
    identifier: '',
    scheme: '',
    addr: '',
    consolePort: '',
    outDir: '',
    dryRun: false,
    build: false,
  }
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]
    if (a === '--dry-run') out.dryRun = true
    else if (a === '--build') out.build = true
    else if (a === '--brand' && argv[i + 1]) out.brandFile = argv[++i]
    else if (a === '--app-id' && argv[i + 1]) out.appId = argv[++i]
    else if (a === '--app-name' && argv[i + 1]) out.appName = argv[++i]
    else if (a === '--version' && argv[i + 1]) out.version = argv[++i]
    else if (a === '--identifier' && argv[i + 1]) out.identifier = argv[++i]
    else if (a === '--scheme' && argv[i + 1]) out.scheme = argv[++i]
    else if (a === '--addr' && argv[i + 1]) out.addr = argv[++i]
    else if (a === '--console-port' && argv[i + 1]) out.consolePort = argv[++i]
    else if (a === '--out' && argv[i + 1]) out.outDir = argv[++i]
    else if (a === '--help' || a === '-h') {
      console.log(
        'Usage: node scripts/build-desktop-brand.mjs [--brand <brand.json>] [--app-id <id>] [--app-name <name>] [--out <dir>] [--dry-run] [--build]',
      )
      process.exit(0)
    }
  }
  return out
}

function loadBrandSpec(args) {
  let rawBrand = {}
  const candidate =
    args.brandFile ||
    [
      path.join(repoRoot, 'distro.example.json'),
      path.join(repoRoot, 'examples/starter-app/distro.example.json'),
    ].find((p) => fs.existsSync(p)) ||
    ''

  if (candidate && fs.existsSync(candidate)) {
    const parsed = JSON.parse(fs.readFileSync(candidate, 'utf8'))
    rawBrand = parsed && typeof parsed.brand === 'object' && parsed.brand ? parsed.brand : parsed
  }

  const appId = String(args.appId || rawBrand.app_id || rawBrand.appId || 'workbench-app').trim()
  if (!APP_ID_RE.test(appId)) {
    throw new Error(`Invalid app_id "${appId}": must match ${APP_ID_RE}`)
  }

  const appName = String(args.appName || rawBrand.app_name || rawBrand.appName || appId).trim()
  const version = String(args.version || rawBrand.version || '0.1.0')
    .trim()
    .replace(/^v/, '')
  const slugNoDash = appId.replace(/-/g, '')
  const identifier = String(args.identifier || rawBrand.identifier || `com.${slugNoDash}.desktop`).trim()
  const scheme = String(args.scheme || rawBrand.scheme || appId).trim()
  const defaultAddr = String(args.addr || rawBrand.default_addr || rawBrand.defaultAddr || '127.0.0.1:9627').trim()
  const portMatch = defaultAddr.match(/:(\d+)$/)
  const basePort = portMatch ? Number(portMatch[1]) : 9627
  const consolePort = String(args.consolePort || rawBrand.console_port || basePort + 1)
  const tagline = String(rawBrand.tagline || `${appName} 本机工作台`).trim()
  const envPrefix = appId.toUpperCase().replace(/-/g, '_')

  return {
    sourceFile: candidate ? path.relative(repoRoot, path.resolve(candidate)) : '(cli)',
    appId,
    appName,
    version,
    tagline,
    identifier,
    scheme,
    defaultAddr,
    consolePort,
    envPrefix,
    dataDirName: `.${appId}`,
    dbFileName: `${appId}.db`,
    lockFileName: `${appId}.lock`,
    mainBinaryName: `${appId}-desktop`,
    sidecarRelPath: `binaries/${appId}-backend`,
  }
}

function loadBaseTauriConfig() {
  const tauriConfPath = path.join(repoRoot, 'desktop/src-tauri/tauri.conf.json')
  if (fs.existsSync(tauriConfPath)) {
    return JSON.parse(fs.readFileSync(tauriConfPath, 'utf8'))
  }
  return {
    $schema: 'https://schema.tauri.app/config/2',
    productName: 'Workbench',
    version: '0.1.0',
    identifier: 'com.workbench.desktop',
    build: { frontendDist: '../splash' },
    app: {
      windows: [],
      withGlobalTauri: false,
      security: {
        csp: "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self'; img-src 'self' data:",
      },
    },
    bundle: {
      active: true,
      targets: 'all',
      category: 'DeveloperTool',
      icon: ['icons/32x32.png', 'icons/128x128.png', 'icons/128x128@2x.png', 'icons/icon.icns', 'icons/icon.ico'],
    },
    plugins: { 'deep-link': { desktop: { schemes: ['workbench'] } } },
  }
}

function buildDerivedArtifacts(spec) {
  const base = loadBaseTauriConfig()
  const desktopFileName = `${spec.identifier}.desktop`
  const tauriConfig = {
    ...base,
    productName: spec.appName,
    version: spec.version,
    identifier: spec.identifier,
    mainBinaryName: spec.mainBinaryName,
    bundle: {
      ...(base.bundle || {}),
      shortDescription: spec.tagline,
      externalBin: [spec.sidecarRelPath],
      linux: {
        ...((base.bundle && base.bundle.linux) || {}),
        deb: {
          ...((base.bundle && base.bundle.linux && base.bundle.linux.deb) || {}),
          files: {
            [`/usr/share/applications/${desktopFileName}`]: `../packaging/linux/${desktopFileName}`,
          },
        },
        rpm: {
          ...((base.bundle && base.bundle.linux && base.bundle.linux.rpm) || {}),
          files: {
            [`/usr/share/applications/${desktopFileName}`]: `../packaging/linux/${desktopFileName}`,
          },
        },
      },
    },
    plugins: {
      ...(base.plugins || {}),
      'deep-link': {
        desktop: {
          schemes: [spec.scheme],
        },
      },
    },
  }

  const linuxDesktopEntry = [
    '[Desktop Entry]',
    'Type=Application',
    `Name=${spec.appName}`,
    `Comment=${spec.tagline}`,
    `Exec=${spec.mainBinaryName} %u`,
    `Icon=${spec.mainBinaryName}`,
    'Terminal=false',
    'Categories=Development;Utility;',
    `MimeType=x-scheme-handler/${spec.scheme};`,
    `StartupWMClass=${spec.mainBinaryName}`,
    '',
  ].join('\n')

  const isFlagshipRepo = fs.existsSync(path.join(repoRoot, 'cmd/dashbord'))
  const goTargetPkg = isFlagshipRepo
    ? './cmd/dashbord'
    : fs.existsSync(path.join(repoRoot, 'cmd/starter-app'))
      ? './cmd/starter-app'
      : '.'

  const ldflagParts = ['-s -w', `-X main.version=v${spec.version}`]
  if (isFlagshipRepo) {
    ldflagParts.push(
      `-X 'dashbord/internal/config.AppID=${spec.appId}'`,
      `-X 'dashbord/internal/config.AppName=${spec.appName}'`,
      `-X 'dashbord/internal/config.DefaultDataDirName=${spec.dataDirName}'`,
      `-X 'dashbord/internal/config.DefaultDBFileName=${spec.dbFileName}'`,
      `-X 'dashbord/internal/config.DefaultListenAddr=${spec.defaultAddr}'`,
      `-X 'dashbord/internal/config.DefaultConsolePort=${spec.consolePort}'`,
      `-X 'dashbord/internal/datadir.DefaultLockFile=${spec.lockFileName}'`,
    )
  }
  const goLdflags = ldflagParts.join(' ')

  return { tauriConfig, desktopFileName, linuxDesktopEntry, goLdflags, goTargetPkg }
}

const args = parseArgs(process.argv.slice(2))
const spec = loadBrandSpec(args)
const { tauriConfig, desktopFileName, linuxDesktopEntry, goLdflags, goTargetPkg } = buildDerivedArtifacts(spec)

const outDir = args.outDir
  ? path.resolve(args.outDir)
  : args.dryRun
    ? ''
    : path.join(repoRoot, 'dist', `desktop-brand-${spec.appId}`)

if (outDir) {
  fs.mkdirSync(outDir, { recursive: true })
  fs.writeFileSync(path.join(outDir, 'tauri.brand.conf.json'), JSON.stringify(tauriConfig, null, 2) + '\n')
  fs.writeFileSync(path.join(outDir, desktopFileName), linuxDesktopEntry)
  fs.writeFileSync(
    path.join(outDir, 'brand-build-meta.json'),
    JSON.stringify({ spec, goTargetPkg, goLdflags, desktopFileName }, null, 2) + '\n',
  )
}

console.log(`==> White-Label Desktop Brand Derived (${spec.sourceFile})`)
console.log(`    productName    : ${tauriConfig.productName}`)
console.log(`    identifier     : ${tauriConfig.identifier}`)
console.log(`    deep-link      : ${spec.scheme}://`)
console.log(`    mainBinaryName : ${spec.mainBinaryName}`)
console.log(`    goTargetPkg    : ${goTargetPkg}`)
console.log(`    sidecarBin     : ${spec.sidecarRelPath}-<target-triple>`)
console.log(`    isolatedData   : ~/${spec.dataDirName}/${spec.dbFileName} (addr ${spec.defaultAddr}, env ${spec.envPrefix}_*)`)
if (outDir) {
  console.log(`    wrote artifacts: ${path.relative(repoRoot, outDir) || outDir}`)
}

if (args.build && !args.dryRun) {
  const desktopDir = path.join(repoRoot, 'desktop')
  if (!fs.existsSync(path.join(desktopDir, 'src-tauri'))) {
    throw new Error(`Tauri desktop shell directory not found at ${desktopDir}/src-tauri (use --out <dir> without --build to generate brand config artifacts)`)
  }
  const triple = execFileSync('rustc', ['-vV'], { encoding: 'utf8' })
    .split('\n')
    .find((l) => l.startsWith('host: '))
    ?.slice(6)
    .trim()
  if (!triple) {
    throw new Error('rustc host target triple not found')
  }
  const linuxEntryTarget = path.join(desktopDir, 'packaging/linux', desktopFileName)
  fs.mkdirSync(path.dirname(linuxEntryTarget), { recursive: true })
  fs.writeFileSync(linuxEntryTarget, linuxDesktopEntry)

  const sidecarPath = path.join(desktopDir, 'src-tauri', `${spec.sidecarRelPath}-${triple}`)
  fs.mkdirSync(path.dirname(sidecarPath), { recursive: true })
  execFileSync(
    'go',
    ['build', '-trimpath', '-ldflags', goLdflags, '-o', sidecarPath, goTargetPkg],
    { cwd: repoRoot, stdio: 'inherit', env: { ...process.env, CGO_ENABLED: '0' } },
  )
  const confPath = path.join(outDir, 'tauri.brand.conf.json')
  execFileSync('pnpm', ['tauri', 'build', '--config', confPath], { cwd: desktopDir, stdio: 'inherit' })
}
