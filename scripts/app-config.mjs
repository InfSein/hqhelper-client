import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const defaultRootDir = path.resolve(__dirname, '..')
const SLUG_RE = /^[a-z0-9]+(?:-[a-z0-9]+)*$/

function readPublisher(author) {
  if (typeof author === 'string') return author.trim()
  if (author && typeof author === 'object' && typeof author.name === 'string') {
    return author.name.trim()
  }
  return ''
}

function deriveSlug(name) {
  const derived = String(name)
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .replace(/-+/g, '-')
  if (!derived || !SLUG_RE.test(derived)) {
    throw new Error(`无法从 productName/name (${name}) 自动推导合法的 slug，请在 package.json 中显式设置 "slug"`)
  }
  return derived
}

function slugToCamelCase(slug) {
  return slug.replace(/-([a-z0-9])/g, (_, ch) => ch.toUpperCase())
}

// 从 package.json 对象中解析客户端构建与运行时所需的统一元数据
export function resolveAppMeta(pkg) {
  if (!pkg || typeof pkg !== 'object') {
    throw new Error('package.json 内容无效')
  }

  const productName = String(pkg.productName || pkg.name || '').trim()
  if (!productName) {
    throw new Error('package.json 缺少 "productName" 或 "name" 字段')
  }

  const rawSlug = typeof pkg.slug === 'string' ? pkg.slug.trim() : ''
  let slug
  if (rawSlug) {
    if (!SLUG_RE.test(rawSlug)) {
      throw new Error(`package.json 中的 slug "${rawSlug}" 不合法（仅支持小写字母、数字和单连字符）`)
    }
    slug = rawSlug
  } else {
    slug = deriveSlug(productName)
  }

  const rawAppId = typeof pkg.appId === 'string' ? pkg.appId.trim() : ''
  const identifier = rawAppId || `com.infSein.${slugToCamelCase(slug)}`

  const version = String(pkg.version || '').trim()
  if (!version) {
    throw new Error('package.json 缺少 "version" 字段')
  }

  const clientVersion = String(pkg.clientVersion || '').trim()
  if (!clientVersion) {
    throw new Error('package.json 缺少 "clientVersion" 字段')
  }

  return {
    productName,
    slug,
    identifier,
    version,
    clientVersion,
    publisher: readPublisher(pkg.author),
    description: typeof pkg.description === 'string' ? pkg.description.trim() : '',
    license: typeof pkg.license === 'string' ? pkg.license.trim() : '',
    electronAppName: typeof pkg.name === 'string' ? pkg.name.trim() : '',
  }
}

// 生成供 MyGo CLI 使用的项目配置对象
export function resolveMyGoConfig(pkg) {
  const meta = resolveAppMeta(pkg)
  return {
    name: meta.productName,
    slug: meta.slug,
    identifier: meta.identifier,
    version: meta.version,
    publisher: meta.publisher,
    ...(meta.license ? { license: meta.license } : {}),
    icon: 'resources/app_logo/logo_v2_256x256.png',
    main: './client',
    out: 'dist',
    i18n: {
      dir: 'locales',
      source: 'en',
    },
    resources: ['hqhelper/dist'],
    resourcesExclude: ['app_logo'],
    macos: {
      icon: 'resources/app_logo/logo_v2_256x256.icns',
      infoPlist: {
        LSApplicationCategoryType: 'public.app-category.utilities',
      },
    },
    linux: {
      ...(meta.publisher ? { maintainer: meta.publisher } : {}),
      ...(meta.description ? { comment: meta.description } : {}),
      categories: ['Utility'],
      command: meta.slug,
      formats: ['deb'],
    },
  }
}

export function loadPackageJSON(rootDir = defaultRootDir) {
  const pkgPath = path.join(rootDir, 'package.json')
  return JSON.parse(fs.readFileSync(pkgPath, 'utf8'))
}

export function loadAppMeta(rootDir = defaultRootDir) {
  return resolveAppMeta(loadPackageJSON(rootDir))
}

export function loadMyGoConfig(rootDir = defaultRootDir) {
  return resolveMyGoConfig(loadPackageJSON(rootDir))
}
