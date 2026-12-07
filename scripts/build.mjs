import crypto from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'

import { loadAppMeta, loadMyGoConfig } from './app-config.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const rootDir = path.resolve(__dirname, '..')

const appMeta = loadAppMeta(rootDir)
const mygoConfig = loadMyGoConfig(rootDir)

const outDir = path.resolve(rootDir, mygoConfig.out || 'dist')
const frontendIndex = path.join(rootDir, 'hqhelper', 'dist', 'index.html')
const nsiTemplatePath = path.join(__dirname, 'installer.nsi')

// 与 electron-builder 一致的 appId UUIDv5 命名空间
const ELECTRON_BUILDER_UUID_NS = '50e065bc-3134-11e6-9bab-38c9862bdaf3'
// 与 MyGo internal/nsis 保持一致的 NSIS 3.13 下载源与校验值
const NSIS_RELEASE = {
  version: '3.13',
  sha256: 'ba63dffc4410ee89193e1cb5a41989991bd77c61068da17e3156d136b7b0b3d8',
  urls: [
    'https://github.com/egoist/mygo/releases/download/nsis-3.13/nsis-3.13.zip',
    'https://downloads.sourceforge.net/project/nsis/NSIS%203/3.13/nsis-3.13.zip',
  ],
}

function ensureFrontendBuilt() {
  if (!fs.existsSync(frontendIndex)) {
    console.error(`[build] 未找到前端构建产物: ${frontendIndex}`)
    console.error('[build] 请先运行: npm run hqhelper-build')
    process.exit(1)
  }
}

function defaultHostPlatform() {
  const arch = process.arch === 'arm64' ? 'arm64' : 'amd64'
  switch (process.platform) {
    case 'win32':
      return `windows/${arch}`
    case 'darwin':
      return `darwin/${arch}`
    default:
      return `linux/${arch}`
  }
}

function formatLdFlagX(symbol, value) {
  const pair = `${symbol}=${value}`
  return /\s/.test(pair) ? `-X "${pair.replace(/"/g, '\\"')}"` : `-X ${pair}`
}

function buildEnv() {
  const existingLdFlags = (process.env.MYGO_LDFLAGS || '').trim()
  const flags = [formatLdFlagX('main.clientVersion', appMeta.clientVersion)]
  if (appMeta.electronAppName) {
    flags.push(formatLdFlagX('main.electronAppName', appMeta.electronAppName))
  }
  if (existingLdFlags) {
    flags.push(existingLdFlags)
  }
  return {
    ...process.env,
    MYGO_LDFLAGS: flags.join(' '),
  }
}

function runGoToolMyGo(args) {
  const res = spawnSync('go', ['tool', 'mygo', ...args], {
    cwd: rootDir,
    env: buildEnv(),
    stdio: 'inherit',
  })
  if (res.error) {
    console.error(`[build] 执行 go tool mygo 失败: ${res.error.message}`)
    process.exit(1)
  }
  if (typeof res.status === 'number' && res.status !== 0) {
    process.exit(res.status)
  }
}

