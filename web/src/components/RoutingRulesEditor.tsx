import { memo, useMemo, useState } from 'react';
import type { RouteMode } from '../types';
import {
  applyAddDomainRules,
  parseDomainRules,
  removeDomainRule,
  ROUTING_PRESETS,
  serializeDomainRules,
  toggleRuleDirection,
  type RoutingPreset,
  type RuleAction,
} from '../utils/routingRules';

interface Props {
  routeMode: RouteMode;
  directDomains: string;
  proxyDomains: string;
  onChange: (next: { directDomains: string; proxyDomains: string }) => void;
}

export const RoutingRulesEditor = memo(function RoutingRulesEditor({
  routeMode,
  directDomains,
  proxyDomains,
  onChange,
}: Props) {
  const [input, setInput] = useState('');
  const [action, setAction] = useState<RuleAction>(routeMode === 'direct' ? 'direct' : 'proxy');
  const [inputErr, setInputErr] = useState('');
  const [activeList, setActiveList] = useState<'all' | RuleAction>('all');

  const directList = useMemo(() => parseDomainRules(directDomains), [directDomains]);
  const proxyList = useMemo(() => parseDomainRules(proxyDomains), [proxyDomains]);

  const handleAdd = () => {
    const trimmed = input.trim();
    if (!trimmed) {
      setInputErr('请输入域名，如 openai.com 或 company.local');
      return;
    }
    const res = applyAddDomainRules(directDomains, proxyDomains, trimmed, action);
    if (res.added === 0 && parseDomainRules(trimmed).length === 0) {
      setInputErr('未识别到有效域名（示例：example.com，支持逗号或换行批量粘贴）');
      return;
    }
    setInputErr('');
    setInput('');
    onChange({ directDomains: res.directDomains, proxyDomains: res.proxyDomains });
  };

  const isPresetActive = (preset: RoutingPreset): boolean => {
    const target = preset.action === 'proxy' ? new Set(proxyList) : new Set(directList);
    return preset.domains.every((d) => target.has(d));
  };

  const handleTogglePreset = (preset: RoutingPreset) => {
    if (isPresetActive(preset)) {
      const removeSet = new Set(preset.domains);
      if (preset.action === 'proxy') {
        onChange({
          directDomains,
          proxyDomains: serializeDomainRules(proxyList.filter((d) => !removeSet.has(d))),
        });
      } else {
        onChange({
          directDomains: serializeDomainRules(directList.filter((d) => !removeSet.has(d))),
          proxyDomains,
        });
      }
      return;
    }
    const res = applyAddDomainRules(
      directDomains,
      proxyDomains,
      preset.domains.join(','),
      preset.action,
    );
    onChange({ directDomains: res.directDomains, proxyDomains: res.proxyDomains });
  };

  const handleSwitch = (domain: string, from: RuleAction) => {
    onChange(toggleRuleDirection(directDomains, proxyDomains, domain, from));
  };

  const handleRemove = (domain: string, from: RuleAction) => {
    if (from === 'direct') {
      onChange({ directDomains: removeDomainRule(directDomains, domain), proxyDomains });
    } else {
      onChange({ directDomains, proxyDomains: removeDomainRule(proxyDomains, domain) });
    }
  };

  const visibleRules = useMemo(() => {
    const rows: { domain: string; action: RuleAction }[] = [];
    if (activeList === 'all' || activeList === 'proxy') {
      for (const d of proxyList) rows.push({ domain: d, action: 'proxy' });
    }
    if (activeList === 'all' || activeList === 'direct') {
      for (const d of directList) rows.push({ domain: d, action: 'direct' });
    }
    return rows;
  }, [activeList, directList, proxyList]);

  return (
    <div className="routing-editor">
      <div className="routing-head">
        <div className="field">
          <span className="field-label">自定义分流规则</span>
          <span className="field-hint">
            按域名后缀匹配（代理规则优先于直连规则）；添加或修改后点击下方「保存设置」
          </span>
        </div>
        <div className="routing-counts">
          <span className="tag tag-lake">代理 {proxyList.length}</span>
          <span className="tag tag-ok">直连 {directList.length}</span>
        </div>
      </div>

      {routeMode === 'direct' && (
        <div className="routing-notice">
          当前为「纯直连」模式，代理规则暂不生效；切换回「智能分流」或「全局代理」后自动启用。
        </div>
      )}

      <div className="routing-add-row">
        <input
          type="text"
          className={`input routing-input mono${inputErr ? ' input-invalid' : ''}`}
          placeholder="输入域名（如 openai.com、github.com），支持逗号批量添加"
          value={input}
          onChange={(e) => {
            setInput(e.target.value);
            if (inputErr) setInputErr('');
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              handleAdd();
            }
          }}
        />
        <div className="segmented segmented-sm routing-action-seg" role="radiogroup" aria-label="规则动作">
          <button
            type="button"
            role="radio"
            aria-checked={action === 'proxy'}
            className={action === 'proxy' ? 'seg-btn seg-btn-active' : 'seg-btn'}
            onClick={() => setAction('proxy')}
          >
            走代理
          </button>
          <button
            type="button"
            role="radio"
            aria-checked={action === 'direct'}
            className={action === 'direct' ? 'seg-btn seg-btn-active' : 'seg-btn'}
            onClick={() => setAction('direct')}
          >
            直连
          </button>
        </div>
        <button type="button" className="btn btn-primary btn-sm" onClick={handleAdd}>
          添加规则
        </button>
      </div>
      {inputErr && (
        <span className="field-error" role="alert">
          {inputErr}
        </span>
      )}

      <div className="routing-presets">
        <span className="routing-presets-label">快捷规则组：</span>
        <div className="routing-preset-chips">
          {ROUTING_PRESETS.map((preset) => {
            const active = isPresetActive(preset);
            return (
              <button
                key={preset.id}
                type="button"
                className={`routing-preset-chip${active ? ' active' : ''}`}
                onClick={() => handleTogglePreset(preset)}
                title={`${preset.action === 'proxy' ? '代理' : '直连'}：${preset.domains.join(', ')}`}
              >
                <span>{active ? '✓ ' : '+ '}{preset.label}</span>
                <small>{preset.action === 'proxy' ? '代理' : '直连'}</small>
              </button>
            );
          })}
        </div>
      </div>

      <div className="routing-filter-row">
        <div className="segmented segmented-sm" role="tablist" aria-label="筛选规则">
          <button
            type="button"
            role="tab"
            aria-selected={activeList === 'all'}
            className={activeList === 'all' ? 'seg-btn seg-btn-active' : 'seg-btn'}
            onClick={() => setActiveList('all')}
          >
            全部 ({proxyList.length + directList.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeList === 'proxy'}
            className={activeList === 'proxy' ? 'seg-btn seg-btn-active' : 'seg-btn'}
            onClick={() => setActiveList('proxy')}
          >
            走代理 ({proxyList.length})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeList === 'direct'}
            className={activeList === 'direct' ? 'seg-btn seg-btn-active' : 'seg-btn'}
            onClick={() => setActiveList('direct')}
          >
            直连 ({directList.length})
          </button>
        </div>
        {(proxyList.length > 0 || directList.length > 0) && (
          <button
            type="button"
            className="btn-inline"
            onClick={() => {
              if (activeList === 'proxy') {
                onChange({ directDomains, proxyDomains: '' });
              } else if (activeList === 'direct') {
                onChange({ directDomains: '', proxyDomains });
              } else {
                onChange({ directDomains: '', proxyDomains: '' });
              }
            }}
          >
            清空{activeList === 'proxy' ? '代理' : activeList === 'direct' ? '直连' : '全部'}
          </button>
        )}
      </div>

      {visibleRules.length === 0 ? (
        <div className="routing-empty">
          暂无自定义规则。上方可直接输入域名添加，或点击「快捷规则组」一键选用。
        </div>
      ) : (
        <ul className="routing-rule-list" aria-label="已配置的域名分流规则">
          {visibleRules.map((item) => (
            <li key={`${item.action}:${item.domain}`} className="routing-rule-item">
              <span className={`tag ${item.action === 'proxy' ? 'tag-lake' : 'tag-ok'}`}>
                {item.action === 'proxy' ? '代理' : '直连'}
              </span>
              <span className="routing-rule-domain mono">{item.domain}</span>
              <div className="routing-rule-ops">
                <button
                  type="button"
                  className="btn-inline"
                  title={item.action === 'proxy' ? '切换为直连' : '切换为走代理'}
                  onClick={() => handleSwitch(item.domain, item.action)}
                >
                  改为{item.action === 'proxy' ? '直连' : '代理'}
                </button>
                <button
                  type="button"
                  className="routing-rule-del"
                  aria-label={`删除规则 ${item.domain}`}
                  onClick={() => handleRemove(item.domain, item.action)}
                >
                  ×
                </button>
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
});
