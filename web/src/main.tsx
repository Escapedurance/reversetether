import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import App from './App';
import './tokens.css';
import './styles.css';
import './design-system.css';

const el = document.getElementById('root');
if (!el) {
  throw new Error('找不到 #root 挂载点');
}

createRoot(el).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
