// 通过 CDP 把 WebView2 当前画面截下来，判断是真的白屏还是渲染正常。
import WebSocket from './ws-shim.mjs';
import fs from 'node:fs';

const list = await (await fetch('http://127.0.0.1:9333/json/list')).json();
const page = list.find((x) => x.type === 'page');
const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

let id = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const raw = typeof ev === 'string' ? ev : ev?.data;
  const msg = JSON.parse(raw);
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
  }
};
const send = (method, params = {}) => new Promise((resolve, reject) => {
  const i = ++id;
  pending.set(i, { resolve, reject });
  ws.send(JSON.stringify({ id: i, method, params }));
});

const r = await send('Page.captureScreenshot', { format: 'png' });
const buf = Buffer.from(r.data, 'base64');
const out = 'C:\\Users\\xuany\\webview-shot.png';
fs.writeFileSync(out, buf);
console.log('已保存:', out, buf.length, 'bytes');
process.exit(0);
