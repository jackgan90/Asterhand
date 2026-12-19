# 筛选退组前的会话

## 目标与范围

落实 [AST-UX-02](../../../assistant/requirements.md) 与[会话设计](../../../assistant/conversations.md)。接收方在本机查找旧共享话题，尤其是同一台设备再次加入后，需要分别查看退组前和当前的会话。沿用[节点组](../tailnet-node-groups/plan.md)的授权和存储，不迁移历史，不恢复远端访问，不按退出次数拆分旧记录。

## 设计与验收

- 在「会话 → 筛选」中并列提供「全部」「隐藏退组」「只看退组」，默认保持全部。收起筛选时显示生效的范围，旧话题标明「退组前」。保留设备、兼容的接收助手、搜索和未读条件，筛选不切换编辑目标或改动草稿。
- 接收端按原始配对与现有关系判定旧记录。先筛选再分页。「只看退组」只查本机，包含被移出、退组或重加前保存的共享记录。关闭聊天权限、暂时离线、角色归档都不改变成员关系。旧会话保持只读。
- 桌面和 [CLI/MCP](../../../automation/coverage.md) 使用同一判断。列表缓存区分查询条件，关系改变时刷新。顶部未读入口仍跨全部范围定位。
- 在首页按来源设备筛选，不要求先加载含该设备的旧话题页。同一设备的多次退组共用一个设备选项，显示已知设备名。只看退组时排除没有旧记录的无关设备，并保留已选设备，便于切换范围比较。

## 规模评估

浏览器用例 [chat-participants-browser.mjs](../../../../tests/chat-participants-browser.mjs) 超过 800 行。退组筛选复用同一桌面桥、页面资源、布局检查与双语窗口组合，独立的 `checkMembership` 覆盖鼠标、键盘和只读展示。保留共用场景设置，数据组合及迟到响应另放在[筛选测试](../../../../tests/chat-membership.test.mjs)。[会话列表](../../../../internal/quickinput/assets/chat-history-list.mjs)的工厂闭包统一持有请求代次、分页、筛选与显示状态，保留同一处更新，渲染和缓存仍由各自模块负责。中英文 JSON 是对称词表，前端词表模块由脚本生成。

## 验证与维护

- 运行 `go test -count=1 ./internal/conversation ./internal/app ./internal/automation`，覆盖撤权、退组、重加、新旧会话、跨页筛选和自动化权限与游标。
- 运行 `node --test "tests/chat-*.test.mjs"` 和 `pwsh -NoProfile -File scripts/check-i18n.ps1`。按[浏览器测试说明](../role-aware-conversations/plan.md)检查中英文宽窄窗口、筛选组合、返回全部、只读提示与阅读位置。
- 真实节点按[共享会话验收步骤](../../../testing/acceptance.md)验证。旧记录以本机保存的会话为限。
