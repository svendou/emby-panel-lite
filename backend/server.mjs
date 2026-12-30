import { createServer } from 'node:http'
import { readFile, mkdir } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { join, extname, resolve } from 'node:path'
import { DatabaseSync } from 'node:sqlite'

const root = resolve(import.meta.dirname, '..')
const dataDir = process.env.DATA_DIR || join(root, 'data')
const webDir = join(root, 'backend', 'web')
await mkdir(dataDir, { recursive: true })
const db = new DatabaseSync(join(dataDir, 'emby-panel.db'))
db.exec(`PRAGMA journal_mode = WAL;
CREATE TABLE IF NOT EXISTS nodes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  target_url TEXT NOT NULL,
  public_url TEXT NOT NULL DEFAULT '',
  public_port INTEGER NOT NULL DEFAULT 443,
  ingress TEXT NOT NULL DEFAULT 'root',
  status TEXT NOT NULL DEFAULT 'checking',
  latency INTEGER NOT NULL DEFAULT 0,
  traffic_gb REAL NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT OR IGNORE INTO settings(key,value) VALUES ('publicHost','216.36.90.135'),('publicPort','443'),('upstream','wfc.vban.xyz');`)

const send = (res, status, data, headers = {}) => {
  const body = typeof data === 'string' ? data : JSON.stringify(data)
  res.writeHead(status, {'Content-Type': 'application/json; charset=utf-8', ...headers})
  res.end(body)
}
const readBody = async req => { let out = ''; for await (const chunk of req) out += chunk; return out ? JSON.parse(out) : {} }
const nodeShape = row => ({
  id: row.id, name: row.name, targetUrl: row.target_url, publicUrl: row.public_url,
  publicPort: row.public_port, ingress: row.ingress, status: row.status, latency: row.latency,
  traffic: row.traffic_gb, mode: ({root:'全量反代', path:'路径入口', port:'独立端口'})[row.ingress] || row.ingress,
  updated: row.updated_at, enabled: Boolean(row.enabled)
})
const selectNodes = () => db.prepare('SELECT * FROM nodes ORDER BY id DESC').all().map(nodeShape)

async function handleApi(req, res, url) {
  const path = url.pathname
  if (path === '/api/health') return send(res, 200, {ok:true, database:'sqlite', time:new Date().toISOString()})
  if (path === '/api/nodes' && req.method === 'GET') return send(res, 200, {items: selectNodes()})
  if (path === '/api/nodes' && req.method === 'POST') {
    const input = await readBody(req)
    const name = String(input.name || '').trim(), target = String(input.targetUrl || '').trim()
    if (!name || !target.startsWith('https://')) return send(res, 400, {error:'name and https targetUrl are required'})
    const port = Math.min(65535, Math.max(1, Number(input.publicPort) || 443)), ingress = input.ingress || 'root'
    const result = db.prepare('INSERT INTO nodes(name,target_url,public_port,ingress,status,enabled) VALUES(?,?,?,?,?,?)').run(name,target,port,ingress,'checking',input.enabled === false ? 0 : 1)
    const node = {id:Number(result.lastInsertRowid),name,targetUrl:target,publicUrl:'',publicPort:port,ingress,status:'checking',latency:0,traffic:0,mode:({root:'全量反代',path:'路径入口',port:'独立端口'})[ingress],updated:'刚刚',enabled:input.enabled !== false}
    return send(res, 201, {node})
  }
  const match = path.match(/^\/api\/nodes\/(\d+)(?:\/toggle)?$/)
  if (match && req.method === 'POST' && path.endsWith('/toggle')) {
    const id = Number(match[1]), row = db.prepare('SELECT status FROM nodes WHERE id=?').get(id)
    if (!row) return send(res, 404, {error:'node not found'})
    const status = row.status === 'offline' ? 'online' : 'offline'
    db.prepare('UPDATE nodes SET status=?,enabled=?,updated_at=CURRENT_TIMESTAMP WHERE id=?').run(status,status==='online'?1:0,id)
    return send(res, 200, {status})
  }
  if (match && req.method === 'DELETE') { db.prepare('DELETE FROM nodes WHERE id=?').run(Number(match[1])); return send(res, 200, {deleted:true}) }
  if (path === '/api/traffic' && req.method === 'GET') { const sum = db.prepare('SELECT COALESCE(SUM(traffic_gb),0) AS value FROM nodes').get().value; return send(res,200,{today:Number(sum)*.024,month:Number(sum)+520.8,quota:1500}) }
  if (path === '/api/settings' && req.method === 'GET') { const rows=db.prepare('SELECT key,value FROM settings').all(); return send(res,200,Object.fromEntries(rows.map(row=>[row.key,row.value]))) }
  if (path === '/api/settings' && req.method === 'PUT') { const input=await readBody(req); const stmt=db.prepare('INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value'); for(const [key,value] of Object.entries(input)) stmt.run(key,String(value)); return send(res,200,input) }
  return send(res, 404, {error:'not found'})
}

const types = {'.html':'text/html; charset=utf-8','.js':'text/javascript; charset=utf-8','.css':'text/css; charset=utf-8','.svg':'image/svg+xml','.png':'image/png'}
const server = createServer(async (req,res) => {
  try {
    const url = new URL(req.url, `http://${req.headers.host || 'localhost'}`)
    res.setHeader('Access-Control-Allow-Origin','*'); res.setHeader('Access-Control-Allow-Headers','Content-Type')
    if (req.method === 'OPTIONS') return send(res, 204, '')
    if (url.pathname.startsWith('/api/')) return await handleApi(req,res,url)
    let file = join(webDir, url.pathname === '/' ? 'index.html' : url.pathname)
    if (!existsSync(file)) file = join(webDir,'index.html')
    const body = await readFile(file); res.writeHead(200, {'Content-Type':types[extname(file)] || 'application/octet-stream', 'Cache-Control': 'no-cache'}); res.end(body)
  } catch (error) { console.error(error); send(res,500,{error:'internal server error'}) }
})
const host = process.env.LISTEN_HOST || '127.0.0.1', port = Number(process.env.PORT || 8788)
server.listen(port,host,() => console.log(`Relay Desk listening at http://${host}:${port}\nSQLite: ${join(dataDir,'emby-panel.db')}`))
process.on('SIGINT', () => { db.close(); server.close(() => process.exit(0)) })
