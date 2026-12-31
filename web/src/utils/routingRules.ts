export type RuleAction = 'proxy' | 'direct';

export interface RoutingPreset {
  id: string;
  label: string;
  action: RuleAction;
  domains: string[];
}

export const ROUTING_PRESETS: RoutingPreset[] = [
  {
    id: 'ai',
    label: 'AI 服务',
    action: 'proxy',
    domains: ['openai.com', 'chatgpt.com', 'anthropic.com', 'claude.ai', 'gemini.google.com'],
  },
  {
    id: 'dev',
    label: '开发平台',
    action: 'proxy',
    domains: ['github.com', 'githubusercontent.com', 'npmjs.org', 'stackoverflow.com'],
  },
  {
    id: 'cn-apps',
    label: '国内常用',
    action: 'direct',
    domains: ['bilibili.com', 'xiaohongshu.com', 'taobao.com', 'jd.com', 'qq.com'],
  },
  {
    id: 'games',
    label: '游戏下载',
    action: 'direct',
    domains: ['steamcontent.com', 'epicgames.com', 'mihoyo.com', 'taptap.cn'],
  },
];

/** 规范化单条域名规则：去除协议前缀、路径、端口、前导通配符/点号并转为小写。 */
export function normalizeDomainRule(raw: string): string {
  let s = raw.trim().toLowerCase();
  if (!s) return '';
  s = s.replace(/^[a-z][a-z0-9+.-]*:\/\//, '');
  const slash = s.indexOf('/');
  if (slash >= 0) s = s.slice(0, slash);
  const query = s.indexOf('?');
  if (query >= 0) s = s.slice(0, query);
  const colon = s.indexOf(':');
  if (colon >= 0) s = s.slice(0, colon);
  s = s.replace(/^\*+\.?/, '').replace(/^\.+|\.+$/g, '');
  if (!s || /\s/.test(s) || !s.includes('.')) return '';
  if (!/^[a-z0-9.-]+$/.test(s)) return '';
  return s;
}

/** 将逗号/分号/空白分隔的域名文本解析为去重后的规范规则数组。 */
export function parseDomainRules(raw: string | undefined): string[] {
  if (!raw) return [];
  const seen = new Set<string>();
  const out: string[] = [];
  for (const token of raw.split(/[\s,;，；]+/)) {
    const norm = normalizeDomainRule(token);
    if (!norm || seen.has(norm)) continue;
    seen.add(norm);
    out.push(norm);
  }
  return out;
}

export function serializeDomainRules(rules: string[]): string {
  return rules.join(', ');
}

/** 批量添加规则到目标分组，并自动从对侧分组去重避免冲突。 */
export function applyAddDomainRules(
  directRaw: string,
  proxyRaw: string,
  input: string,
  action: RuleAction,
): { directDomains: string; proxyDomains: string; added: number } {
  const direct = parseDomainRules(directRaw);
  const proxy = parseDomainRules(proxyRaw);
  const incoming = parseDomainRules(input);
  if (incoming.length === 0) {
    return {
      directDomains: serializeDomainRules(direct),
      proxyDomains: serializeDomainRules(proxy),
      added: 0,
    };
  }

  const directSet = new Set(direct);
  const proxySet = new Set(proxy);
  let added = 0;

  for (const domain of incoming) {
    if (action === 'proxy') {
      directSet.delete(domain);
      if (!proxySet.has(domain)) {
        proxySet.add(domain);
        added += 1;
      }
    } else {
      proxySet.delete(domain);
      if (!directSet.has(domain)) {
        directSet.add(domain);
        added += 1;
      }
    }
  }

  return {
    directDomains: serializeDomainRules([...directSet]),
    proxyDomains: serializeDomainRules([...proxySet]),
    added,
  };
}

export function toggleRuleDirection(
  directRaw: string,
  proxyRaw: string,
  domain: string,
  from: RuleAction,
): { directDomains: string; proxyDomains: string } {
  const directSet = new Set(parseDomainRules(directRaw));
  const proxySet = new Set(parseDomainRules(proxyRaw));
  if (from === 'direct') {
    directSet.delete(domain);
    proxySet.add(domain);
  } else {
    proxySet.delete(domain);
    directSet.add(domain);
  }
  return {
    directDomains: serializeDomainRules([...directSet]),
    proxyDomains: serializeDomainRules([...proxySet]),
  };
}

export function removeDomainRule(raw: string, domain: string): string {
  return serializeDomainRules(parseDomainRules(raw).filter((d) => d !== domain));
}
