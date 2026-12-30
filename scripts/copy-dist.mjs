import { cp, mkdir, readdir, unlink } from 'node:fs/promises'
const dest = new URL('../backend/web/', import.meta.url)
const source = new URL('../frontend/dist/', import.meta.url)
const assets = new URL('assets/', dest)
const current = new Set(await readdir(new URL('assets/', source)))
await mkdir(dest, { recursive: true })
await cp(source, dest, { recursive: true, force: true })
for (const name of await readdir(assets)) {
  if (/^index-[a-zA-Z0-9_-]+\.(js|css)$/.test(name) && !current.has(name)) {
    await unlink(new URL(name, assets))
  }
}
