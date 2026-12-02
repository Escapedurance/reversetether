// 极简 WebSocket 客户端，只实现 CDP 需要的部分（文本帧 + 掩码）。
// 避免为一次验证引入 npm 依赖。
import net from 'node:net';
import crypto from 'node:crypto';
import { EventEmitter } from 'node:events';

export default class WebSocket extends EventEmitter {
  constructor(url) {
    super();
    // 浏览器风格的 onopen/onmessage/onerror 赋值方式，
    // EventEmitter 只认 on(event) 形式，这里桥接一层。
    Object.defineProperty(this, 'onopen', {
      set: (fn) => this.on('open', fn),
      get: () => this.listeners('open')[0],
      configurable: true,
    });
    Object.defineProperty(this, 'onmessage', {
      set: (fn) => this.on('message', fn),
      get: () => this.listeners('message')[0],
      configurable: true,
    });
    Object.defineProperty(this, 'onerror', {
      set: (fn) => this.on('error', fn),
      get: () => this.listeners('error')[0],
      configurable: true,
    });
    Object.defineProperty(this, 'onclose', {
      set: (fn) => this.on('close', fn),
      get: () => this.listeners('close')[0],
      configurable: true,
    });
    const u = new URL(url);
    this.buffer = Buffer.alloc(0);
    this.ready = false;

    // 延后一轮事件循环再建连，保证调用方有机会先注册 onopen/onmessage。
    setImmediate(() => this.connect(u));
  }

  connect(u) {
    this.sock = net.connect(Number(u.port), u.hostname);
    this.sock.on('connect', () => {
      const key = crypto.randomBytes(16).toString('base64');
      this.sock.write(
        `GET ${u.pathname}${u.search} HTTP/1.1\r\n` +
          `Host: ${u.host}\r\n` +
          `Upgrade: websocket\r\n` +
          `Connection: Upgrade\r\n` +
          `Sec-WebSocket-Key: ${key}\r\n` +
          `Sec-WebSocket-Version: 13\r\n\r\n`
      );
    });

    this.sock.on('data', (chunk) => {
      this.buffer = Buffer.concat([this.buffer, chunk]);
      if (!this.ready) {
        // 握手响应以 CRLFCRLF 结尾；注意可能是 \r\n 分隔但要按字节找。
        const idx = this.buffer.indexOf('\r\n\r\n');
        if (idx === -1) return;
        const head = this.buffer.subarray(0, idx).toString('latin1');
        this.buffer = this.buffer.subarray(idx + 4);
        if (!/101/.test(head)) {
          this.emit('error', new Error('websocket handshake failed: ' + head.split('\r\n')[0]));
          return;
        }
        this.ready = true;
        this.emit('open');
      }
      this.drain();
    });

    this.sock.on('error', (e) => this.emit('error', e));
    this.sock.on('close', () => this.emit('close'));
  }

  drain() {
    for (;;) {
      if (this.buffer.length < 2) return;
      const opcode = this.buffer[0] & 0x0f;
      const b1 = this.buffer[1];
      let len = b1 & 0x7f;
      let off = 2;
      if (len === 126) {
        if (this.buffer.length < 4) return;
        len = this.buffer.readUInt16BE(2);
        off = 4;
      } else if (len === 127) {
        if (this.buffer.length < 10) return;
        len = Number(this.buffer.readBigUInt64BE(2));
        off = 10;
      }
      if (this.buffer.length < off + len) return;
      const payload = this.buffer.subarray(off, off + len);
      this.buffer = this.buffer.subarray(off + len);
      if (opcode === 0x1) this.emit('message', payload.toString('utf8'));
    }
  }

  send(text) {
    const data = Buffer.from(text, 'utf8');
    const mask = crypto.randomBytes(4);
    let header;
    if (data.length < 126) {
      header = Buffer.from([0x81, 0x80 | data.length]);
    } else if (data.length < 65536) {
      header = Buffer.alloc(4);
      header[0] = 0x81;
      header[1] = 0x80 | 126;
      header.writeUInt16BE(data.length, 2);
    } else {
      header = Buffer.alloc(10);
      header[0] = 0x81;
      header[1] = 0x80 | 127;
      header.writeBigUInt64BE(BigInt(data.length), 2);
    }
    const masked = Buffer.alloc(data.length);
    for (let i = 0; i < data.length; i++) masked[i] = data[i] ^ mask[i % 4];
    this.sock.write(Buffer.concat([header, mask, masked]));
  }

  close() {
    try {
      this.sock.end();
    } catch {}
  }
}
