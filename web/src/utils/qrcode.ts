// 标准 ISO/IEC 18004 QR Code 编码器（Byte 模式，容错级别 M，支持 Version 1–10，最高 213 字节 UTF-8）。
// 零第三方依赖，用于把 Wi-Fi SSID / 密码在本地直接渲染为高清 SVG 二维码。

export interface QrMatrix {
  size: number;
  modules: boolean[][];
}

// 每个 Version (1..10) 在 ECC Level M 下的容量参数：[总数据码字, 每块 ECC 码字, 组1块数, 组1数据码字, 组2块数, 组2数据码字]
const VER_M: readonly (readonly [number, number, number, number, number, number])[] = [
  [0, 0, 0, 0, 0, 0], // placeholder for index 0
  [16, 10, 1, 16, 0, 0], // V1 (21x21)
  [28, 16, 1, 28, 0, 0], // V2 (25x25)
  [44, 26, 1, 44, 0, 0], // V3 (29x29)
  [64, 18, 2, 32, 0, 0], // V4 (33x33)
  [86, 24, 2, 43, 0, 0], // V5 (37x37)
  [108, 16, 4, 27, 0, 0], // V6 (41x41)
  [124, 18, 4, 31, 0, 0], // V7 (45x45)
  [154, 22, 2, 38, 2, 39], // V8 (49x49)
  [182, 22, 3, 36, 2, 37], // V9 (53x53)
  [216, 26, 4, 43, 1, 44], // V10 (57x57)
];

const ALIGN_POS: readonly (readonly number[])[] = [
  [],
  [],
  [6, 18],
  [6, 22],
  [6, 26],
  [6, 30],
  [6, 34],
  [6, 22, 38],
  [6, 24, 42],
  [6, 26, 46],
  [6, 28, 50],
];

