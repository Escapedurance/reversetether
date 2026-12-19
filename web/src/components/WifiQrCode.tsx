import { memo, useMemo } from 'react';
import { buildWifiQrPayload, encodeQR } from '../utils/qrcode';

interface Props {
  ssid: string;
  password: string;
  size?: number;
}

export const WifiQrCode = memo(function WifiQrCode({ ssid, password, size = 188 }: Props) {
  const { viewSize, pathData, error } = useMemo(() => {
    if (!ssid) return { viewSize: 29, pathData: '', error: '请先设置热点名称' };
    try {
      const payload = buildWifiQrPayload(ssid, password);
      const qr = encodeQR(payload);
      const quiet = 3;
      const parts: string[] = [];
      for (let y = 0; y < qr.size; y++) {
        for (let x = 0; x < qr.size; x++) {
          if (qr.modules[y][x]) {
            parts.push(`M${x + quiet},${y + quiet}h1v1h-1z`);
          }
        }
      }
      return {
        viewSize: qr.size + quiet * 2,
        pathData: parts.join(''),
        error: '',
      };
    } catch (err) {
      return {
        viewSize: 29,
        pathData: '',
        error: err instanceof Error ? err.message : '生成二维码失败',
      };
    }
  }, [ssid, password]);

  if (error || !pathData) {
    return (
      <div className="qr-placeholder" style={{ width: size, height: size }}>
        <span>{error || '暂无二维码'}</span>
      </div>
    );
  }

  return (
    <div className="qr-frame" style={{ width: size, height: size }}>
      <svg
        viewBox={`0 0 ${viewSize} ${viewSize}`}
        width={size - 16}
        height={size - 16}
        role="img"
        aria-label={`Wi-Fi ${ssid} 扫码连接二维码`}
        shapeRendering="crispEdges"
      >
        <rect width={viewSize} height={viewSize} fill="#ffffff" />
        <path d={pathData} fill="#1c1917" />
      </svg>
    </div>
  );
});
