import { memo } from 'react';

export type ToastTone = 'ok' | 'info' | 'err';

export interface ToastItem {
  id: number;
  tone: ToastTone;
  text: string;
}

interface Props {
  items: ToastItem[];
  onDismiss: (id: number) => void;
}

export const ToastStack = memo(function ToastStack({ items, onDismiss }: Props) {
  if (items.length === 0) return null;
  return (
    <div className="toast-stack" role="region" aria-label="操作提示" aria-live="polite">
      {items.map((item) => (
        <div
          key={item.id}
          className={`toast-item toast-${item.tone}`}
          role={item.tone === 'err' ? 'alert' : 'status'}
        >
          <span className="toast-dot" aria-hidden="true" />
          <span className="toast-text">{item.text}</span>
          <button
            type="button"
            className="toast-close"
            onClick={() => onDismiss(item.id)}
            aria-label="关闭提示"
          >
            ×
          </button>
        </div>
      ))}
    </div>
  );
});