// GF(256) with primitive polynomial 0x11d
const GF_EXP = new Uint8Array(512);
const GF_LOG = new Uint8Array(256);
(() => {
  let x = 1;
  for (let i = 0; i < 255; i++) {
    GF_EXP[i] = x;
    GF_LOG[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) {
    GF_EXP[i] = GF_EXP[i - 255];
  }
})();

function gfMul(a: number, b: number): number {
  if (a === 0 || b === 0) return 0;
  return GF_EXP[GF_LOG[a] + GF_LOG[b]];
}

function rsGenerator(degree: number): Uint8Array {
  let poly = new Uint8Array([1]);
  for (let i = 0; i < degree; i++) {
    const next = new Uint8Array(poly.length + 1);
    const factor = GF_EXP[i];
    for (let j = 0; j < poly.length; j++) {
      next[j] ^= poly[j];
      next[j + 1] ^= gfMul(poly[j], factor);
    }
    poly = next;
  }
  return poly;
}

function rsRemainder(data: Uint8Array, ecLen: number): Uint8Array {
  const gen = rsGenerator(ecLen);
  const rem = new Uint8Array(ecLen);
  for (let i = 0; i < data.length; i++) {
    const factor = data[i] ^ rem[0];
    rem.copyWithin(0, 1);
    rem[ecLen - 1] = 0;
    for (let j = 0; j < ecLen; j++) {
      rem[j] ^= gfMul(gen[j + 1], factor);
    }
  }
  return rem;
}

function appendBits(buf: number[], val: number, len: number): void {
  for (let i = len - 1; i >= 0; i--) {
    buf.push((val >>> i) & 1);
  }
}

function pickVersion(byteLen: number): number {
  for (let v = 1; v < VER_M.length; v++) {
    const capBits = VER_M[v][0] * 8;
    const countBits = v <= 9 ? 8 : 16;
    if (4 + countBits + byteLen * 8 <= capBits) return v;
  }
  throw new Error('二维码内容过长');
}

function encodeCodewords(bytes: Uint8Array, version: number): Uint8Array {
  const [totalData, ecLen, g1Blocks, g1Data, g2Blocks, g2Data] = VER_M[version];
  const bits: number[] = [];
  // Mode indicator: Byte = 0100
  appendBits(bits, 0b0100, 4);
  appendBits(bits, bytes.length, version <= 9 ? 8 : 16);
  for (let i = 0; i < bytes.length; i++) {
    appendBits(bits, bytes[i], 8);
  }
  const capBits = totalData * 8;
  const term = Math.min(4, capBits - bits.length);
  appendBits(bits, 0, term);
  while (bits.length % 8 !== 0) bits.push(0);

  const data = new Uint8Array(totalData);
  const writtenBytes = bits.length / 8;
  for (let i = 0; i < writtenBytes; i++) {
    let b = 0;
    for (let j = 0; j < 8; j++) b = (b << 1) | bits[i * 8 + j];
    data[i] = b;
  }
  let pad = 0xec;
  for (let i = writtenBytes; i < totalData; i++) {
    data[i] = pad;
    pad = pad === 0xec ? 0x11 : 0xec;
  }

  const dataBlocks: Uint8Array[] = [];
  const ecBlocks: Uint8Array[] = [];
  let offset = 0;
  for (let b = 0; b < g1Blocks; b++) {
    const blk = data.slice(offset, offset + g1Data);
    offset += g1Data;
    dataBlocks.push(blk);
    ecBlocks.push(rsRemainder(blk, ecLen));
  }
  for (let b = 0; b < g2Blocks; b++) {
    const blk = data.slice(offset, offset + g2Data);
    offset += g2Data;
    dataBlocks.push(blk);
    ecBlocks.push(rsRemainder(blk, ecLen));
  }

  const out: number[] = [];
  const maxData = Math.max(g1Data, g2Data);
  for (let i = 0; i < maxData; i++) {
    for (const blk of dataBlocks) {
      if (i < blk.length) out.push(blk[i]);
    }
  }
  for (let i = 0; i < ecLen; i++) {
    for (const blk of ecBlocks) out.push(blk[i]);
  }
  return new Uint8Array(out);
}

function drawFunctionPatterns(version: number): { modules: boolean[][]; isFunc: boolean[][] } {
  const size = version * 4 + 17;
  const modules: boolean[][] = Array.from({ length: size }, () => Array<boolean>(size).fill(false));
  const isFunc: boolean[][] = Array.from({ length: size }, () => Array<boolean>(size).fill(false));

  const setFn = (x: number, y: number, dark: boolean) => {
    if (x < 0 || y < 0 || x >= size || y >= size) return;
    modules[y][x] = dark;
    isFunc[y][x] = true;
  };

  // Timing patterns
  for (let i = 0; i < size; i++) {
    setFn(6, i, i % 2 === 0);
    setFn(i, 6, i % 2 === 0);
  }

  // Finder patterns + separators
  const drawFinder = (cx: number, cy: number) => {
    for (let dy = -4; dy <= 4; dy++) {
      for (let dx = -4; dx <= 4; dx++) {
        const dist = Math.max(Math.abs(dx), Math.abs(dy));
        setFn(cx + dx, cy + dy, dist !== 2 && dist !== 4);
      }
    }
  };
  drawFinder(3, 3);
  drawFinder(size - 4, 3);
  drawFinder(3, size - 4);

  // Alignment patterns
  const pos = ALIGN_POS[version];
  for (let i = 0; i < pos.length; i++) {
    for (let j = 0; j < pos.length; j++) {
      if ((i === 0 && j === 0) || (i === 0 && j === pos.length - 1) || (i === pos.length - 1 && j === 0)) {
        continue;
      }
      const cx = pos[i];
      const cy = pos[j];
      for (let dy = -2; dy <= 2; dy++) {
        for (let dx = -2; dx <= 2; dx++) {
          setFn(cx + dx, cy + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1);
        }
      }
    }
  }

  // Reserve format info areas + dark module
  for (let i = 0; i <= 8; i++) {
    if (i !== 6) {
      setFn(8, i, false);
      setFn(i, 8, false);
    }
  }
  for (let i = size - 8; i < size; i++) {
    setFn(8, i, false);
    setFn(i, 8, false);
  }
  setFn(8, size - 8, true);

  // Version info (version >= 7)
  if (version >= 7) {
    let rem = version;
    for (let i = 0; i < 12; i++) rem = (rem << 1) ^ ((rem >>> 11) * 0x1f25);
    const bits = (version << 12) | rem;
    for (let i = 0; i < 18; i++) {
      const dark = ((bits >>> i) & 1) !== 0;
      const a = size - 11 + (i % 3);
      const b = Math.floor(i / 3);
      setFn(a, b, dark);
      setFn(b, a, dark);
    }
  }

  return { modules, isFunc };
}

function drawCodewords(modules: boolean[][], isFunc: boolean[][], data: Uint8Array): void {
  const size = modules.length;
  let bitIdx = 0;
  const totalBits = data.length * 8;
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    const upward = ((right + 1) & 2) === 0;
    for (let vert = 0; vert < size; vert++) {
      const y = upward ? size - 1 - vert : vert;
      for (let j = 0; j < 2; j++) {
        const x = right - j;
        if (!isFunc[y][x]) {
          const dark = bitIdx < totalBits && ((data[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1) !== 0;
          modules[y][x] = dark;
          bitIdx++;
        }
      }
    }
  }
}

function drawFormatBits(modules: boolean[][], mask: number): void {
  const size = modules.length;
  // ECC Level M = 00
  const data = (0b00 << 3) | mask;
  let rem = data;
  for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537);
  const bits = ((data << 10) | rem) ^ 0x5412;

  for (let i = 0; i <= 5; i++) modules[i][8] = ((bits >>> i) & 1) !== 0;
  modules[7][8] = ((bits >>> 6) & 1) !== 0;
  modules[8][8] = ((bits >>> 7) & 1) !== 0;
  modules[8][7] = ((bits >>> 8) & 1) !== 0;
  for (let i = 9; i < 15; i++) modules[8][14 - i] = ((bits >>> i) & 1) !== 0;

  for (let i = 0; i < 8; i++) modules[8][size - 1 - i] = ((bits >>> i) & 1) !== 0;
  for (let i = 8; i < 15; i++) modules[size - 15 + i][8] = ((bits >>> i) & 1) !== 0;
  modules[size - 8][8] = true;
}

function maskBit(mask: number, x: number, y: number): boolean {
  switch (mask) {
    case 0: return (x + y) % 2 === 0;
    case 1: return y % 2 === 0;
    case 2: return x % 3 === 0;
    case 3: return (x + y) % 3 === 0;
    case 4: return (Math.floor(y / 2) + Math.floor(x / 3)) % 2 === 0;
    case 5: return ((x * y) % 2) + ((x * y) % 3) === 0;
    case 6: return (((x * y) % 2) + ((x * y) % 3)) % 2 === 0;
    default: return (((x + y) % 2) + ((x * y) % 3)) % 2 === 0;
  }
}

function penaltyScore(modules: boolean[][]): number {
  const size = modules.length;
  let score = 0;
  // Rule 1: adjacent runs >= 5
  for (let y = 0; y < size; y++) {
    let run = 1;
    for (let x = 1; x < size; x++) {
      if (modules[y][x] === modules[y][x - 1]) {
        run++;
        if (run === 5) score += 3;
        else if (run > 5) score += 1;
      } else {
        run = 1;
      }
    }
  }
  for (let x = 0; x < size; x++) {
    let run = 1;
    for (let y = 1; y < size; y++) {
      if (modules[y][x] === modules[y - 1][x]) {
        run++;
        if (run === 5) score += 3;
        else if (run > 5) score += 1;
      } else {
        run = 1;
      }
    }
  }
  // Rule 2: 2x2 blocks
  for (let y = 0; y < size - 1; y++) {
    for (let x = 0; x < size - 1; x++) {
      const c = modules[y][x];
      if (c === modules[y][x + 1] && c === modules[y + 1][x] && c === modules[y + 1][x + 1]) {
        score += 3;
      }
    }
  }
  // Rule 4: dark ratio balance
  let dark = 0;
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      if (modules[y][x]) dark++;
    }
  }
  const k = Math.floor(Math.abs(dark * 20 - size * size * 10) / (size * size));
  score += k * 10;
  return score;
}

