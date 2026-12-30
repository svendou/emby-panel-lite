import { cp, mkdir } from 'node:fs/promises'
await mkdir('backend/web', { recursive: true })
await cp('frontend/dist', 'backend/web', { recursive: true, force: true })
console.log('Copied frontend/dist -> backend/web')
