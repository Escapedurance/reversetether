// 验证 SSE 推送链路：页面里另开一个 EventSource，统计 4 秒内收到的命名事件数量。
import { writeFileSync } from 'node:fs';
import WebSocket from './ws-shim.mjs';

const url = process.argv[2] ?? 'http://127.0.0.1:8787/';
const out = process.argv[3] ?? 'sse-check.png';

const list = await (await fetch('http://127.0.0.1:9335/json/list')).json();
let target = list.find((t) => t.type === 'page');
if (!target) {
  target = await (await fetch('http://127.0.0.1:9335/json/new?about:blank')).json();
}
const ws = new WebSocket(target.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

let id = 0;
const pending = new Map();
ws.onmessage = (ev) => {
  const raw = typeof ev === 'string' ? ev : ev?.data;
  let msg;
  try { msg = JSON.parse(raw); } catch { return; }
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
  }
};
const send = (method, params = {}) => new Promise((resolve, reject) => {
  const mid = ++id;
  pending.set(mid, { resolve, reject });
  ws.send(JSON.stringify({ id: mid, method, params }));
});

await send('Page.enable');
await send('Runtime.enable');
await send('Network.enable');
await send('Network.setCacheDisabled', { cacheDisabled: true });
await send('Page.navigate', { url });
await new Promise((r) => setTimeout(r, 2500));

const probe = await send('Runtime.evaluate', {
  awaitPromise: true,
  returnByValue: true,
  expression: `new Promise((res) => {
    const es = new EventSource('/api/events');
    let st = 0, lg = 0;
    es.addEventListener('state', () => { st++; });
    es.addEventListener('log', () => { lg++; });
    es.onmessage = () => { lg += 1000; };
    setTimeout(() => { es.close(); res({ state: st, log: lg }); }, 4000);
  })`,
});
console.log('SSE_EVENTS: ' + JSON.stringify(probe.result?.value));

const text = await send('Runtime.evaluate', { expression: 'document.body.innerText', returnByValue: true });
const body = text.result?.value ?? '';
const hasDevice = /24129PN74C|fcde0735/.test(body);
const empty = /未检测到已连接的安卓设备/.test(body);
console.log(`UI: 显示设备=${hasDevice} 显示未检测到=${empty}`);

const shot = await send('Page.captureScreenshot', { format: 'png' });
writeFileSync(out, Buffer.from(shot.data, 'base64'));
console.log('SHOT: ' + out);
ws.close();