function nsisEscape(str) {
  // 使用回调函数返回值，避免 JS replace 字符串中 "$$" 被解析为单个 "$"
  return String(str)
    .replace(/\$/g, () => '$$')
    .replace(/"/g, () => '$\\"')
    .replace(/\n/g, () => '$\\n')
    .replace(/\r/g, () => '$\\r')
    .replace(/\t/g, () => '$\\t')
}

// 计算与旧版 electron-builder 安装程序完全一致的应用 GUID，用于升级覆盖路径探测与旧注册表清理
function electronAppGuid(appId) {
  const nsBytes = Buffer.from(ELECTRON_BUILDER_UUID_NS.replace(/-/g, ''), 'hex')
  const hash = crypto.createHash('sha1').update(nsBytes).update(appId, 'utf8').digest()
  hash[6] = (hash[6] & 0x0f) | 0x50
  hash[8] = (hash[8] & 0x3f) | 0x80
  const hex = hash.subarray(0, 16).toString('hex')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`
}

// 将 PNG 图标包装为 Windows Vista+ 标准 PNG-in-ICO 缓冲区供 NSIS 使用
function pngToIcoBuffer(pngBuffer) {
  if (pngBuffer.length < 24 || pngBuffer.subarray(0, 8).toString('hex') !== '89504e470d0a1a0a') {
    throw new Error('应用图标不是有效的 PNG 文件')
  }
  const width = pngBuffer.readUInt32BE(16)
  const height = pngBuffer.readUInt32BE(20)
  const header = Buffer.alloc(22)
  header.writeUInt16LE(0, 0) // Reserved
  header.writeUInt16LE(1, 2) // Type: ICON
  header.writeUInt16LE(1, 4) // Count: 1
  header.writeUInt8(width >= 256 ? 0 : width, 6)
  header.writeUInt8(height >= 256 ? 0 : height, 7)
  header.writeUInt8(0, 8) // ColorCount
  header.writeUInt8(0, 9) // Reserved
  header.writeUInt16LE(1, 10) // Planes
  header.writeUInt16LE(32, 12) // BitCount
  header.writeUInt32LE(pngBuffer.length, 14) // BytesInRes
  header.writeUInt32LE(22, 18) // ImageOffset
  return Buffer.concat([header, pngBuffer])
}

function canExecute(cmd) {
  const res = spawnSync(cmd, ['-VERSION'], { stdio: 'pipe' })
  return !res.error && res.status === 0
}

function findCachedMakensis() {
  if (canExecute('makensis')) {
    return 'makensis'
  }
  if (process.platform !== 'win32') {
    return ''
  }

  const fixedCandidates = [
    process.env['ProgramFiles(x86)'] ? path.join(process.env['ProgramFiles(x86)'], 'NSIS', 'makensis.exe') : '',
    process.env.ProgramFiles ? path.join(process.env.ProgramFiles, 'NSIS', 'makensis.exe') : '',
  ].filter(Boolean)

  for (const p of fixedCandidates) {
    if (fs.existsSync(p)) return p
  }

  const localAppData = process.env.LOCALAPPDATA || ''
  const mygoCacheDir = localAppData ? path.join(localAppData, 'mygo') : ''
  if (mygoCacheDir && fs.existsSync(mygoCacheDir)) {
    const dirs = fs.readdirSync(mygoCacheDir)
      .filter((name) => name.startsWith('nsis-'))
      .sort()
      .reverse()
    for (const d of dirs) {
      for (const rel of [path.join('Bin', 'makensis.exe'), 'makensis.exe']) {
        const candidate = path.join(mygoCacheDir, d, rel)
        if (fs.existsSync(candidate)) return candidate
      }
    }
  }
  return ''
}

async function findOrDownloadMakensis() {
  const existing = findCachedMakensis()
  if (existing) {
    return existing
  }
  if (process.platform !== 'win32') {
    console.error('[build] 未找到 makensis，请先安装 NSIS（例如 macOS: brew install makensis）')
    process.exit(1)
  }

  const localAppData = process.env.LOCALAPPDATA
  if (!localAppData) {
    console.error('[build] 未找到 makensis 且无法定位 LOCALAPPDATA 缓存目录')
    process.exit(1)
  }

  const targetDir = path.join(localAppData, 'mygo', `nsis-${NSIS_RELEASE.version}`)
  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hqhelper-nsis-'))
  try {
    const archivePath = path.join(workDir, 'nsis.zip')
    let downloaded = false
    for (const url of NSIS_RELEASE.urls) {
      try {
        console.log(`[build] 正在下载 NSIS ${NSIS_RELEASE.version}: ${url}`)
        const resp = await fetch(url)
        if (!resp.ok) continue
        const buf = Buffer.from(await resp.arrayBuffer())
        const digest = crypto.createHash('sha256').update(buf).digest('hex')
        if (digest !== NSIS_RELEASE.sha256) {
          console.warn(`[build] NSIS 下载校验和不一致，尝试下一个镜像`)
          continue
        }
        fs.writeFileSync(archivePath, buf)
        downloaded = true
        break
      } catch {}
    }
    if (!downloaded) {
      console.error('[build] 下载 NSIS 失败，请手动安装 NSIS 或使用 --skip-installer')
      process.exit(1)
    }

    const extractDir = path.join(workDir, 'unpacked')
    fs.mkdirSync(extractDir, { recursive: true })
    const psCmd = `Expand-Archive -LiteralPath '${archivePath.replace(/'/g, "''")}' -DestinationPath '${extractDir.replace(/'/g, "''")}' -Force`
    const unzipRes = spawnSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', psCmd], { stdio: 'inherit' })
    if (unzipRes.status !== 0) {
      console.error('[build] 解压 NSIS 压缩包失败')
      process.exit(1)
    }

    const entries = fs.readdirSync(extractDir)
    const srcRoot = entries.length === 1 && fs.statSync(path.join(extractDir, entries[0])).isDirectory()
      ? path.join(extractDir, entries[0])
      : extractDir
    fs.mkdirSync(path.dirname(targetDir), { recursive: true })
    fs.rmSync(targetDir, { recursive: true, force: true })
    fs.cpSync(srcRoot, targetDir, { recursive: true })

    for (const rel of [path.join('Bin', 'makensis.exe'), 'makensis.exe']) {
      const exe = path.join(targetDir, rel)
      if (fs.existsSync(exe)) return exe
    }
    console.error('[build] 解压后未找到 makensis.exe')
    process.exit(1)
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true })
  }
}

function buildCloseAppNSISFunctions() {
  const closeAppPS1 = [
    "$ErrorActionPreference = 'SilentlyContinue'",
    "$dir = $env:MYGO_APP_DIR.TrimEnd('\\') + '\\'",
    '$installer = (Get-CimInstance Win32_Process -Filter "ProcessId=$PID").ParentProcessId',
    'function Get-AppProcess {',
    '  @(Get-CimInstance Win32_Process | Where-Object {',
    '    $_.ExecutablePath -and $_.ProcessId -ne $PID -and $_.ProcessId -ne $installer -and $_.ExecutablePath.StartsWith($dir, [StringComparison]::OrdinalIgnoreCase)',
    '  } | ForEach-Object { Get-Process -Id $_.ProcessId })',
    '}',
    '$running = Get-AppProcess',
    'if ($running.Count -eq 0) { exit 0 }',
    "if ($env:MYGO_APP_CHECK -eq '1') { exit 2 }",
    'foreach ($p in $running) { [void]$p.CloseMainWindow() }',
    '$deadline = (Get-Date).AddSeconds(10)',
    'foreach ($p in $running) {',
    '  $left = [int]($deadline - (Get-Date)).TotalMilliseconds',
    '  if ($left -lt 0) { $left = 0 }',
    '  [void]$p.WaitForExit($left)',
    '}',
    '$running = @(Get-AppProcess)',
    'if ($running.Count -eq 0) { exit 0 }',
    '$running | Stop-Process -Force',
    '$deadline = (Get-Date).AddSeconds(10)',
    'foreach ($p in $running) {',
    '  $left = [int]($deadline - (Get-Date)).TotalMilliseconds',
    '  if ($left -lt 0) { $left = 0 }',
    '  [void]$p.WaitForExit($left)',
    '}',
    'if (@(Get-AppProcess).Count -gt 0) { exit 1 }',
    'exit 0',
  ]

  const writeLines = closeAppPS1
    .map((line) => `  FileWrite $2 "${nsisEscape(`${line}\r\n`)}"`)
    .join('\n')
  const command = `'"$1" -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "& ([scriptblock]::Create([IO.File]::ReadAllText($$env:MYGO_APP_SCRIPT)))"'`

  return ['', 'un.'].map((prefix) => `Function ${prefix}CloseApp
  Exch $0
  Push $1
  Push $2
  StrCpy $1 "$WINDIR\\Sysnative\\WindowsPowerShell\\v1.0\\powershell.exe"
  IfFileExists $1 +2
  StrCpy $1 "$SYSDIR\\WindowsPowerShell\\v1.0\\powershell.exe"
  IfFileExists $1 0 done
  InitPluginsDir
  FileOpen $2 "$PLUGINSDIR\\close-app.ps1" w
${writeLines}
  FileClose $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_SCRIPT", t "$PLUGINSDIR\\close-app.ps1")'
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_DIR", t r0)'
  IfSilent close
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_CHECK", t "1")'
  nsExec::Exec ${command}
  Pop $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_CHECK", t "")'
  StrCmp $2 "2" 0 done
  MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION "$(APP_RUNNING_MSG)" IDOK close
  Abort
  close:
  nsExec::Exec ${command}
  Pop $2
  StrCmp $2 "1" 0 done
  MessageBox MB_OK|MB_ICONSTOP "$(APP_STILL_RUNNING_MSG)" /SD IDOK
  SetErrorLevel 2
  Quit
  done:
  Pop $2
  Pop $1
  Pop $0
FunctionEnd`).join('\n\n')
}

function calcEntryBytes(targetPath) {
  const stat = fs.statSync(targetPath)
  if (!stat.isDirectory()) return stat.size
  let total = 0
  for (const child of fs.readdirSync(targetPath)) {
    total += calcEntryBytes(path.join(targetPath, child))
  }
  return total
}

// 基于 scripts/installer.nsi 构建多语言、默认 D:\Program Files 且兼容旧 Electron 覆盖安装的 Windows 安装包
async function buildWindowsInstaller(arch) {
  const stageDir = path.join(outDir, `windows-${arch}`)
  if (!fs.existsSync(stageDir)) {
    console.error(`[build] 未找到 Windows 构建目录: ${stageDir}`)
    process.exit(1)
  }

  const name = mygoConfig.name
  const slug = mygoConfig.slug
  const version = mygoConfig.version
  const identifier = mygoConfig.identifier
  const publisher = mygoConfig.publisher || ''
  const exeName = `${name}.exe`
  if (!fs.existsSync(path.join(stageDir, exeName))) {
    console.error(`[build] 未找到 Windows 主程序: ${path.join(stageDir, exeName)}`)
    process.exit(1)
  }

  const entries = fs.readdirSync(stageDir).filter((entry) => {
    if (entry.endsWith('.zip')) return false
    if (entry.includes('-setup-') && entry.endsWith('.exe')) return false
    if (entry.startsWith('.') && entry !== '.mygo-files') return false
    return true
  })

  let totalBytes = 0
  const fileCommands = []
  for (const entry of entries) {
    const fullPath = path.join(stageDir, entry)
    totalBytes += calcEntryBytes(fullPath)
    if (fs.statSync(fullPath).isDirectory()) {
      fileCommands.push(`  File /r "${nsisEscape(fullPath)}"`)
    } else {
      fileCommands.push(`  File "${nsisEscape(fullPath)}"`)
    }
  }
  const estimatedSizeKB = Math.max(1, Math.ceil(totalBytes / 1024))

  const workDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hqhelper-winsetup-'))
  try {
    const iconSrc = path.join(rootDir, mygoConfig.icon || 'resources/app_logo/logo_v2_256x256.png')
    const icoPath = path.join(workDir, 'installer.ico')
    fs.writeFileSync(icoPath, pngToIcoBuffer(fs.readFileSync(iconSrc)))

    const setupOut = path.join(stageDir, `${slug}-setup-${version}-${arch}.exe`)
    const publisherLine = publisher
      ? `  WriteRegStr HKLM "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\${nsisEscape(identifier)}" "Publisher" "${nsisEscape(publisher)}"`
      : ''

    const template = fs.readFileSync(nsiTemplatePath, 'utf8')
    const replacements = new Map([
      ['__APP_NAME_PLAIN__', nsisEscape(name)],
      ['__APP_NAME_ESC_AMP__', nsisEscape(name.replace(/&/g, '&&'))],
      ['__APP_NAME_ESC__', nsisEscape(name)],
      ['__APP_IDENTIFIER__', nsisEscape(identifier)],
      ['__ELECTRON_GUID__', electronAppGuid(identifier)],
      ['__APP_VERSION__', nsisEscape(version)],
      ['__APP_EXE__', nsisEscape(exeName)],
      ['__SHORTCUT_NAME__', nsisEscape(name)],
      ['__OUT_FILE__', nsisEscape(setupOut)],
      ['__APP_ICON__', nsisEscape(icoPath)],
      ['__CLOSE_APP_FUNCTIONS__', buildCloseAppNSISFunctions()],
      ['__INSTALL_FILES__', fileCommands.join('\n')],
      ['__PUBLISHER_REG__', publisherLine],
      ['__ESTIMATED_SIZE_KB__', String(estimatedSizeKB)],
    ])

    let script = template
    for (const [token, value] of replacements) {
      script = script.split(token).join(value)
    }

    const nsiPath = path.join(workDir, 'installer.nsi')
    // 必须写入 UTF-8 BOM，确保 Unicode NSIS 正确解析中/日/韩等多语言字符
    const bom = Buffer.from([0xef, 0xbb, 0xbf])
    fs.writeFileSync(nsiPath, Buffer.concat([bom, Buffer.from(script, 'utf8')]))

    const makensisExe = await findOrDownloadMakensis()
    console.log(`[build] 正在编译多语言 Windows 安装包 (${path.basename(setupOut)})...`)
    const res = spawnSync(makensisExe, ['-V2', nsiPath], { cwd: workDir, stdio: 'inherit' })
    if (res.error || res.status !== 0) {
      console.error(`[build] makensis 编译失败: ${res.error ? res.error.message : `exit ${res.status}`}`)
      process.exit(typeof res.status === 'number' && res.status !== 0 ? res.status : 1)
    }
  } finally {
    fs.rmSync(workDir, { recursive: true, force: true })
  }
}

// 与 MyGo cmd/mygo/deb.go 的 debArch 映射保持一致
const DEB_ARCH_MAP = {
  amd64: 'amd64',
  arm64: 'arm64',
  '386': 'i386',
  arm: 'armhf',
  riscv64: 'riscv64',
}

// 与 MyGo cmd/mygo/deb.go 的 debVersion 规则保持一致，确保带预发布号时也能准确定位 .deb 文件
function toDebVersion(version) {
  let v = String(version).replace(/^v/, '')
  const dashIdx = v.indexOf('-')
  if (dashIdx >= 0) {
    v = `${v.slice(0, dashIdx)}~${v.slice(dashIdx + 1).replace(/-/g, '.')}`
  }
  return v.replace(/\+/g, '~')
}

function normalizeArtifacts(platforms, { skipInstaller = false } = {}) {
  const name = mygoConfig.name
  const slug = mygoConfig.slug
  const version = mygoConfig.version

  // 规范化 Windows 安装包产物名，兼容既有 CI 发布文件与在线更新链接
  if (!skipInstaller) {
    for (const p of platforms) {
      if (!p.startsWith('windows/')) continue
      const [, arch = 'amd64'] = p.split('/')
      const src = path.join(outDir, `windows-${arch}`, `${slug}-setup-${version}-${arch}.exe`)
      if (fs.existsSync(src)) {
        const destName = arch === 'amd64' ? `${name}.WinSetup.exe` : `${name}.WinSetup.${arch}.exe`
        const dest = path.join(outDir, destName)
        fs.copyFileSync(src, dest)
        console.log(`[build] 已生成发布文件: ${path.relative(rootDir, dest)}`)
      }
    }
  }

  // 规范化 macOS DMG 产物名（优先使用 arm64 或 universal）
  if (platforms.some((p) => p.startsWith('darwin/'))) {
    const dmgCandidates = [
      path.join(outDir, 'darwin-arm64', `${slug}-${version}-arm64.dmg`),
      path.join(outDir, 'darwin-universal', `${slug}-${version}.dmg`),
      path.join(outDir, 'darwin-amd64', `${slug}-${version}-amd64.dmg`),
    ]
    for (const src of dmgCandidates) {
      if (fs.existsSync(src)) {
        const dest = path.join(outDir, `${name}.Mac.dmg`)
        fs.copyFileSync(src, dest)
        console.log(`[build] 已生成发布文件: ${path.relative(rootDir, dest)}`)
        break
      }
    }
  }

  // 规范化 Linux .deb 安装包产物名
  for (const p of platforms) {
    if (!p.startsWith('linux/')) continue
    const [, arch = 'amd64'] = p.split('/')
    const debArch = DEB_ARCH_MAP[arch] || arch
    const src = path.join(outDir, `linux-${arch}`, `${slug}_${toDebVersion(version)}_${debArch}.deb`)
    if (!fs.existsSync(src)) {
      console.error(`[build] 未找到 Linux .deb 构建产物: ${src}`)
      process.exit(1)
    }
    const destName = arch === 'amd64' ? `${name}.Linux.deb` : `${name}.Linux.${arch}.deb`
    const dest = path.join(outDir, destName)
    fs.copyFileSync(src, dest)
    console.log(`[build] 已生成发布文件: ${path.relative(rootDir, dest)}`)
  }
}

function parseBuildArgs(argv) {
  const platforms = []
  let skipInstaller = false
  let skipDmg = false
  let debug = false

  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    switch (arg) {
      case '--mac':
        platforms.push('darwin/arm64')
        break
      case '--win':
        platforms.push('windows/amd64')
        break
      case '--linux':
        platforms.push('linux/amd64')
        break
      case '--platform':
      case '-platform':
        if (i + 1 >= argv.length) {
          console.error(`[build] ${arg} 缺少平台参数`)
          process.exit(1)
        }
        platforms.push(...argv[++i].split(',').filter(Boolean))
        break
      case '--skip-installer':
      case '-skip-installer':
        skipInstaller = true
        break
      case '--skip-dmg':
      case '-skip-dmg':
        skipDmg = true
        break
      case '--debug':
      case '-debug':
        debug = true
        break
      default:
        break
    }
  }

  const uniquePlatforms = [...new Set(platforms)]
  if (uniquePlatforms.length === 0) {
    uniquePlatforms.push(defaultHostPlatform())
  }

  const hasWindows = uniquePlatforms.some((p) => p.startsWith('windows/'))
  const args = ['build', '-platform', uniquePlatforms.join(',')]
  // Windows 安装包由 scripts/installer.nsi 统一接管构建，让 mygo build 仅生成可执行文件与压缩包
  if (skipInstaller || hasWindows) args.push('-skip-installer')
  if (skipDmg) args.push('-skip-dmg')
  if (debug) args.push('-debug')
  return { args, platforms: uniquePlatforms, skipInstaller }
}

const [, , command = 'build', ...restArgs] = process.argv

ensureFrontendBuilt()

if (command === 'dev') {
  runGoToolMyGo(['dev'])
} else if (command === 'build') {
  const { args, platforms, skipInstaller } = parseBuildArgs(restArgs)
  if (process.platform === 'win32' && platforms.some((p) => p.startsWith('linux/'))) {
    console.warn('[build] 提示：在 Windows 上交叉打包的 Linux .deb 无法保留 Unix 可执行权限位，正式发布请在 Linux/macOS 或 GitHub Actions 中构建')
  }
  runGoToolMyGo(args)
  if (!skipInstaller) {
    for (const p of platforms) {
      if (!p.startsWith('windows/')) continue
      const [, arch = 'amd64'] = p.split('/')
      await buildWindowsInstaller(arch)
    }
  }
  normalizeArtifacts(platforms, { skipInstaller })
} else {
  console.error(`[build] 未知命令: ${command}，支持 dev | build`)
  process.exit(1)
}
