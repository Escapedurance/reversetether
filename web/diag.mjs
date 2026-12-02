// 诊断 WebView2 里的页面为什么白屏。
// 连上已经跑起来的 WebView2 调试端口，重新加载页面，收集控制台错误和异常。
import WebSocket from './ws-shim.mjs';

const list = await (await fetch('http://127.0.0.1:9333/json/list')).json();
const page = list.find((x) => x.type === 'page');
if (!page) {
  console.log('没有找到 page target');
  process.exit(1);
}

const ws = new WebSocket(page.webSocketDebuggerUrl);
await new Promise((res, rej) => { ws.onopen = res; ws.onerror = rej; });

let id = 0;
const pending = new Map();
const events = [];

ws.onmessage = (ev) => {
  const raw = typeof ev === 'string' ? ev : ev?.data;
  let msg;
  try { msg = JSON.parse(raw); } catch { return; }
  if (msg.id && pending.has(msg.id)) {
    const { resolve, reject } = pending.get(msg.id);
    pending.delete(msg.id);
    msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
    return;
  }
  // 收集各类错误事件
  if (msg.method === 'Runtime.exceptionThrown') {
    const d = msg.params.exceptionDetails;
    events.push('[异常] ' + (d.exception?.description || d.text));
  } else if (msg.method === 'Runtime.consoleAPICalled') {
    const lvl = msg.params.type;
    if (lvl === 'error' || lvl === 'warning') {
      const txt = (msg.params.args || []).map((a) => a.value ?? a.description ?? a.type).join(' ');
      events.push('[' + lvl + '] ' + txt);
    }
  } else if (msg.method === 'Log.entryAdded') {
    const e = msg.params.entry;
    if (e.level === 'error' || e.level === 'warning') {
      events.push('[log-' + e.level + '] ' + e.text + (e.url ? ' @ ' + e.url : ''));
    }
  } else if (msg.method === 'Network.loadingFailed') {
    events.push('[网络失败] ' + msg.params.errorText + ' type=' + msg.params.type);
  }
};

const send = (method, params = {}) => new Promise((resolve, reject) => {
  const i = ++id;
  pending.set(i, { resolve, reject });
  ws.send(JSON.stringify({ id: i, method, params }));
});

await send('Runtime.enable');
await send('Log.enable');
await send('Network.enable');
await send('Page.enable');

console.log('=== 重新加载页面 ===');
await send('Page.reload', { ignoreCache: true });
await new Promise((r) => setTimeout(r, 5000));

const expr = `(() => {
  const root = document.getElementById('root');
  return JSON.stringify({
    readyState: document.readyState,
    url: location.href,
    bodyLen: document.body ? document.body.innerHTML.length : -1,
    rootExists: !!root,
    rootChildren: root ? root.childNodes.length : -1,
    rootHtmlHead: root ? root.innerHTML.slice(0, 200) : '',
    scripts: [...document.scripts].map(s => s.src).filter(Boolean),
    styles: [...document.styleSheets].length,
  });
})()`;

const r = await send('Runtime.evaluate', { expression: expr, returnByValue: true });
console.log('=== DOM 状态 ===');
console.log(r.result.value);

console.log('=== 错误事件 (' + events.length + ') ===');
for (const e of events.slice(0, 30)) console.log(e);

process.exit(0);