export function encodeQR(text: string): QrMatrix {
  const bytes = new TextEncoder().encode(text);
  const version = pickVersion(bytes.length);
  const codewords = encodeCodewords(bytes, version);
  const { modules: base, isFunc } = drawFunctionPatterns(version);
  drawCodewords(base, isFunc, codewords);

  const size = base.length;
  let bestMask = 0;
  let bestScore = Infinity;
  let bestModules = base;

  for (let m = 0; m < 8; m++) {
    const candidate = base.map((row, y) =>
      row.map((val, x) => (isFunc[y][x] ? val : maskBit(m, x, y) ? !val : val)),
    );
    drawFormatBits(candidate, m);
    const sc = penaltyScore(candidate);
    if (sc < bestScore) {
      bestScore = sc;
      bestMask = m;
      bestModules = candidate;
    }
  }
  void bestMask;
  return { size, modules: bestModules };
}

function escapeWifiField(val: string): string {
  return val.replace(/([\\;,:"])/g, '\\$1');
}

/** 生成标准 iOS / Android 相机可识别的 Wi-Fi 扫码连接内容。 */
export function buildWifiQrPayload(ssid: string, password: string): string {
  const s = escapeWifiField(ssid);
  if (!password) {
    return `WIFI:T:nopass;S:${s};;`;
  }
  const p = escapeWifiField(password);
  return `WIFI:T:WPA;S:${s};P:${p};;`;
}
