import { copyFile, mkdir, readFile, rm } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const webRoot = fileURLToPath(new URL('..', import.meta.url))
const source = join(webRoot, '..', 'old', 'public', 'docs', 'screenshots')
const target = join(webRoot, 'public', 'docs', 'screenshots')
const content = await readFile(join(webRoot, 'src', 'docs', 'content.ts'), 'utf8')
const images = new Set(Array.from(
  content.matchAll(/"src": "\/docs\/screenshots\/([\w./-]+)"/g),
  ([, path]) => path,
))

// This directory contains generated copies of the screenshots used by Vue.
await rm(target, { recursive: true, force: true })
for (const path of images) {
  const destination = join(target, path)
  await mkdir(dirname(destination), { recursive: true })
  await copyFile(join(source, path), destination)
}
console.log(`copied ${images.size} docs screenshots to ${target}`)
