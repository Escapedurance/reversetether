/**
 * 生成发给电脑端 AI Agent 的提示词：
 * 引导 Agent 自动识别自身客户端与 MCP 配置位置，并安全接入当前「反向网络共享」本地服务。
 */
export function buildAgentMcpPrompt(origin: string): string {
  const baseUrl = (origin || 'http://127.0.0.1:8787').replace(/\/+$/, '');
  return [
    '请帮我自动识别当前电脑上的 AI Agent 客户端，并配置通过 MCP 连接本地「反向网络共享」服务：',
    '',
    '1. 自动识别环境与配置路径',
    '- 检测当前操作系统与我正在使用的 AI Agent（如 Claude Code、Cursor、Codex、Windsurf、Cline、Antigravity 等）。',
    '- 定位该 Agent 对应的 MCP 配置文件路径（如 ~/.claude.json、~/.cursor/mcp.json、~/.codex/config.toml 等），不要猜测或覆盖已有的其他 MCP 配置。',
    '',
    '2. 本地服务信息（动态读取自当前控制台）',
    `- 服务地址：${baseUrl}`,
    '- 常用接口：',
    '  - GET /api/state（读取运行状态、设备与实时流量）',
    '  - GET /api/devices（列出已连接安卓设备）',
    '  - POST /api/start / POST /api/stop（启停反向网络共享）',
    '  - POST /api/config（更新分流与端口配置）',
    '  - POST /api/diagnose（执行网络链路体检）',
    '  - GET /api/logs（查看运行日志）',
    '  - GET /api/hotspot（查看与控制无线热点状态）',
    '',
    '3. 安全与接入要求',
    `- 先探测 ${baseUrl}/api/state 确认本地服务可达；如返回 401，请提示我提供当前会话请求头 X-RVT-Token（切勿将令牌硬编码到仓库或日志中）。`,
    '- 若当前环境尚未安装专用 MCP Server，可按该 Agent 支持的 MCP 规范生成最小本地封装配置；修改任何配置文件前请先向我展示变更内容并确认。',
    '- 配置完成后，回报已识别的 Agent 类型、写入的配置路径，并验证一次只读状态查询。',
  ].join('\n');
}
