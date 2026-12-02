// CDP 驱动的界面验证脚本：截图 + 断言关键元素渲染。
//
// 用法: node cdp-check.mjs <url> <outPng> [width] [height]
import { writeFileSync } from 'node:fs';
import WebSocket from './ws-shim.mjs';

const url = process.argv[2] ?? 'http://127.0.0.1:8792/';
const out = process.argv[3] ?? 'ui.png';
// 默认按真实窗口尺寸 1120x780 取图，避免用 1280x960 掩盖首屏溢出。
const viewportWidth = Number(process.argv[4] ?? 1120);
const viewportHeight = Number(process.argv[5] ?? 780);

async function cdp() {
  const list = await (await fetch('http://127.0.0.1:9335/json/list')).json();
  let target = list.find((t) => t.type === 'page');
  if (!target) {
    target = await (await fetch('http://127.0.0.1:9335/json/new?about:blank')).json();
  }
  const ws = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((res, rej) => {
    ws.onopen = res;
    ws.onerror = rej;
  });

  let id = 0;
  const pending = new Map();
  ws.onmessage = (ev) => {
    // shim 直接传字符串，浏览器原生实现传 {data}，两种都兼容。
    const raw = typeof ev === 'string' ? ev : ev?.data;
    const msg = JSON.parse(raw);
    if (msg.id && pending.has(msg.id)) {
      const { resolve, reject } = pending.get(msg.id);
      pending.delete(msg.id);
      msg.error ? reject(new Error(JSON.stringify(msg.error))) : resolve(msg.result);
    }
  };
  const send = (method, params = {}) =>
    new Promise((resolve, reject) => {
      const mid = ++id;
      pending.set(mid, { resolve, reject });
      ws.send(JSON.stringify({ id: mid, method, params }));
    });
  return { ws, send };
}

const { ws, send } = await cdp();

await send('Page.enable');
await send('Runtime.enable');
await send('Emulation.setDeviceMetricsOverride', {
  width: viewportWidth,
  height: viewportHeight,
  deviceScaleFactor: 1,
  mobile: false,
});

await send('Page.navigate', { url });
await new Promise((r) => setTimeout(r, 4000));

// 断言关键元素确实渲染出来了，而不是空壳。
const probe = await send('Runtime.evaluate', {
  expression: `(() => {
    const text = document.body.innerText;
    const root = document.getElementById('root');
    const de = document.documentElement;
    return JSON.stringify({
      hasRoot: !!root && root.children.length > 0,
      rootChildren: root ? root.children.length : 0,
      textLen: text.length,
      text: text.slice(0, 1400),
      buttons: Array.from(document.querySelectorAll('button')).map(b => b.innerText.trim()).filter(Boolean),
      hasChartSvg: document.querySelectorAll('svg').length,
      headings: Array.from(document.querySelectorAll('h1,h2,h3')).map(h => h.innerText.trim()),
      pageHeight: de.scrollHeight,
      viewHeight: window.innerHeight,
      overflow: de.scrollHeight - window.innerHeight,
    });
  })()`,
  returnByValue: true,
});

const info = JSON.parse(probe.result.value);
console.log('--- 渲染断言 ---');
console.log('root 子节点数:', info.rootChildren);
console.log('正文长度:', info.textLen);
console.log('SVG 图表数:', info.hasChartSvg);
console.log('标题:', JSON.stringify(info.headings));
console.log('按钮:', JSON.stringify(info.buttons));
console.log(
  `页面高度: ${info.pageHeight}px / 可视 ${info.viewHeight}px → 溢出 ${info.overflow}px`,
);
console.log('--- 正文片段 ---');
console.log(info.text);

// 可选第 6 个参数：expand-logs —— 展开日志面板后再截图。
const expandLogs = process.argv[6] === 'expand-logs';

if (expandLogs) {
  await send('Runtime.evaluate', {
    expression: `(() => {
      const btn = Array.from(document.querySelectorAll('button')).find(b => b.innerText.trim() === '展开');
      if (btn) btn.click();
      return !!btn;
    })()`,
    returnByValue: true,
  });
  await new Promise((r) => setTimeout(r, 600));
}

const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: true });
writeFileSync(out, Buffer.from(shot.data, 'base64'));
console.log('--- 截图已保存:', out);

ws.close();
process.exit(info.rootChildren > 0 ? 0 : 1);
