# Web 设计

[快捷输入文件控件](../../internal/quickinput/assets/chat-files.mjs)在现有编辑器内复用草稿和附件顺序。文件按钮始终保留原件，图片按钮沿用原图片解码。拖放或粘贴时按图片扩展名分流。下载由用户选择目标，再逐块写入，完成才关闭写入流，失败或取消中止写入。切换节点和释放页面时取消原传输，迟到回执不能触发后续提交。详见[通用文件附件](../assistant/conversations.md#通用文件附件)。

[本地录屏](../development/features/screen-recording/plan.md)复用取景、窗口预选、框选和缩放。选区工具栏切换到录制配置，启动后撤掉冻结画面，缩为独立的可拖动控制栏。结束后仅在受限页面预览这一轮的结果，系统对话框由本机宿主处理。

[截图交互](screen-capture.md)将取景、查看器和桌面贴图的出口统一为复制、保存、钉图或向指定草稿添加副本。编辑文档保存源像素坐标和可撤销操作，显示变换独立于导出。浏览器设置仅改变本节点偏好，快捷输入的受限桥按用户动作发起请求。手势和中文组词由当前编辑器优先处理。

快捷输入的[历史缓存](../assistant/conversations.md#窗口内历史缓存)只保留当前页面的数据。恢复时用同一消息渲染器显示原话题，再根据最新内容更新。绘制只合成展示消息并维护滚动、焦点和按钮。窗口和话题状态控制结果及审批轮询，正式历史和回执驱动临时气泡核对。列表按目标复用匹配范围内的摘要，重新读取各自的首页；缩略图复用已解码成功的图片数据，查看原图仍按原目标读取。

成员入站权限由执行节点管理。聊天关闭时清除执行和远程审批，执行关闭时清除远程审批。只在用户主动开启执行时预选远程审批。打开设置、刷新状态或升级不会改变既有授权。

在 B 的设备互联页选中 A，开启“聊天、记忆和工具”时先确认本机可执行的操作和默认允许从 A 审批的范围。确认后，执行权限下显示“允许从这台设备审批”，可以单独关闭。`POST /api/peers` 将 `allow_chat`、`allow_execute` 和 `allow_approve` 与当前修订一起保存。缺少审批字段的既有成员关系默认关闭。此处只管理授权，具体决定在桌面会话中作出。

[待审批列表](../../internal/quickinput/assets/chat-attention.mjs)合并本机操作和本机发起的、对方允许审批的操作。点选导航至明确的设备、角色和会话，保留原草稿。打开获准的远程会话时，在输入框上方复用[审批卡](../../internal/quickinput/assets/chat-approval.mjs)显示目标设备、原因和命令预览，提供“仅本次”和“不允许”。本机仍可按本机策略使用更多授权选项。切换和隐藏时清除远端卡片，断线不重试决定。详情见[节点设计](../node/design.md)。

开发组的编程协作者设置只显示 Worker 相关选项，快捷键与调用方 MCP 管理保持隐藏。启用 Worker 前，页面按本次返回的节点列表请求确认，取消时还原开关。确认时发送顶层策略的 `expected_revision` 和 `confirmed_nodes`。服务端在策略锁内复核，修订冲突返回 409，页面重读配置并重新请求确认。许可不随入组操作或其他节点配置传播。

## 设备管理主页

SSE refresh 触发 refreshPeers，并行读取 /api/group 和缓存成员，首页顶部的待批横幅显示申请节点名、地址和短指纹。实时探测只补在线状态、信息、时间和错误，名称和地址纳入缓存签名。

[设备控制器](../../web/node-controller.mjs)从本机 `/api/info` 和 `/api/peers` 读取设备状态，保留选中的节点 ID。切换 Tailscale 通过 `/api/network/switch` 单独提交，不覆盖名称或模型。开发实例使用预设回环清单。用户在对端详情中设置入站权限或移出成员，改权和移出都附带当前成员关系修订，冲突后重新读取。设备行的 `info.allow_chat` 和 `info.allow_execute` 来自对方，作为单独的只读说明展示。离线时仅显示有标注的缓存记录，未取得对方权限时不做推断。成员关系和授权接口始终在本机 Web 的登录、Origin 和 CSRF 检查之后执行。

[节点组向导](../../web/node-group.mjs)负责创建、发现与申请。关闭保留申请，显式取消才撤回。SSE 确认入组或拒绝时立即解除操作限制，原申请的迟到回包不再刷新页面。普通未入组刷新保留正在提交的申请，提交失败时向导显示错误并允许重试。拒绝时关闭向导，让本机卡片的提示可见。本机卡片按未入组、申请中、已入组显示，编辑时保留输入与焦点。退组和移出成员需确认。

## 命令完成卡片

命令编辑器通过 `notify_on_completion` 保存默认开启的通知开关，并将其纳入草稿、保存点比较和放弃修改。通知窗口独立于浏览器、快捷键和聊天窗口，使用节点保存的双主题和语言。主进程管理队列、计时与点击身份，Windows 宿主仅显示有界快照；详细布局、交互及异常行为见[本地命令完成通知](completion-notifications.md)。日志窗口接收可选 `run_id`，固定选择通知对应实例，自动刷新不切回最新运行。

## 人类与 agent 入口共享

HTTP、原生桥和 CLI/MCP 共用命令注册、执行、会话和设置服务。Web 页面沿用原有控件和交互。外部调用需要操作窗口内的未保存内容时，通过[编辑器接口](../automation/draft-handoff.md)读取或更改对应的普通字段。

当前实现为 HTML/CSS/原生 ES module 内嵌 Go，无前端构建运行依赖。文末“持续聊天面板”定义快捷输入中的会话展示，源码已接入。

## 本地快捷命令入口

命令列表默认不显示复选框、选择工具栏和批量结果；“新建”带加号，与“管理”同列使用普通描边样式；点击“管理”后显示批量控件，按钮改为高亮的“完成”，退出后恢复普通描边。刷新移至搜索框右侧，使用带本地化悬停标题和无障碍名称的图标按钮；读取目录期间禁用控件并标记刷新按钮忙碌，成功或失败后恢复，避免重复刷新或在迟到目录返回前修改草稿。完成或关闭命令窗口后退出管理、清空勾选；提交期间禁止切换。管理状态由 `command-selection.mjs` 持有，语言切换和后台刷新保留模式，退出不改编辑草稿或未知删除请求的身份；批量结果随管理模式隐藏，再进入时仍可查看。管理按钮只控制界面显示，CLI/MCP 沿用已有批量操作。命令列表的复选集合与编辑对象分离，搜索只影响显示；全选覆盖已加载完整目录并显示总数。确认后固定对象修订与操作身份，按最多 32 项顺序调用 `POST /api/local-commands/delete-batch`。接口在原同源认证、Origin/CSRF 后仅适配公共 `commands.delete`，逐项返回收据；部分失败不回滚成功项。传输失败停止后续块，未知项显式重试使用原身份。成功项从目录和选择移除，不显示逐项成功提示；结果区只显示失败、未提交或待确认项，全部成功时隐藏。只有删除当前编辑对象才清空表单；其余草稿、历史、语言切换及后台刷新不丢选择。实现及验证见[批量删除计划](../development/features/batch-delete-local-commands/plan.md)。

[脚本图编辑器](../executors/script-graphs.md)作为命令表单的独立组件，使用原生 ES module、HTML 节点及 SVG 连线；图模型负责前端结构校验，后端重复校验为权威。运行中禁止修改，所有命令统一为图；Start/End 没有脚本属性。日志窗口用“全部 / 运行中 / 自选”三段切换管理合并、运行节点自动分屏和固定多选；单屏控制器独立读取、分页和跟随，解码编码为窗口级设置；窗口控制器刷新运行状态并限制请求并发。节点状态样式由稳定状态映射产生，显示模型不参与进程调度；保留现有受限 IPC 和国际化行为。

Web 的本地命令管理使用独立模块和同源认证 API，快捷输入命令列表使用独立搜索/视图模块与窄 IPC，不复用聊天提交。路径、参数与凭据不由快捷输入页面提供；页面只能选择已注册 ID 和修订。配置入口支持主进程构造的固定本机深链接。行为与数据权威见[本地命令设计](../executors/local-commands.md)。

命令列表只处理上下方向键，不截获 Esc，也不维护独立的 Esc 收起状态。非输入法组合时 Esc 统一由编辑器提交当前草稿后发送原生隐藏请求，适用于 `/`、匹配列表及无匹配空态；隐藏/呼出通过窗口可见性更新列表，查询继续保留，见[命令模式 Esc 计划](../development/features/command-mode-escape-hide/plan.md)。

编辑器统一处理显示与焦点恢复：先更新命令面板可见性及其期望高度，再启动布局观察并同步测量；隐藏时先停止布局观察、取消待执行布局帧，再隐藏命令面板。命令模块保留初始化和命令响应订阅，显示状态通过编辑器显式传入，避免同一消息的不同订阅顺序产生临时小窗口。缓存内容、工作区和 DPI 未变时重新呼出保留原高度；真实内容或环境变化继续按当前条件布局。

### 脚本图编辑器交互

保存时，前端检查脚本图的布局、节点、连线和步骤超时。校验错误只在画布的 `.graph-error` 显示，继续编辑图后清除。服务端返回的图错误由 `#commands-status` 显示一次。两类图错误都不展开「属性与选项」。命令名或命令总超时无效时展开该面板。从其他工作区关窗并选择保存时，校验失败会返回命令页，通知中保留具体的本地化错误。

编辑历史使用独立 `graph-history.mjs` 保存操作前后草稿快照，最多 100 步及 16 MiB 估算数据量；操作标签使用词表键。超过容量裁剪最早记录，单步超过容量清空历史并提示。当前草稿和进行中的操作单独持有。删除节点及所有关联边为一步，拖动和按住方向键分别按手势合并，属性按同一字段输入会话合并，参数增删和选文件为离散操作。取消拖动回到起点，无变化操作保留 redo；有效新修改才清除 redo。历史不写盘、不包含命令顶层属性、运行记录或视图操作；选择随操作恢复，不独立入栈。

Ctrl+Z、Ctrl+Y / Ctrl+Shift+Z 只在图编辑器的非输入区域处理；文本、数字输入和原地改名优先原生撤销，IME 组合期间不处理图快捷键。工具栏提供带操作名称和快捷键提示的按钮，锁定时禁用；恢复强制回填属性与并行数，允许恢复未连通或未填完的草稿，不运行完整保存校验。语言、全屏及运行状态刷新保留历史。关闭、切换、主动重载在既有放弃修改确认后建立新历史起点。

添加步骤后选中状态和键盘焦点一起移到新节点。右键菜单执行添加并移除菜单后，不把焦点留给页面；工具栏添加和双击空白处同样可立即通过 Ctrl+Z、Delete 或方向键操作新节点。新增及历史恢复时的程序化节点聚焦使用 `preventScroll`，避免边缘节点触发浏览器隐式滚动画布，保持原有平移、缩放与坐标换算。

保存读取只校验并归一化提交副本，保留草稿坐标和画面；成功后更新保存基线与服务端修订，保留历史，失败或冲突不改历史。整个命令表单按当前内容与保存基线比较脏状态，图使用相同序列化规则，撤销不自动写盘。异步选文件核对编辑会话、请求与目标身份，区分文件选择临时锁和运行锁，拒绝过期结果。实现范围与验证见[编辑历史计划](../development/features/graph-edit-history/plan.md)。

保存基线分别保存本次提交值和服务端确认值。节点名称去空格、路径规范化、别名去重后，逐字段接受这两种已确认形式及其组合；不会因为只撤销其中一个字段而误报未保存。草稿和历史保留原始输入，比较逻辑不复制后端路径规范化算法；新增模块必须进入 `web/embed.go` 清单并通过实际模块依赖闭包检查。

编辑器分五个模块：`graph-history.mjs` 管理有界操作快照；`graph-editor.mjs` 持有图数据副本、选中状态和锁定状态，通过 `load`、`read`、`comparison`、`finishEditing`、`setLocked`、`cancelInteraction`、`relocalize` 与命令表单协作；`graph-canvas.mjs` 绘制步骤卡片和 SVG 连线，处理视图变换与指针手势；`graph-inspector.mjs` 是右侧属性面板；`graph-menu.mjs` 是右键菜单。所有修改都在编辑器内存副本上进行，保存时仍由 `read()` 经 `graphIssue` 校验后整体提交，图数据格式与后端校验不变（WEB-GRAPH-10）。

- **视图**：画布内容通过 `translate + scale` 变换，图坐标与屏幕坐标互相换算；缩放范围 40%—200%，Ctrl+滚轮以指针为中心缩放，普通滚轮仍滚动对话框，空白处左键或中键拖动平移。加载命令和点击“适应视图”时按全部步骤的包围盒缩放并居中。全屏编辑只改变容器布局，Esc 在全屏时被编辑器消费，不触发对话框关闭。
- **步骤**：卡片显示名称和脚本文件名（未设置时警示），开始/结束为胶囊形且只有一侧端口。拖动卡片移动位置，编辑时可以拖到原点的上方或左侧（-8000—8000）；`read()` 先在副本上完成步骤超时、布局跨度和图结构校验，全部通过后只在提交副本中把整体布局平移回后端要求的 0—8000（只平移、不压缩间距），草稿与视图保持不变；任一轴跨度超过 8000 时拒绝保存并提示，校验失败时草稿坐标和视图都保持不变。当前命令保存成功更新保存基线和修订，保留草稿、历史、视图、缩放和选中，打开或切换命令时才加载并自动适应视图。方向键微调；双击或 F2 原地改名，Enter 确认、Esc 取消。
- **连线**：从输出端口按下拖出临时曲线，悬停的步骤按 `edgeIssue` 结果标为可连或不可连，松开时在可连目标上建立连线；连线有加宽的透明命中区，点击选中，Delete 或右键删除。
- **右键菜单**：空白处提供“添加步骤”“适应视图”；脚本步骤提供“重命名”“选择脚本…”“删除步骤”；连线提供“删除连线”。菜单可用键盘 Esc 关闭，点击外部关闭。
- **属性面板**：选中脚本步骤时显示名称、脚本路径与浏览，工作目录、步骤超时、固定参数位于“更多设置”；切换步骤时“更多设置”保持用户上次的展开或收起状态，已经填写这些设置的步骤始终展开；未选中或选中开始/结束时显示操作提示。输入框在语言切换时保留值、焦点和选区。
- **锁定**：运行中所有修改入口（菜单项、端口、拖动、删除、改名、属性面板）禁用，平移、缩放、选中与查看保留。
- **手势生命周期**：步骤卡片在重新加载同 ID 的图后复用，所有事件按节点 ID 从当前图取数据，不保留首次创建时的节点对象。拖动步骤、拖线和原地改名都登记取消函数；进入锁定（仅在未锁定变为锁定时；运行中每秒的状态刷新重复设置锁定不会打断允许的平移）、加载另一份图、关闭命令对话框或页面会话结束时统一取消，`pointercancel` 同样取消；移动步骤还恢复拖动前的坐标，不提交半次操作；提交连线和移动前再次确认未锁定且仍是同一份图。原地改名在输入法组合期间（`compositionstart`—`compositionend`、`isComposing` 或 keyCode 229）不处理 Enter/Esc，组合结束后的 Enter 确认、Esc 取消。

### 托管命令和日志窗口

日志读取器分别维护读取在途和界面加载状态：已有内容的自动补读保持串行，不禁用工具栏；初次加载、主动翻页和编码切换才显示加载并防重复。用户主动操作可以替代自动补读，旧代次响应不能覆盖新选择。工具栏仅在文字或实际可用状态变化时更新，避免自动轮询引起按钮闪烁或焦点丢失，见[日志工具栏稳定性计划](../development/features/log-toolbar-refresh-stability/plan.md)。

日志窗口的打开先确认原生窗口显示，浏览器和页面异步初始化；关闭后有界复用，隐藏暂停刷新，初始化错误保留可见反馈并支持显式重建。快捷输入通过原生层采集点击时的屏幕提示，首次打开及已有窗口再次打开均优先位于该屏工作区。自动列表刷新保留操作错误，下一次主动操作开始时清除。具体生命周期、资源上限和定位契约见[托管命令设计](../executors/managed-local-commands.md#日志读取与窗口)。

注册表单统一使用图编辑器，默认开始→脚本→结束，新增 allow_concurrent（开关样式）；不显示类型、终端和复制单脚本入口。命令卡片只显示名称、状态图标与说明/别名；选中命令后编辑区顶部的运行状态条显示状态、查看日志和停止全部，停止全部绑定点击时实例集合。日志选择器按实例分组，本次合并与节点日志均可跨实例分屏，最多八屏；摘要与逐实例节点状态分开读取，避免过大消息。新实例不重置其他分屏，下一轮使旧实例缓存失效。

快捷面板命令行首以状态图标区分运行中、成功、失败、中断，第二行显示说明，失败时显示简短原因；查看日志与停止为带悬停文字的图标按钮，打开本机 Web 首页的浏览器图标常驻两种视图的标题栏，命令报错仍能打开对应命令。工具栏提示“↑↓ 选择 · Enter 执行”；命令模式下聊天操作行在空闲时隐藏。

日志窗口的 36px 标题栏左侧显示命令名、状态徽章和耗时，中部拖动或双击切换最大化，右侧依次是停止全部执行、编码菜单、分隔线和窗口控件。开始与结束时间放入悬停提示，退出码和原因仅在失败时显示。分屏标题只显示步骤名（多次运行同屏时附“第 N 次”）和状态色条；分屏底部不显示字节位置、跟随状态和分页按钮，改为页首“更早的输出”、页尾“后续输出”和暂停跟随时浮出的“回到最新”，均调用日志读取器原有的 previous / next / latest 导航。

日志使用独立非提权 UI 宿主的顶层窗口，继承主题、字体、语言与应用图标，提供系统窗口入口、大小调整和多命令窗口；Windows 首个后端为 WebView2 与任务栏，其他平台的渲染器和系统窗口行为由对应宿主实现。每条命令只开一个窗口，重复打开激活已有窗口；关闭只释放查看资源。正文按 run ID/游标分块读取、增量解码并以纯文本显示，大日志按需渲染，保留历史可达性和滚动位置；主题/语言变化不重置日志、选区或跟随状态。停止操作绑定当前执行 ID，等待权威状态，超时与中断后继续可读日志。

日志宿主不持有节点凭据和进程执行权威；受限 IPC 承载读取、停止及窗口管理，Web 管理操作复用本机会话与 Origin/CSRF。日志帧和在途请求有界，不能使停止请求饥饿。完整契约和故障恢复见[托管命令设计](../executors/managed-local-commands.md)。

公共日志页面只调用注入的 send/subscribe bridge，不直接访问 WebView2 API；原生窗口、UI 线程、激活/DPI 与传输介质通过窄宿主接口隔离。表单根据后端能力显示受支持脚本文件过滤规则，不按 Windows/macOS/Linux 名称硬编码业务流程。替身 bridge 和不同平台能力组合使用同一 UI 契约测试；具体平台原生窗口验证独立进行。

## 维护性重构的职责边界

[轮次时间线](../../web/workers-timeline.mjs)按协作者实例保存筛选、已加载页面、展开集合和请求序号。筛选切换时更新查询代次，加载更早轮次时同时核对游标。[单轮详情](../../web/workers-turn-detail.mjs)按轮次合并并发读取，分别保留提示词与回答的续读位置。[日志](../../web/workers-turn-logs.mjs)按序号追加，读取更新前已在底部时才跟随滚动。[轮次视图](../../web/workers-turn-view.mjs)复用行与详情节点，[概要](../../web/workers-summary.mjs)单独刷新耗时和角色提示，两者共享[时间及状态格式化](../../web/sharedweb/workers-timeline-format.mjs)。

[聊天面板](../../internal/quickinput/assets/chat-ui.mjs)负责状态协调、原生桥消息分发与会话生命周期，其运行时状态按六个内聚切片收敛至[聊天状态模型](../../internal/quickinput/assets/chat-state.mjs)（`selection`、`submission`、`history`、`draft`、`media`、`connection`），并按职责拆分为[视口与滚动管理](../../internal/quickinput/assets/chat-viewport.mjs)、[队列与历史对账](../../internal/quickinput/assets/chat-reconcile.mjs)和[提交与会话绑定](../../internal/quickinput/assets/chat-submission.mjs)（均登记于 [surface_resources.go](../../internal/inputassets/surface_resources.go) 白名单）。快捷输入与全部浮层页面严格区分「窗口隐藏复用（hide-and-reuse）」与「页面真实销毁（`pagehide`）」两类生命周期：隐藏时仅暂停轮询、计时器、观测与动画并保留会话草稿与 DOM 复用，仅在 `pagehide` 或显式 `dispose()` 时解除监听、释放桥订阅并终止全部异步代次。[标题刷新](../../internal/quickinput/assets/chat-title-refresh.mjs)管理本地预览、待刷新目标、计时和重试。异步返回时核对会话及选择代次，隐藏面板时停止计时，恢复可见时继续等待未完成的标题。[历史列表](../../internal/quickinput/assets/chat-history-list.mjs)单独管理打开状态、分页偏移和请求代次，关闭时令未完成的读取失效。标题变化只同步匹配的列表项。

Web 设置控制器统一复用[异步设置原语](../../web/settings-async.mjs)（`createRequestGuard`、`isRevisionConflict`、`createSerialQueue`、`createSettingsTracker`）与[内联反馈工具](../../web/settings-feedback.mjs)，消除跨模块的代次判定、修订冲突识别与串行队列重复实现。[编程协作者面板](../../web/workers-panel.mjs)按 `worker_id` 原位复用左侧列表 DOM 节点（`listEntries`），在轮询与批量归档刷新时保留键盘焦点与列表滚动位置；普通关窗（`dialog` `close`）清理轮询计时器、`pendingRefresh`、批量选择态与交互卡片，页面离开/会话停止（`stop()` / `pagehide`）则进一步令在途 `listGuard`/`loadGuard` 请求失效并重置 `refreshing`/`lastWorkersSig` 与关窗状态。

### 零构建前端静态类型检查

主 Web 与快捷输入/浮层继续保持零构建、原生 ES module（`.mjs`）内嵌交付，不生成 `.js` 编译产物，也不引入任何运行期 npm 依赖。工程在仓库根部通过 [package.json](../../package.json) 与 [package-lock.json](../../package-lock.json)（`lockfileVersion: 3`）锁定仅用于开发与 CI 检查的精确版本 `typescript@5.9.3`（来源 `https://registry.npmjs.org/typescript/-/typescript-5.9.3.tgz`，SHA-512 完整性校验 `sha512-jl1vZzPDinLr9eUt3J/t7V6FgNEw9QjvBPdysz9KfQDD41fQrC2Y4vKQdiaUpFT4bXlb1RHhLpp8wtm6M5TgSw==`，许可证 `Apache-2.0`，零传递依赖）；`node_modules/` 保持 Git 忽略且被 [dependency-tools.ps1](../../scripts/dependency-tools.ps1) 的 `Get-SourceFingerprint` 排除。

静态类型契约按产品领域组织于 `types/` 目录下（[chat.d.ts](../../types/chat.d.ts)、[workers.d.ts](../../types/workers.d.ts)、[settings.d.ts](../../types/settings.d.ts)、[ipc.d.ts](../../types/ipc.d.ts)），配合各核心与重构 `.mjs` 模块中的 JSDoc 注释与 [tsconfig.json](../../tsconfig.json)（`allowJs: true`、`checkJs: true`、`noEmit: true`、`target: "ES2023"`、`module: "ESNext"`、`moduleResolution: "node"`、`strictNullChecks: true`、`strictFunctionTypes: true`、`strictBindCallApply: true`、`noImplicitThis: true`、`alwaysStrict: true`、`noImplicitAny: false`、`skipLibCheck: true`）通过 `npm run typecheck`（`tsc --noEmit`）全量检查一等 `.mjs`/`.js` 源码并已接入 [CI 门禁](../../.github/workflows/ci.yml)。第三方打包依赖（KaTeX）、确定性生成词表/编码表（`i18n-catalog.mjs`、`legacy-log-tables.mjs`）以及保持冻结的共享安全渲染器（[markdown-render.mjs](../../web/sharedassets/markdown-render.mjs)）经 `rootDirs: [".", "./types/shims"]` 由 `types/shims/` 下的声明文件向调用方提供完整类型签名，在不修改冻结/第三方文件的前提下保证调用边界零盲区；详见 [Wave 5A 计划](../development/features/architecture-refactoring-wave5a/plan.md)。

[Web 入口](../../web/index.html)依次加载基础样式、对话框、设置与节点组、本地命令、响应式与无障碍规则，再加载原有 Markdown、脚本图和编程协作者样式。保留样式源顺序，避免相同优先级的选择器改变覆盖关系。

[本地 HTTP 路由](../../internal/app/api.go)在统一的本地会话检查之后分派请求。[节点设置](../../internal/app/settings_api.go)负责配置读取、保存和诊断，保存时在同一临界区内核对修订、校验候选配置并完成提交。[设备](../../internal/app/peers_api.go)处理权限和节点信息刷新，[组管理](../../internal/app/group_api.go)处理成员变更，[事件流](../../internal/app/stream_api.go)维护刷新订阅和编辑器消息的连接生命周期。

[编程协作者路由](../../internal/app/workers_api.go)集中检查服务可用性、路径与 HTTP 方法，分别分派至[列表、轮次和输出查询](../../internal/app/workers_query_api.go)、[运行控制](../../internal/app/workers_action_api.go)、[批量归档](../../internal/app/workers_batch_close.go)与[人工交互](../../internal/app/workers_interaction_api.go)。查询与控制仍调用同一个 Worker 服务，人工审批与会话免审设置继续由人工入口处理。

本次按[维护性计划](../development/features/web-ui-maintainability/plan.md)整理现有职责，功能、认证、接口、样式和支持平台保持原契约。主入口只装配依赖；同源客户端实例持有 CSRF 与登录会话，不生成业务 ID，也不重试写入。页面生命周期拥有事件流、节点刷新计时器和会话代次。节点与节点组控制器持有选择状态，节点设置控制器持有表单读取与模型检查轮询，桌面设置继续独立持有录制租约与操作 ID。

认证事务在客户端实例内串行完成，普通请求等待认证的 Cookie/CSRF 对成对落地；已发送登录即使所属页面失效也要完成该配对，再处理下一次认证。过期且尚未发送的认证可以跳过；该调度不自动重试业务写入。桌面设置的互斥归具体页面代次和事务身份，恢复时主动读取并按 last_operation/修订号核对未知保存，未确认时复用原 operation_id，旧完成不解除新事务的锁。通知停止时同时清理计时器并隐藏旧内容。

页面离开时关闭订阅并使旧读取结果失效；前进/后退缓存恢复时重新读取并恢复一次订阅。页面初始化会丢弃旧版残留的文件任务请求标识。桌面录制通过明确租约取消和服务端到期收尾。通知视图单独清理隐藏计时器。浏览器确认、提示与复制通过窄依赖注入，继续调用原有浏览器 API。

快捷输入桥只包装 WebView2 消息收发及释放。主进程拥有权威内存草稿和修订号；编辑器拥有临时文本、IME 与有界待确认编辑，独立 UI 宿主转发已完成的文本。桥模块随独立浮层资源入包和白名单加载，不依赖主 Web 客户端，不增加宿主权限。

## 视觉与文案

按钮文字的选择行为由[桌面窗口基础样式](../../internal/quickinput/assets/input.css)和[管理页基础样式](../../web/style.css)统一控制。按钮、下拉选择框和折叠开关使用 `user-select: none`，包括动态创建的控件及按钮内的文字。独立截图编辑器沿用整层禁止选择、文字输入框允许选择的规则。[录屏控件](../../internal/quickinput/assets/capture-record.css)对系统声音、麦克风和播放速度的下拉框显式设置同一规则，避免浏览器默认样式覆盖。保留浏览器原有的焦点、键盘和复制操作。见[按钮文字选择验证](../development/features/control-text-selection/plan.md)。

管理页与快捷面板共用星核（深色）/霜蓝（浅色）设计变量：深空底色、青色强调、紫色光晕和渐隐网格；主按钮、状态圆点、弹窗与面板保持一致。主题在设置“通用”页点选即生效：页面先应用新主题，再调用 `/api/desktop/settings`，沿用当前已生效的开关与快捷键只改 `theme_id`；成功后同步快捷键表单的基线修订，失败时恢复原主题并显示原因。响应丢失导致结果未知时，保留本次操作 ID 和提交前基线，之后的任何有效状态快照按 `last_operation` 核对：确认是本次保存才同步隐藏主题字段和基线（不覆盖未保存的快捷键编辑）；若确认时仍有结果未明的快捷键保存，确认记录保留到该请求明确结束（成功、被拒绝或核对完成）后再同步基线，期间不接受新的主题保存。其他写入则结束等待并保留冲突保护。登录后读取 `desired.theme_id`，并在浏览器本地缓存以减少下次打开时的闪烁；读取失败保留上次主题，不影响其他功能。

命令和日志节点按运行中、成功、失败或中断显示状态颜色与图标，完整文字放在悬停提示与读屏标签中（WEB-UX-01）。设备 ID、数据目录、版本和停止本机服务位于“关于”。

### 设置结构

桌面设置中心与浏览器设置弹窗分为通用、角色、模型与服务、快捷输入、编程智能体和关于六页。开发节点隐藏快捷输入页，键盘导航只遍历可见页。若识别出开发节点时已选中快捷输入，自动返回通用页。各页独立保存，详见[设置生效语义计划](../development/features/settings-apply-semantics/plan.md)与[单节点多角色系统计划](../development/features/multi-role-system/plan.md)。

桌面管理窗收到外部变更时刷新当前页，其他已加载页等用户切回再刷新。角色列表按 ID 复用行，详情合并未编辑的字段。归档前若有未保存的简介或人设，用户确认放弃后再校验角色 ID、对象修订和编辑版本。关窗时保存失败会返回角色页、展开高级设置并显示错误。设置变更会同时更新工作区权限和联网搜索。快捷输入没有手动按键草稿且未录制时，开关、按键、主题和表单基线一起更新。
- `web/node-settings.mjs`：统一加载 `/api/settings` 基线与 `revision`（`nodeSettingsRevision` 仅由名称、默认名标记、LLM、运行环境、访问地址与监听地址决定，不受工具权限、诊断或凭据写入影响），维护串行写入队列 `enqueue`、设备名称（失焦/Enter 通过 `settings_patch` 即时提交、Esc 还原、空值回滚、成功轻量提示）和节点默认模型单选（位于「模型与服务」页，无密钥禁用，切换调用 `settings_patch`，失败回滚；同时维护联网搜索与本机默认工具向后兼容入口）；保存后名称/设备/诊断刷新均为非阻塞，不阻塞连续切换。
- `web/roles-settings.mjs`（协同纯状态模块 `web/roles-form-state.mjs`、DOM 渲染模块 `web/roles-view.mjs`、写操作模块 `web/roles-actions.mjs` 并随 `web/embed.go` 内嵌）与 `web/roles.css`：承载「角色」页（同源会话 + Origin/CSRF 保护的 `/api/roles*` 端点），左侧展示活跃角色列表（含默认角色标识与漂移圆点）及折叠的已归档角色分组；右侧编辑态遵循无闪烁即时生效语义（无中部“保存修改”按钮），经串行写入队列 `enqueue` 与读写代次隔离（关窗不中断已触发保存）处理全部写入：角色名称失焦或 Enter（含 IME 保护）即时提交 `PATCH /api/roles/{id}`、Esc 还原、空值与服务端失败回滚并原地提示、成功旁显轻量 `✓ 已保存`，模型覆盖切换即时提交并在聊天忙等失败时自动回滚，修订冲突（`revision_conflict`）自动重拉详情而不与同名冲突（`err.role.name_duplicate`）混淆；中段管理每角色独立的工具总开关/`standard`/`turbo` 运行模式与信任规则（`POST /api/roles/{id}/workspace/permission`）、归档/恢复与需精确输入角色名的两步彻底删除（`DELETE /api/roles/{id}`）；页尾提供默认折叠的「高级设置」（`<details>`）收纳单角色简介与人设指令，编辑态仅当简介或人设存在未保存改动时在折叠区底部展示局部「保存修改 / 取消」（仅提交变更的简介/人设字段，不覆写名称与 `name_default`）；新建角色态在页尾统一展示「创建角色 / 取消」操作栏；当检测到宿主与运行时名称漂移（`backend_changed` / `conflict` / `unparseable`）时，仅以 `textContent` 纯文本展示漂移确认横幅（绝不将运行时名解析为 HTML），并通过携带 `expected_role_revision`、`expected_source_hash` 与 `expected_sync_revision` 的 `POST /api/roles/{id}/metadata-sync/resolve` 由人工显式决定采用运行时名或保持宿主名写回。
- `web/credential-settings.mjs` 管理模型密钥与“测试连接”诊断轮询。桌面 `settings.get` 和浏览器 `GET /api/settings` 返回独立的 `credential_revision`，由节点随机生成，与密钥内容无关，节点重启后失效。清除需确认，更换和清除均向 `settings.save_credential` 或 `POST /api/settings/credential` 提交 `expected_credential_revision`。节点在 `settingsMu` 锁内检查修订，冲突时返回 409，页面重新读取基线。成功后返回新修订并使诊断失效。旧客户端可省略预期修订。
- `web/web-search-settings.mjs` 清除联网搜索密钥时展示供应商名称，确认后复核当前会话、供应商与联网搜索配置修订。
- `web/settings-feedback.mjs`：提供 `setText`、`setTone`、`flashSaved` 与 `isRevisionConflict`，配合各设置模块落实无闪烁规则（异步保存与重开刷新期间不禁用无关控件、不切换稳定提示文本，冲突时按 `reloadBaseline` 静默刷新非编辑态字段）。
- `web/desktop-settings.mjs`、`web/desktop-shortcut.mjs`、`web/desktop-autostart.mjs`（两开关共用 [desktop-toggle.mjs](../../web/desktop-toggle.mjs) 的 `createDesktopToggleController` 收口乐观更新、`queuedDesired` 串行提交队列、断网 GET 核对、状态绘制与语言刷新，各自保留独立导出、静态端点与 `disabled_by_os` 专属提示）、`web/tool-settings.mjs`、`web/harnesses-settings.mjs`：启用开关、录制快捷键（先 `/api/desktop/check` 再应用，失败回滚）、语言、主题、桌面图标、开机自启与助手工具权限均即时生效并遵守无闪烁规则；高级手动选键仅在值变化时显示局部“应用”按钮；桌面图标与开机自启在 `supported == false` 时隐藏、`available == false` 时置灰，外部冲突与失败自动回滚勾选态。顶栏语言选择只在登录页显示，登录后统一在“通用”页修改。

### 运行期文字的首次本地化

各视图可能在本地化控制器恢复首帧语言之前创建运行期文字（例如脚本图编辑器的按钮和标签）。控制器恢复语言时尚未订阅语言事件，因此主入口在控制器创建后立即执行一次与语言切换相同的 `relocalize()` 序列，保证首次显示即为当前语言（WEB-UX-05）。

## 运行期国际化与无损语言切换

运行期多语言由 `internal/i18n/locales/manifest.json` 语言注册表与 `<id>.json` 词表统一驱动，架构决策见 [ADR-002](adr/002-runtime-internationalization-framework.md)，实施与回归范围见[国际化计划](../development/features/internationalization-framework/plan.md)。Go 端通过 `//go:embed` 内嵌词表；`scripts/sync-i18n.mjs` 从同一词表确定性生成只读 ES module `web/sharedweb/i18n-catalog.mjs` 与 `internal/quickinput/assets/i18n-catalog.mjs`，不发起运行时词表网络请求，保持 `connect-src 'none'` 与静态模块闭包契约。主 Web（`web/sharedweb/i18n.mjs`）与快捷输入/截图端（`internal/quickinput/assets/i18n.mjs`）共用无状态工厂 [i18n-runtime.mjs](../../web/sharedassets/i18n-runtime.mjs)（`createI18nRuntime`），各自注入本端词表独立实例化，确保语言状态、监听器与词表严格隔离；受限浮层按最小白名单按需复用共享模块——快捷输入在 [surface_resources.go](../../internal/inputassets/surface_resources.go) 的 `sharedWebAssets` 精确放行 `i18n-runtime.mjs`、`worker-interaction-model.mjs` 等所需 `/web/sharedassets/` 文件，截图窗口在 [capture.go](../../internal/inputassets/capture.go) 仅精确放行 `web/sharedassets/i18n-runtime.mjs`，禁止通配暴露其他主 Web 资源。

语言状态分为四层：
1. **持久偏好（`desired.locale`）**：存于 `desktop-settings.json`（`"auto"` 或注册表语言 `id`，旧文件缺省归一化为 `"auto"`）。
2. **节点有效语言（`effective_locale`）**：具体语言直接生效；`"auto"` 按节点操作系统用户 UI 语言执行三级匹配（精确标签 → 语言族前缀 → `default_fallback` 即 `en-US`）。托盘、快捷输入宿主与启动器统一采用节点有效语言。
3. **Web 生效语言**：已获取节点状态时，`desired.locale != "auto"` 采用配置值；`"auto"` 且节点 `system_locale_detected == true` 采用节点有效语言（系统优先）；仅当 `"auto"` 且 `system_locale_detected == false` 时次选浏览器 `navigator.languages`，并通过 `X-Asterhand-Locale` 请求头同步当次 API 错误响应语言。
4. **首帧提示与未登录覆盖**：`localStorage`（`asterhand-locale`）仅作首帧防闪提示，`/health` 与 `/api/desktop/settings` 返回后立即校准；未登录页手动切换写入当前标签页 `sessionStorage`，仅作用于登录前视图与 `/api/login`，登录成功后以服务端持久偏好为准。

语言更新走专用接口 `POST /api/desktop/locale`（请求体 `{operation_id, expected_revision, locale}`），与 `Apply` 共用互斥锁、操作幂等表与原子写盘，独立维护 `last_locale_operation`，在写盘前核对 `expected_revision`（不符返回 `409` 并附最新状态），不检查交互桌面或热键注册器、不初始化 WebView2、不取消录制租约。原 `POST /api/desktop/settings` 的 `locale` 为可选字段，缺省保留原语言。桌面设置维护非语言基线 `formBaseline`：语言切换不重置未提交开关/按键/主题草稿，仅当无挂起 `pending` 且服务端非语言字段与 `formBaseline` 一致时推进 `formBaseline.revision`，确保跨页面并发修改仍触发 `409` 保护；响应丢失时保留 `{operation_id, expected_revision, locale}` 与 `GET /api/desktop/settings` 对账，迟到旧请求由服务端 `expected_revision` 拦截。

静态文案使用 `data-i18n`、`data-i18n-placeholder`、`data-i18n-aria-label`、`data-i18n-title` 与 `textContent` 绑定，禁止 `innerHTML`。切换语言时各视图执行局部 `relocalize()`：节点设置、桌面设置与本地命令保留未保存编辑与 `dirty` 状态（全新节点的默认设备名在未手动修改前随语言展示译文，整表单保存回传 `name_edited: false` 不误清 `name_default`）；聊天渲染器保留语言无关的 Markdown/KaTeX 正文 `body` 与消息签名缓存，仅原位更新角色标签、时间、送达提示、分片按钮与代码块/表格顶栏及复制标签，并通知 `composer-layout` 重算收起态高度。公开错误与状态优先按 `message_key`/`error_key` 本地化，缺失或未知键回退服务端兜底文本。

## 设备管理与聊天

浏览器只访问本机 Web，管理设备和访问权限。[持续聊天](../assistant/conversations.md)使用独立面板，发送时绑定目标助手和会话。更改设备管理页的选择不会改写已发送消息的目的地。节点组不复制聊天历史。

主页不再创建或展示[旧文件任务](../tasks/design.md)。前端不恢复旧请求、任务卡片、回答表单或授权目录。旧浏览器标签页也无法通过服务端旧接口派单。

## 设置与登录

桌面启动器、托盘“打开 Asterhand”或 CLI `open --home <数据目录>` 默认经受控本机激活通道唤醒并聚焦当前节点唯一的桌面管理窗口（免登录输入页，不接触登录 token）；显式传入 `--browser` 时仍使用本机登录 token 打开兼容浏览器页面，启动 stdout 和日志均不打印登录 token。关闭管理窗口或浏览器后节点继续运行，可从托盘重新打开。桌面图标与登录后启动在安装器独立选择；Windows 正式安装节点可在设置“通用”页即时创建或移除当前用户桌面图标与开机自动启动。

本机设置页“停止本机节点”与托盘退出共享收尾路径。节点先停止接收，再关闭监听并保存状态。托盘忙时确认覆盖本地命令、编程协作者、聊天、自动化批次和模型检查。退出期间托盘显示“正在退出”，收尾完成后移除。

登录后直接进入主界面，首次启动和诊断过期均不自动打开设置。发现和入组需要开启设备互联，各助手独立配置模型与凭据。

响应式布局覆盖手机窄屏；后台通知单独后置。关键 UI 流程采用 Playwright 测试，见 [测试设计](../testing/design.md)。

## 模型配置与诊断

节点设置从 `/api/settings` 读取运行时与模型选项，由后端验证选择。凭据使用独立表单。模型或凭据更改后重新计算可用性，单独修改设备名不会清空模型检查。`/api/probe` 仅诊断本机模型能否成功调用无副作用的检查工具，详情见[执行器设计](../executors/design.md)。

## 静态模块交付

浏览器页与管理页共用 [web.Files](../../web/embed.go)，按 `sharedassets/` 和 `sharedweb/` 解析共享模块。外部侧栏由 [web/panel](../../web/panel/panel_bundle.go) 独立打包，嵌入和 Fast 源码模式均以同一逻辑根读取这两个目录及侧栏私有模块。输入、通知、日志和截图的资源白名单在 `internal/inputassets`。通用 `webviewhost` 从当前角色取得页面地址、资源响应和 CSP，不持有页面资源。

[管理宿主](../../internal/managementhost/resources.go) 只接受管理虚拟源上精确匹配的 GET 请求。引导页只接收展示数据，节点主目录、受保护目录、文件原路径和浏览器凭据均不进入初始化页面消息。普通选择与拖放每次至多 256 项，宿主在本地保留路径，节点签发引用，引用在五分钟后失效。仅脚本选择允许经宿主检查、节点脚本规则复核后把规范绝对路径返回编辑器。

服务显式为 `.js` 和 `.mjs` 返回 `application/javascript; charset=utf-8`，保留 `X-Content-Type-Options: nosniff`，避免依赖 Windows 文件关联的 MIME 类型。回归同时覆盖 GET/HEAD、模块内容和响应安全头；交付时以实际浏览器加载验证。

## 本机快捷输入

每个录制开始请求、轮询和取消都绑定页面内代次与服务端租约；失焦或结束录制会立即作废旧代次。旧轮询回复和失败不改变新录制，失焦后才返回的开始回复只释放对应租约。新建面板在首次显示前由控制器统一应用保存的主题，故障后的托盘恢复沿用相同初始化边界。主动关闭先隐藏浮层，再等待浏览器资源清理；配置无变化时的回复也反映刚完成的注册清理状态。

面板隐藏时标记 WebView 不可见并尝试挂起；呼出和确认草稿快照时恢复。隐藏期间只保留最新主题 ID，恢复后再通知编辑器，避免累积主题消息。暂停、恢复、快照和迟到回调由窗口代次约束；节点退出期间完成的初始化只清理，不再注册快捷键。

本机快捷输入设置使用独立的桌面配置服务和认证 API，不复用节点设置事务，不修改模型就绪状态或 peer 元数据。默认 Ctrl+Alt+J，主题为星核/霜蓝（在“通用”页设置）；持久化只含快捷键、开关、主题和版本。设置期望值、系统有效注册、面板就绪与清理失败合并为一行状态：生效时显示“已生效 · 组合键”，期望与生效不一致、组合冲突、面板失败或旧注册待清理时显示对应原因；“重试生效”仅在已启用但未生效或待清理时出现。

Windows 面板由独立非提权 UI 进程中的 STA 承载 WebView2，资源为随包静态页面与受限原生桥，不持有通用 Web 登录凭据。主进程保存最多16,000 UTF-8字节的权威内存草稿，接受更新后确认；UI 重建从主进程恢复，主进程退出清空。LF 换行，Enter 发送、Shift+Enter 换行，Esc 隐藏、失焦保持显示；关闭面板不退出节点。主动禁用等待页面快照与主进程接收确认，未完成 IME 不静默销毁；崩溃仅恢复最后已接受文本。主题不替换编辑内容。托盘和设置分别展示期望配置、实际注册、面板准备/恢复/失败状态。来源、导航与资源约束沿用[快捷输入计划](../development/features/global-hotkey-quick-input/plan.md)，跨进程契约和验证见[进程隔离计划](../development/features/quick-input-process-isolation/plan.md)。

## 持续聊天面板

窗口恢复时，当前视图可以复用上次显示期间发起、仍在等待返回的同一列表页或未读查询；已有侧栏列表优先后台静默刷新，不重置滚动或向列表上方插入临时状态。旧视图不能回填当前页面。远端配对节点离线时不在搜索与筛选栏下方常驻错误横幅或整宽按钮，改为在侧栏最底部呈现单行低对比度脚标（单台标注节点离线、多台汇总数量并悬停列明设备）与小号图标刷新按钮（点击忽略冷却立刻复查并原地轻转，全部在线且空闲时整栏隐藏）；主动筛选离线设备时保留本机共享或缓存记录并展示语境说明，结果为空则在列表空态温和提示对方当前不在线；无权限拒绝与离线分离且不提供无效重试，本机读取故障仍以错误态明确告警。筛选下拉与 `@` 助手选择对离线设备附带轻量离线标识且不阻止点选。草稿预览的分块单独串行读取，无需排在远端历史图片或缩略图之后。关闭或切换预览仍会丢弃过期结果，文件不可读或解码失败时仍提示错误。详见[窗口恢复时的查询与草稿预览](../assistant/conversations.md#窗口恢复时的查询与草稿预览)与[离线节点历史交互计划](../development/features/offline-peer-history-ux/plan.md)。

本节定义 WEB-CHAT-01—12 的交互设计；基础会话见[本机持续聊天计划](../development/features/local-node-chat/plan.md)，展示与桌面改进见[聊天桌面体验计划](../development/features/chat-desktop-experience/plan.md)。会话身份、数据保存和恢复状态由[持续会话设计](../assistant/conversations.md)定义，UI 不另建权威消息库。主 Web 页面管理设备与应用设置。

### 入口与布局

快捷键不参与导航。输入法组词优先。窗口捕获阶段遇到打开的图片查看器、转发选择器或截图菜单时，把 Esc 留给当前控件处理。宽窗列表初始宽度随窗口的 33% 在 204–288 px 间变化，手动拖动后按比例分配，限制两侧最小宽度。双击分隔线恢复自动比例。标题栏仅将按钮及其图标排除在拖动区外，窄窗隐藏品牌文字后仍可拖动空白处。标题栏右键菜单可恢复共享宽度、两种高度和分栏。详见[窗口交互计划](../development/features/input-window-layout/plan.md)。

快捷输入拥有独立的“操作意图”（聊天与 `/` 本地命令）。内部目标统一为稳定 `(node_id, role_id)`，全界面对话目标、作者、委派路径与待审批项一律按 `角色名(节点名)` 呈现（清洗控制字符与 Bidi 字符，同名节点保留后 6 位节点 ID 消歧，未命名默认角色随当前语言展示“助手 / Assistant”）。空白快捷呼出按五级优先级定位目标，默认指向本机最近显式选择的活跃角色（SQLite `ui-pref` 中持久化的 `last_local_role_id`，失效或归档回退 `default`）；已归档角色仅经 `history_targets` 进入历史筛选且锁定输入栏为只读提示，不出现在 `@` 与新对话选择器中；本机活跃角色存在未确认名称漂移时，通过独立模块 [chat-role-sync.mjs](../../internal/quickinput/assets/chat-role-sync.mjs) 在顶部展示纯文本可关闭提示栏（远端对端视图自动隐藏）。

保持同一非提权宿主窗口，收起态展示从单行起步的输入、发送、历史入口和展开按钮；发送后自动扩展为上方消息、下方原输入框。箭头控制消息区可见性及对应输入布局，不清空草稿或改变生成。宽高按工作区/DPI 限制，长消息滚动，不因模型内容无限放大窗口。第一条消息之前也可打开最近对话和历史列表。

收起态由独立 composer-layout 模块用同样式的离屏 textarea 测量实际视觉行数，按 1—10 行增减编辑区和窗口高度；默认不预留空行，内部 extraRows 可调整为 1，空字符串始终一行。稳定滚动条占位避免溢出切换改变折行；超过十行或工作区可用高度时局部滚动。标题、操作、底栏与可见草稿确认区另计高度。展开态撤销收起尺寸覆盖，保留原有 104 px 编辑区和默认 760 DIP 窗口目标。

收起态默认隐藏滚动条，避免软换行与原生窗口增高之间的短暂溢出闪现。resize 使用单调请求 ID，原生私有桥回送 layout_applied（窗口代次、请求 ID、实际客户区逻辑高度）；只接受当前请求，并等待浏览器 viewport 与确认高度在像素取整容差内匹配。文本超过十行直接启用局部滚动；十行内只有确认限高且正文实际放不下才启用，不用延时猜测窗口是否完成。已确认限高且正文持续溢出时，新尺寸请求不撤销该事实，已有滚动条保持；正文已放得下或匹配的新确认解除限高后清除。展开态撤销该 overflow 覆盖。

布局读取当前可见文本，不写正文、revision 或提交快照。编辑、IME 临时输入、程序清空/回填、模式与辅助区变化、宽度/主题及恢复均触发重算。init 后同步测量并先 resize 再 initialized，保证隐藏宿主可就绪；后续按帧合并，目标高度不变不重复发送。隐藏停止观察与待执行帧，恢复补测；销毁释放测量层与监听。内容期望高度独立于实际 viewport，宿主工作区裁定后只限制可见输入高度，避免反馈循环。重算保留选区；未确认限高且正在扩高时，十行内文本及末尾编辑保持顶部锚定，scroll 事件也不允许提前露出残缺上一行。末尾跟随意图保留到新 viewport 就绪或确认限高后再执行，隐藏/展开/销毁解除锚定。稳定布局的末尾编辑按完整 scrollHeight 跟随，中部编辑保留原生 textarea 的滚动结果，不截断词尾估计光标行。详见[自动高度计划](../development/features/compact-input-auto-height/plan.md)。

尺寸请求的等待状态和末尾跟随意图只由当前 ID 的确认及匹配的 viewport 结束；旧大视口暂时可容纳新文本，不构成当前请求完成。快速清空后重输时，旧缩小即使迟到也不能取消新扩高的顶部锚定，当前分配完成后再跟随末尾。

| 操作 / 状态 | 行为 |
|---|---|
| Ctrl+Alt+J 或自定义热键 | 显示/隐藏当前面板，恢复当前会话和草稿，保持原焦点恢复规则 |
| Enter / Ctrl+Enter | Shift+Enter 换行；Enter/Ctrl+Enter 或按钮发送；IME composition、229 等组合状态内均不发送 |
| 显式发送 | 自动展开并立即显示普通消息气泡和“正在回复”；节点确认入队后释放对应编辑器快照，可继续输入和发送；新编辑不被迟到确认清除 |
| 启动或生成中 | 消息按提交顺序缓存在主进程；前端保持同一气泡和回复等待提示，不展示待发数量、准备阶段或撤回按钮；当前生成显示增量和停止按钮 |
| 展开 / 折叠 | 只改变消息区显示，不清空会话、草稿或取消轮次 |
| 失焦 | 保持窗口打开和系统入口，不置顶、不抢焦点；移除固定模式及按钮 |
| 系统任务栏入口 | 显示窗口时出现，点击激活/恢复已有窗口；最小化保留，显式隐藏移除；后台回复不主动显示窗口 |
| 全局快捷键 | 可见且处于前台时隐藏。失焦、被遮挡、隐藏或最小化时在当前活动窗口所在屏幕恢复并激活同一窗口，即使另一屏仍可见也迁移后激活，不停止模型或节点。[原生宿主](../installation/design.md#快捷输入宿主)只在呼出时纠正普通窗口遮挡，页面渲染、恢复草稿和后续失焦均不触发上浮 |
| Esc / 系统关闭窗口 | Esc 优先取消输入法候选。图片预览、转发选择器或截图菜单打开时，按住 Esc 只关闭当前浮层，同一次长按不会隐藏窗口。松开 Esc、窗口失焦或显隐变化后解除拦截。重新呼出时，即使 WebView2 把第一次 Esc 标为重复按键，也立即隐藏窗口。系统关闭同样只隐藏窗口，不停止模型或节点 |
| 停止回复 | 只在当前会话已确认接收且轮次未结束时显示；请求停止指定轮次，保留用户消息，不暂停队列，后续消息继续派发；完成竞争以真实结果为准 |
| 发送异常 | 明确拒绝或准备失败在消息旁显示“消息未送达”，接收不明显示“送达待确认”，接收后生成失败显示“回复失败”；不提供取回、撤回、取消发送或继续队列按钮。明确失败自动离队并保留近期失败展示，未知派发只核对原身份 |
| 新对话 / 选择历史 | 点击「新对话」清空选中会话进入纯本地草稿态（即使在初始连接尚未完成期间点击也立即固定新对话意图并通知宿主标记 `selection_cleared`，不创建持久会话，再点无副作用）；首次有效发送才创建并绑定。带未发送草稿切入新对话或历史会话时仍在面板内确认“保留当前”或“丢弃草稿并切换”，绑定草稿修订。点击「历史」按钮可展开或在加载过程中直接取消并再次收起列表，列表请求绑定打开代次，收起或切换后迟到分页响应不再重开列表；点击当前已选条目直接收起列表 |
| 切换时仍有生成 | 当前轮次和所有待发消息继续归原会话；新会话的发送追加至同一节点队列 |

默认恢复上次选中会话（待确认发送回执与选中会话独立恢复；若用户此前通过「新对话」显式清空过选择或已有未发送草稿，宿主通过 `selection_cleared` 与本地草稿态保证重建后不跳回旧会话）；新安装显示空态。会话列表分页并默认过滤无已接受/在途/排队内容的空会话，按最近活动倒序排列；每条记录采用单行左标题、右时间紧凑布局（附当前选中高亮、正在回复/送达待确认状态徽标及含完整标题、时间与 8 位短 ID 的悬停提示）。顶部会话栏与列表统一展示两阶段标题（首句即时预览与操作身份绑定，准入拒绝即清除并在重试时刷新预览；首轮完成后的模型异步总结标题，未建会话草稿态显示“新对话”），并在首轮完成后（含队列快进完成及隐藏恢复场景）与无标题多页老对话打开后依据后端 `title_pending` 状态执行有界只读刷新直至落盘或终态停止。新对话改变模型上下文，不删除旧记录。

标题品牌与空白区可拖动，按钮、输入框和消息区排除。原生宿主负责移动和有效布局，本次 UI 生命周期内记住各显示器的位置；首次/跨屏呼出选择目标屏记录或默认位置，同屏重新呼出和内容高度变化保留位置。DPI、工作区与显示器变化时修正尺寸/位置保证标题与输入可操作。窗口系统映射见[桌面入口决策](../installation/adr/008-chat-window-desktop-presence.md)。

输入框无 placeholder，正常编辑不显示草稿生命周期说明；空闲时操作行只显示一行按键提示（Enter 发送 · Shift+Enter 换行 · Esc 隐藏），底栏只在输入超限等提示出现时显示。快捷面板窗口请求系统圆角并按主题设置边框色，页面不再绘制圆角；系统不支持圆角时页面保留直角边框（WEB-UX-06）。发送后立即显示“正在回复”与 400 ms 步长的 1—3 点循环，从初始化、排队、派发到正常生成保持一致。当前会话没有发送时，不因其他会话的后台排队显示等待提示；新建空会话也不展示准备阶段。内部接收状态只用于去重、恢复与调度，不直接映射为正常聊天中的标签或按钮。实际失败保留异常提示，未知送达仍不自动重发；不新增完整的送达状态管理界面。状态依据操作身份、队列修订和结构化轮次；旧轮次历史或迟到队列快照不覆盖新状态。点固定占位且对读屏隐藏，减少动态效果时静态三个点。隐藏停止动画，恢复读取最新状态；当前轮次 completed 清空成功标签。

相同读取合并，历史读取串行并保留选择代次；切换先更新目标和界面，历史异步加载。慢历史读取最多占两个宿主请求槽，队列控制拥有预留容量。队列状态只传身份和状态，宿主重建逐条读取正文，保持 128 KiB IPC 帧上限。发送、取消和恢复不由 UI 重放；节点队列为权威。详见[操作队列计划](../development/features/chat-operation-queue/plan.md)。

### 回复与历史

普通用户/助手消息以可区分的头像或名称、文本、时间和状态显示。渲染文本、Markdown、GFM 表格、代码块、数学公式与复制，不提供富文本输入、附件或语音控件。UI 依赖公共消息/事件类型，禁止解析自然语言“完成了”来更新运行状态。

读取历史按数量和字节双重预算；超长单条可展开有界片段。向上滚动读取旧页并保持视口锚点；用户离开底部后不随 token 跳动，提供“回到最新”。按稳定消息/请求身份合并暂态、终态与重读结果，同文不同 ID 不合并。显示与历史保存分离：未保存的部分回复有提示，重新打开以权威记录为准。

消息体依次渲染文本段和工具调用组，工具不另放在消息列表尾部。只有工具的消息省略空作者气泡；两段可见正文之间的连续工具调用（含跨相邻纯工具消息、混合消息首尾衔接的工具及实时 `transient: 'tool'` 活动）由 [chat-tool-group.mjs](../../internal/quickinput/assets/chat-tool-group.mjs) 归并为单个默认折叠的工具调用组，点击单行摘要展开完整工具列表（最大高度 `320px` 局部可滚，不阻断外层聊天滚动），再次点击收起；混合消息按段提供完整读取，扩展一段不合并工具前后的文字。工具组摘要按四态呈现：进行中展示旋转指示环、实时通俗动作、已完成计数与单步 ≥ 3 秒读秒；等待确认展示琥珀色状态点并在摘要下方直接外显审批卡片；全部完成展示低打扰自然语言分类汇总；存在失败、未允许、取消或待核对时在摘要尾标出异常计数。展开列表内每条工具项标题区沿用紧凑同行布局（`.tool-activity-head`，按工具名、可选目标摘要块、状态依次排列，长目标自动折行并以两行截断，完整单行目标摘要通过悬停 `title` 保留，星核与霜蓝双主题保持对比度）。工具组展开状态按组首条 `tool.id` 在内存保持，跨 500ms 轮询、落盘交接、翻页合并与语言切换不丢失；目标摘要、结果与进度变化均在原位置更新；语言切换保留正文、公式、目标摘要、展开状态与工具节点。跟随最新页时，进行中的工具通过已有轮次轮询补读历史；阅读旧页时只更新状态提示，保留阅读位置。窗口隐藏时停止组内本地读秒计时器与动画。工具元数据与正文共同计入窗口容量。

折叠输入首次呼出只恢复会话列表与选择元数据；展开聊天、主动历史操作或发送才读取原生正文并按需启动 Gateway。向上分页以稳定消息 ID 和视口偏移保持阅读锚点，包括达到 200 条上限后淘汰窗口尾部的情况。离开最新页或底部时，生成更新只更新状态，不用最新页替换正在阅读的旧消息；点击“回到最新”才主动恢复最新窗口。游标失效时明确提示历史变化并重取最新页。

会话切换、隐藏、页面销毁清理定时器、监听器和订阅代次；主进程不因取消只读订阅而取消轮次。隐藏停止渲染，通过有界状态/快照补读恢复，避免后台 token 队列增长。连接断开显示连接状态，运行结果未知不伪装失败。

### 组件、安全与可扩展性

折叠历史面板时，已知运行中或送达待确认的轮次继续按原有 500 ms 节奏核对状态，不读取/绘制历史正文；终态清空动画并释放发送状态，下次展开再加载最新历史。首次折叠呼出仍只恢复元数据；隐藏整个窗口停止轮询，恢复后继续核对。

数学排版前拒绝用户宏定义与重绑定（`def/gdef/edef/xdef/let/futurelet/newcommand/renewcommand/providecommand`），保留原文；常见数学命令与 KaTeX 内置宏继续支持。单次消息窗口绘制的未缓存公式输入总量最多 8192 个 UTF-16 code unit，失败尝试也消耗预算；消息或窗口输出节点预算耗尽时不再调用排版器。未闭合单美元公式从起点到行尾原样保留，避免流式 Markdown 改写公式符号。

采用现有 WebView2、原生 ES module 与 IME 编辑器；KaTeX 为固定版本的本地静态依赖，不引入前端框架或在线 CDN。`chat-client` 管理封闭请求和回执，`chat-model` 管理有界窗口，`chat-renderer` 安全创建 DOM，`chat-table` 解析与构建有界 GFM 表格，数学模块管理公式分词/排版/预算，状态视图管理动画，`chat-ui` 管理选择、发送和可见性；组件替换保留会话客户端契约。隐藏后停止轮询与绘制，恢复时读取权威状态；会话列表每页 50 项，消息窗口最多 200 项/2 MiB。

禁原始 HTML、脚本、嵌入 frame、自动加载远程图片/媒体；链接默认只作文本展示，打开外部链接能力后置。代码仅显示/复制，Markdown 与表格渲染须通过安全语法与节点白名单，不将原文直接拼入 innerHTML。复制使用受限、明确用户动作触发的桥能力，仅传当前可见文本，不开放读剪贴板或通用 native 调用。桥和源校验同时覆盖合法控件与恶意模型输出。

单条超过 32,768 个 UTF-16 code unit 或换行/Markdown 标记超过 1,024 个时，以可选中、可复制的纯文本展示，限制富文本节点膨胀；原文不丢弃。按钮复制最多 64 KiB，超过时提示使用选择与 Ctrl+C，不静默截断。

GFM 管道表格与轻量安全 Markdown 渲染核心现已抽离为 `web/sharedassets/` 下的跨端共享零依赖模块（[markdown-markup.mjs](../../web/sharedassets/markdown-markup.mjs)、[markdown-table.mjs](../../web/sharedassets/markdown-table.mjs)、[markdown-render.mjs](../../web/sharedassets/markdown-render.mjs) 与共享样式 [markdown.css](../../web/sharedassets/markdown.css)），由主 Web 与快捷输入持续聊天共同加载（快捷输入通过 `surface_resources.go` 精确白名单复用 `/web/sharedassets/markdown-*.mjs` 与 `/web/sharedassets/markdown.css`，`chat-markup.mjs` / `chat-table.mjs` 保留薄 re-export）。`markdown-table.mjs` 消费 `markdown-markup.mjs` 词法保护后的 token 流识别表格（仅在普通文本 token 内按未转义 `|` 分列，天然保护单元格内的 `` `a | b` ``、GFM 转义 `` `a \| b` `` 以及聊天启用 `parseMath: true` 时的 `$|x|$` / `$\|v\|$` 数学公式）。表格需同时具备表头行与同列数的对齐分隔行（`---` / `:---` / `:---:` / `---:`），对齐结果仅以受控 `data-align` 属性写入并由 CSS 映射；数据行要求包含未转义 `|` 且非空行/标题/引用/列表前缀，缺列补空单元格、多列截断，保证流式输出或分页截断的最后一行半截时稳定显示且不吞并表后普通正文。单元格内复用粗体、斜体、行内代码与（聊天端）行内公式，并仅对无属性字面 `/<br[ \t]*\/?>/i` 按白名单创建受控 `<br>`（单单元格最多 16 个，超限保留原文，带属性 `<br ...>` 与其他任意 HTML 标签均作纯文本输出）。表格施加独立资源预算（单表最多 24 列、200 行数据、1,000 单元格，单正文累计最多 1,500 单元格），超限时该表无损回退为普通文本段落。布局上采用与代码块 `.md-code` / `.md-code-bar` 一致的双层结构：外层 `.md-table-block` 承载不随横向滚动移出视野的顶栏 `.md-table-bar`（左侧本地化标签、右侧「复制表格 / Copy table」按钮，点击复制该表格原始 GFM Markdown 文本），内层 `.md-table-wrap` 限制 `max-width: 100%` 并启用局部横向滚动，不设高度上限、不引入嵌套纵向滚动条；单元格通过 `th::after` 零高度撑宽建立最小列宽避免窄窗口下多列挤成单字竖排，长行内代码支持任意断点折行，完整适配星核/霜蓝双主题、高对比度模式与语言无损切换。详见[聊天 Markdown 表格计划](../development/features/chat-markdown-tables/plan.md)与[编程协作者 Markdown 表格计划](../development/features/worker-markdown-tables/plan.md)。

数学公式支持 `\( … \)`、`$ … $` 行内及 `\[ … \]`、`$$ … $$` 块级语法；美元语法采用保守边界以避免价格误识别。分词先隔离代码和数学内容，再处理普通 Markdown。共享解析器识别至少三个反引号或波浪号组成的代码围栏，结束围栏要与起始符号相同且不短于起始围栏。闭合公式按源码/模式缓存，流式未闭合、错误及超限内容按原文展示；代码不转换。KaTeX 使用 `trust: false`、独立宏状态及有限展开/尺寸，另限制公式长度/数量、输出节点与缓存规模；不允许链接、外部图片或消息提供的 HTML。排版节点仅由受控渲染器产生，错误内容通过 textContent 展示，原始消息存储与复制不变。长公式局部横向滚动，字体和脚本/CSS 随包加载，CSP 仅增加所需的本地字体支持。

快捷输入通过 `@` 选择角色，根据稳定身份继续原会话。本机和跨节点共用图文输入、回复、历史与工具展示，连接和送达状态反映网络差异。成员权限设置用于管理发起设备的审批权限，用户在桌面会话中作出决定。见[会话设计](../assistant/conversations.md)和[发起设备上的人工确认](../node/design.md)。未知内容块以安全占位提示，不执行内嵌指令。

## 聊天发送反馈与提示词状态

聊天界面移除提示词注入与应用状态的提示元素和渲染逻辑；底层仍保留观察与轮次元数据，未来 Web 诊断展示单独规划。发送/运行信息使用固定单行状态区，长提示省略，完整内容通过标题保留；状态变化不挤动消息历史。相关发送时序与布局验证见[发送稳定性与完成提醒](../development/features/chat-completion-attention/plan.md)。

发送立即展示有界本地气泡，并同时清空输入区显示，不等待冷连接、创建会话或持久接收回执。编辑器暂时保留该修订的待确认原文，主进程草稿仍可用于 UI 故障恢复；普通快照、展开/折叠与窗口调整不把显示清空误记为用户删除。用户继续编辑后由新草稿及新修订接管（即使再次输入相同文本）；迟到确认或失败恢复均不得覆盖新编辑。明确拒绝或发送前失败时，仅恢复仍属于该操作的原文；未知送达保持气泡核对，不自动恢复成可重发草稿。原生历史到达后按请求/轮次/消息身份合并。正常接收不增加成功标签，异常状态显示在对应用户气泡下；未知送达不自动重发。提示词适配状态仅保留在底层元数据，不进入聊天展示。Enter 发送、Shift+Enter 换行、Ctrl+Enter 保留兼容；IME 组合与候选确认过程优先于发送，重复按键不重复提交。完整读取按钮仅依据可见正文缺失，读取失败保留已有文本。

## 聊天连接状态标签

启动期间助手尚未通过历史只读检查时保持连接中。历史请求等待恢复时显示“正在恢复会话”，保留已缓存正文及草稿。若恢复失败，给出可操作的刷新提示，避免让用户误判为发送状态未知。

会话栏在对话 ID 后保留独立状态，以状态点加文字表示连接中、已连接、无法连接；已连接时只显示绿点，文字保留给读屏。深色主题采用 #EAB308、#22C55E、#F87171，浅色主题采用 #856A00、#15803D、#DC2626，保持黄色、绿色、红色语义及文字可读性。状态通过 role=status 通知读屏，不提供原因 tooltip。连接状态不参与发送按钮准入或改变回复动画。

展开且可见时开始连接，之后每秒读取一次本地连接快照；刷新允许显式重连。折叠或隐藏停止状态读取，恢复立即读取。连接调用与状态轮询串行，迟到回复由可见性代次隔离；不调用模型、不自动重发。首次折叠呼出仍仅恢复会话元数据。

## 助手工具设置与聊天活动

[tool-settings.mjs](../../web/tool-settings.mjs)在“设置 → 助手”呈现“允许助手调用工具”总开关；开启且平台支持时展示基于同一专用人工权限 API `/api/workspace/permission` 的“按需询问（推荐）/ 自动允许（极速）”两档单选及“已始终允许的项目”一键移除清单（空时隐藏）。总开关点击即保存（切换 `toggling` 状态与信任策略写请求 `saving` 隔离，并按规则 ID 原位复用清单 `<li>` 行，使变更模式或逐条移除规则在途期间开关状态保持稳定且 `#assistant-tools-trust` 区域不坍塌导致底部保存区跳动），独立于模型和节点设置的保存表单，不产生其他字段的未保存标记。读取和保存期间禁用重复操作；设置关闭、重开和会话失效均通过代次忽略旧响应。保存响应丢失后读取权威权限，无法确认时禁用开关并提示重新打开设置。普通关闭状态仅显示用途说明，错误用用户可采取动作的语言表达，不展示内部状态码。

常用界面以普通用户完成任务为目标，不为展示能力完整而加入低频调试或维护控件。移除独立文件对话框及目录、搜索、活动详情、产物、文件版本和恢复表单；公共 CLI/MCP 的文件读取、版本恢复、活动查询与未知操作核对继续使用同一共享服务。权限管理仍为人工操作，不因界面精简交给模型。

[chat-tool-group.mjs](../../internal/quickinput/assets/chat-tool-group.mjs)、[chat-activities.mjs](../../internal/quickinput/assets/chat-activities.mjs)、[chat-approval.mjs](../../internal/quickinput/assets/chat-approval.mjs) 与 [chat-renderer.mjs](../../internal/quickinput/assets/chat-renderer.mjs) 在桌面聊天将连续工具调用按稳定首条 call ID 归组折叠并按稳定 call ID 原位合并活动、复用节点实例，模型 progress 与实际工具状态分开。当组内存在活动处于 `awaiting_approval` 且票据仍为 `pending` 时，无论工具列表是否折叠，均于单行摘要下方的独立审批槽内展开无术语确认卡片（`本对话允许` / `仅本次` / 条件`始终允许` / `不允许`），通过按决策键复用的稳定 `<button>` 节点、胶囊变化对比及审批卡缓存使按钮在 500ms 轮询、`relocalize()`、折叠/展开切换及瞬态气泡转落盘消息期间保持同一 DOM 引用，避免按压中途重建导致首次点击被吞；用户处置或结束后立即收起，`.chat-session-bar` 在 `turbo` 模式下显示轻量 `#chat-turbo-badge` 提示徽标。关闭或隐藏界面停止刷新与本地读秒计时，轮次仍由节点继续。详细活动和 unknown 核对通过公共接口提供，核对记录依据且不重放/撤销文件。模块与样式进入嵌入资源白名单，文案从统一词表生成，语言切换保留当前权限状态、展开/折叠状态、卡片按钮交互态与在途操作。

## 桌面协作面板（Codex Desktop 与 Antigravity App）

### 流式 Markdown 与增量实时预览

运行中实时预览采用[三方能力协商的增量同步机制](../development/features/desktop-panel-incremental-preview/plan.md)：节点 `panelWorkers` 与 MCP `PanelHostInfo` 同时声明 `preview_incremental: true` 后，前端按 `preview_mode: "incremental"` 与不透明游标 `preview_cursor`（`"<segmentSeq>:<byteOffset>"`）增量拉取当前活跃段（服务端内存缓冲上限对齐终答 `MaxResultBytes = 2 MiB`，单响应切片上限 `32 KiB` 并按整包预算无损回退游标，追平后静态轮询仅传空增量；折叠最新轮次时通过 `preview_mode: "skip"` 零字节跳过预览且不推进未展示游标）。未协商成功（任一方为旧版）时前端严格省略新字段，节点回退旧版全量快照语义并在超预算时如实标记 `preview_truncated`。单次 `refresh()` 在首请求外执行最多 8 步有界前向追赶（批次内合并渲染、受 `isVisible`/`root.open`/`disposed` 守卫、追赶中合并旁白后补刷日志并重新判定 `logs.confirmed()`、转终态立即进入终态收尾），未追平时由 `hasMore` 独立保持 450ms 快速轮询且不提前显示截断提示。[侧栏 Markdown 视图](../../web/panel/desktop-panel-markdown.mjs)在正文、截断状态或语言变化时，使用共享 Markdown 渲染器在文档外生成结构。代码保护、表格解析、行内样式和超限回退（超过 `65,536` UTF-16 码元或 `2,048` 标记时无损回退 `<pre class="md-plain-text">` 并以 `appendData` 增量追加）与静态结果共用。原始 HTML 按文本处理，数学解析保持关闭。

视图复用已显示的行、单元格、代码容器和工具栏。自适应吐字按排版后的正文推进，行边界和代码框占一个显示位置，分隔语法与按钮文案不参与计速。动画帧只插入新节点或追加文字，不重新解析整篇。表格按列均分可用空间，单列至少 104 CSS 像素，长命令在格内折行，宽表局部横滚。某个表格或代码块在当前批次的内容全部显示后才启用其复制按钮，避免把尚未显示的内容复制出去。

疑似表头从第一个未转义的列分隔符起暂存，分隔行列数匹配后直接进入网格。没有起始竖线的表头保留已显示的第一列文字，确认后原位改排。排除表格时恢复普通 Markdown。动画追上本批预览时仍可能收到后续文字，仅在源预览抵达 `2 MiB` 截断末尾（或旧快照模式明确截断）时立即展示未决尾部并显示截断提示。换段（含清空后同 `ItemID` 重启触发的新 `segmentSeq`）或正文被重写时清理旧视图。阶段说明和结果以节点返回的实际内容静态展示，结果首屏到达时即同步移除预览，无需等待其余日志页或后续结果分页；清空预览前捕获有界（至多 64 项）已横滚表格/代码块快照，运行中因候选终答进入旁白清空预览时保留待裁决快照，待终态 `syncAnswerItemIDs` 完成后在 `createAnswerScrollHandoff.onLoaded` 中按两重显式守卫裁决——命中真正非终答旁白（`isConfirmedNonAnswerCommentary`）或多块拼接终答后段（`isLaterMultiBlockAnswer`，`index > 0`）时立即放弃移交，其余单块或首块终答经双向前缀匹配与块正文校验恢复横滚位置，正式答案每次“加载剩余内容”重绘前先保留当前已显示块的实时横滚位置，重绘后优先恢复当前块位置再继续恢复尚未出现的预览交接项，不同源、完成或过期后立即释放快照。见[流式 Markdown 计划](../development/features/desktop-panel-streaming-markdown/plan.md)、[增量实时预览同步计划](../development/features/desktop-panel-incremental-preview/plan.md)与[Claude Code 协作者接入计划](../development/features/desktop-panel-claude-code/plan.md)。

侧栏的提示词、阶段说明、预览与结果共用[复制逻辑](../../web/panel/desktop-panel-copy.mjs)。点击时在当前文档执行浏览器复制命令，仅在本次 `copy` 事件写入 `text/plain`，随即解除监听，保留原有选区和输入框内容。命令失败或事件未写入时再尝试异步剪贴板。两者都不可用时提示手动复制。沿用协作者单次 64 KiB 的 UTF-8 上限，不读剪贴板，不经 MCP 转发。

### 面板组件与宿主

[共享面板](../../web/panel/desktop-panel-app.mjs)的 `renderBrand` 按当前协作者的 `worker.harness_id` 同步更新名称和图标。标题区内嵌 [Codex、Antigravity 与 Claude 的彩色 SVG](../development/features/desktop-panel-ux-polish/plan.md#协作者应用图标)（其中 `claude-code` 图标来自同一锁定包 `@lobehub/icons-static-svg 1.107.0` 的 `icons/claude-color.svg`，MIT 许可，SHA-256 `a3101f3047a119aa11825ad9369510f0c472428c8c52d420e31bc62db44a8364`），未知类型和空列表沿用通用星形。图标为装饰元素，读屏使用相邻名称。宿主标签图标保持原样，面板无需访问网络或本机应用目录。

Codex 的正常页面和开发诊断页共用引导页，`ui/initialize` 只声明 `fullscreen`，与[自动化资源声明](../automation/design.md)一致。Antigravity 直接加载的页面仍声明 `inline` 与 `fullscreen`。宿主明确报告 Codex 视图进入 `inline` 时，页面隐藏正文与输入区，暂停轮询并停止报告可见待办。宿主未指定固定高度时通过桥发送 `ui/notifications/size-changed`，将已收起的内容高度报告为零，兼容没有这个入口的旧引导页。收到 `fullscreen` 才恢复显示和补读原任务，保留草稿。主题、语言等不带显示模式的更新不改变该状态。宿主没有提供显示模式时保留原有可见性判断。页面不主动请求新标签，无法移除宿主保留的工具卡片外框。见[侧栏显示验证](../development/features/codex-panel-fullscreen/plan.md)。

[开发热读](../development/features/desktop-panel-hot-reload/plan.md)通过 `os.OpenRoot` 限制在可信工作树内。同一宿主的同源目录和内嵌资源逐字节一致。Antigravity 直接挂载，初始化失败时由下一次刷新重新握手，打包错误返回独立诊断页。Codex 采用[引导页与业务模块分离](../development/features/codex-panel-bridge-reload/plan.md)，每次启动先用同一座桥握手并回读固定 URI，只挂载本次回读的 v1 JSON 载荷。布局来自剥离样式和脚本占位的受信模板。诊断只按文本展示，保留桥以响应 ping、主题变更和销毁，不触发业务请求。模块以当前文档的 CSP 和 nonce 执行，在专用脚本节点上登记挂载工厂，三秒未登记就停止并提示重开。挂载成功后才移除引导样式，异常时错误提示仍有基础排版。桥在视图首次连接时一次性交付早到的上下文与首开目标，首轮加载消费目标。页面销毁或失权清理监听、请求和业务数据。

协作面板按“纯状态归约 → 薄视图 → 可替换宿主传输桥 → 极薄启动入口”四层解耦（详见[桌面协作面板架构重构计划](../development/features/desktop-panel-architecture-refactor/plan.md)与 [Antigravity App 接入计划](../development/features/antigravity-desktop-codex/plan.md)），并由零 npm 运行期依赖的确定性模块作用域打包器 [panel_bundle.go](../../web/panel/panel_bundle.go)（`DesktopPanelHTML(callerID)`，共享服务 `codex` 与 `antigravity`）从各自的模块入口 自动发现静态相对 `import`、拓扑排序、校验每个命名导入均存在于目标导出表并将每个模块包进独立闭包作用域后内联为单页 HTML（显式拒绝 `export default`、`export let/var`、单语句多声明 `export const a = 1, b = 2`、`import * as`、`export * from`、动态 `import()` 与循环依赖，并经真实 Node 启动校验至发出 `ui/initialize`）：

- **零 DOM 纯状态层**：[desktop-panel-state.mjs](../../web/panel/desktop-panel-state.mjs) 集中管理目录选择/首开竞态/跨页保选/未读标记、首页刷新重叠合并与超一页断档重置（复用 [workers-timeline.mjs](../../web/workers-timeline.mjs) 的重叠判断）、单轮日志/commentary/预览/缺口与终答条目去重状态机（过滤 `final_answer` / `reasoning` / `approval_mode` 日志及服务端 `answer_item_ids`，同步维护有序 `answerItemOrder` 并提供 `isConfirmedNonAnswerCommentary` 与 `isLaterMultiBlockAnswer` 供终态滚动交接裁决，并在运行转终态时同步通知视图撤销已渲染的候选终答行且不误报缺口）、按 Worker 隔离的失联操作核对状态（`createActionReconciler.finish` 按回执 `delivery_mode === "tool_boundary"` 产出专用本地化提示键 `web.desktop_panel.submitted_tool_boundary`）、双侧审批准入判定（`host.review_available && item.can_review`）及按 `worker.supports_steer` 区分的输入区模式；[workers-action-log.mjs](../../web/sharedweb/workers-action-log.mjs) 作为侧栏与主 Web/管理端共享的零 DOM 动作归并引擎，仅对具名工具/审单/人工交互类别按类别命名空间键（`tool:` / `review:` / `interaction:`）合并，无 ID 记录、历史无状态人工交互及 `commentary`/`steer` 等独立正文始终保留独立 `seq:` 行（不误合并 Claude 同消息多文本块或误标历史等待行），在整轮范围按 `firstSeq` 定位、`lastSeq` 演进且逐字段按“优先级 + 序号”幂等合并双向分页事件（支持逆向补页重定位归位与空组清理，执行“无状态 < 活跃 < 完成 < 失败/拒绝/非零退出码”单调状态优先级、保留拒绝原因与发起对象、仅对具名工具记录在起止摘要不冲突时安全剥离存量 ACP 已知旧后缀并识别 Codex 组合原生耗时与计算有效耗时，并由 `actionPresentationPhase` 与 `resolveActionPresentation(action, {turnState, hasMoreForward})` 在不覆写 `rawStatus` 的前提下仅于 `TERMINAL_STATES && !hasMoreForward` 清理残留运行态，使空轮询跳过全量动作行遍历，仅返回结构化状态、完整静态翻译键与参数）；[desktop-panel-stream.mjs](../../web/panel/desktop-panel-stream.mjs) 独立承载动作折叠分组判定与「动作 / Actions」汇总统计（`isToolGroupEntry` / `summarizeToolGroup`，按合并后的逻辑动作列表计数并在运行中按 `lastSeq` 最大活跃项前置透出当前动作）以及自适应速率渐进吐字控制器（`createAdaptiveTextStreamer`，按 UTF-16 码点安全边界推进，融合不对称 EMA 到达速率、分档积压追赶时域、平滑速度阻尼、首屏长文本直出阈值、减少动态效果直出及隐藏停帧/恢复直达）；
- **视图与跨端复用**：[desktop-panel-turn.mjs](../../web/panel/desktop-panel-turn.mjs)、[desktop-panel-events.mjs](../../web/panel/desktop-panel-events.mjs) 与 [desktop-panel-input.mjs](../../web/panel/desktop-panel-input.mjs) 分别承载单轮时间线、动作行/分组块归位视图与输入/待办表单（动态交互卡片置于独立子容器 `#question-items`，不依赖兄弟索引；审批卡片完整渲染工作目录、分列读写路径、网络授权与截断指引，提问校验与操作完成提示均保留当前词条键 `activeMessageKey` 在运行期语言切换时原位重译并在纯文本提示/清空/切轮时清除；轮次处于或进入终态时（含操作回执晚于终态轮询到达的竞态场景）将 `submitted_tool_boundary` 自动切换为终态提示 `submitted_tool_boundary_ended`，并清除非续问操作（`cancel`/`steer`/`reply`）的 `submitted`/`stopped` 提示（保留终态续问 `send` 的 `submitted` 提示直至新轮次到达））。单轮事件流（`panelEvents`）将 `commentary` 与 `steer` 直接外显，忽略纯元信息 `approval_mode`，把其间连续动作归入默认折叠的 `<details class="tool-group">`（左侧旋转下拉箭头与本地化「动作 / Actions」汇总文案，按 turn 级 `item_id` 原地更新单行 DOM 状态/颜色/耗时/摘要、跨阶段说明原位回填与逆向补页按 `firstSeq` 移动归位并清理空组，在无新行仅高度变化时仍触发贴底跟随，跨增量追加、终答去重相邻合并与 `relocalize()` 原位保持展开态；分组 `data-tone` 仅着色 `.tool-group-summary`，`.tool-group-body` 隔离为默认前景色 `var(--fg)`，确保无 `item_id` 且无状态的历史审批条目保持中性色，而组内各动作行按自身 `data-tone` 显示红/绿/黄状态色）；`.live` 活跃区采用持久节点与 `.live-dots` 三点步进 CSS 动画（`.` → `..` → `...`，避免轮询重绘跳帧，在根 `data-paused="true"` 时暂停、`prefers-reduced-motion: reduce` 时静态显示），并驱动 `createAdaptiveTextStreamer` 逐字从左到右、从上到下显现预览正文（底部跟滚期间随增高自动贴底，折叠/销毁时取消动画帧）。面板与主 Web 共同复用共享文本分页状态模块 [workers-text-page.mjs](../../web/sharedweb/workers-text-page.mjs)（保留 `expired`/`reachedEnd`/`isFallbackPreview`/`partial`/`partialOutput` 全量语义）、[worker-interaction-model.mjs](../../web/sharedassets/worker-interaction-model.mjs)（含单题 `multi_select && is_other` 统一归并）、[workers-markdown.mjs](../../web/sharedweb/workers-markdown.mjs)、[workers-action-log.mjs](../../web/sharedweb/workers-action-log.mjs)、[workers-turn-logs.mjs](../../web/workers-turn-logs.mjs)（对全部四家受控协作者统一按共享归并模型原地更新动作行、展示结构化状态/退出码并按红/绿/黄状态着色，在轮次终态/结果到达/语言切换重建详情时原位复挂既有日志容器与行节点）与 [workers-context.mjs](../../web/sharedweb/workers-context.mjs)；主 Web [workers-interactions.mjs](../../web/workers-interactions.mjs) 与右下角浮窗 [worker-action.mjs](../../internal/quickinput/assets/worker-action.mjs) 同步在审批卡片中完整展示工作目录、写入路径、读取路径（无分列时回退 `paths`）、网络授权目标、未明范围提示与可展开全文命令（并统一经 `distinctApprovalSummary`（以及 Codex 原生表单侧同名逻辑）跳过与 `command` 相同、为其截断前缀或仅带工具/Shell 前缀（如 `Bash:`、`pwsh:`）的重复 `summary`；Web 端包裹于有界可滚、子项不收缩且长路径折行的 `.workers-int-scroll` 内、保持操作按钮固定可见不被 `.workers-dialog` 裁切；浮窗遵循 `hostipc` 帧预算完整透传单条 32 KiB 内命令与 `.action-paths` 局部滚动，超限时按 UTF-8 边界截断并显式标记 `details_truncated`、禁用允许按钮并引导前往 Web 查看全文），作为面板超 18 KiB 截断与不支持宿主表单时的完整人工审查入口；
- **宿主抽象、主题融合与启动入口**：[desktop-panel-app.mjs](../../web/panel/desktop-panel-app.mjs) 导出无顶层副作用的 `mountDesktopPanel({dom, createTransport, doc, win})` 工厂（通过 `createTransport` 回调工厂注入 [PanelTransport](../../web/panel/desktop-panel-bridge-mcp.mjs)，宿主信息由 `open`/`workers` 响应同步，且当前停用清理假设面板独占其 iframe 文档并替换 `doc.body`），在 `onContext` 中优先于 locale 提前返回处理主题与 SEP-1865 白名单 `styles.variables`（含 `--font-mono` 映射、换肤清理旧变量、纯语言更新保留色板，配合 [desktop-panel.css](../../web/panel/desktop-panel.css) 的 `var(--color-*, light-dark(...))` 回退贴合 Antigravity 主题且保持 Codex 视觉不变），并缓存最近显示错误 `lastFault` 在 `relocalize()` 时原位重译可见错误（初始加载失败时同步隐藏 `#empty` 加载占位，避免空白对话触发 `thread_required` 时顶部滞留“正在刷新…”，恢复加载后自动还原正常空态或列表）；在 `#workers` 下拉选择器上采用文档级捕获模态追踪与白名单 `data-keyboard-focus="true"`（默认关闭 `#workers` 的 `:focus` / `:focus-visible` 外框，仅键盘导航显式标记时绘制，指针切换后同步并次拍双保险 `blur()` 避开原生弹框重聚焦），并将可见性变更透传至根 `data-paused` 与单轮吐字控制器；活跃流式吐字期间以 `450ms` 轮询获取增量速率（普通活跃任务维持 `1000ms`，空闲维持 `4500ms`）；[desktop-panel-bridge-mcp.mjs](../../web/panel/desktop-panel-bridge-mcp.mjs) 实现 MCP Apps JSON-RPC `postMessage` 传输桥（识别宿主资源卸载返回的 `has no enabled MCP App` 与 `panel_read` `permission_denied` 并立即执行 `dispose(); onClose()` 清屏停用），便于后续接入其他桌面宿主或测试替身；
- **参数化词表与设置解耦**：桌面面板词表统一归入 `web.desktop_panel.*`（共享审批字段语义标签归 `common.worker_action.*`），静态 HTML 的 `data-i18n*` 仅绑定零参数中性键，含 `{host}` / `{harness}` 的文案在获知宿主名或目标名后由 JS 显式渲染并在 `relocalize()` 中原位更新；[harnesses-settings.mjs](../../web/harnesses-settings.mjs) 仅凭服务端下发的布尔 `desktop_panel_enabled` 与 `desktop_panel_review_supported` 渲染面板开关与提示文案，统一传入 `{host}` 参数，不硬编码宿主 ID。

协作面板在插入新轮次以及更新最新轮的日志、预览和结果之前判断正文是否接近底部。只有仍在跟随时才滚到更新后的末尾，等待数据期间手动上滚也会暂停跟随。离开底部时在正文下方悬浮显示“回到最新”，滚回底部或点击按钮恢复跟随。按钮不改变正文高度，不触发派发或额外读取。切换协作者时按新列表定位，加载更早的历史不强制跳转。

WEB-HARNESS-09 的面板与整页 Web 共用节点的任务和审批状态。桌面开关只改变是否提供视图，安装依托现有受管 MCP。视图通过 `PanelTransport` 宿主桥调用本机工具。新建或恢复视图时按当前线程取得协作者和轮次列表，只对展开内容取得详情，按序号补读日志与阶段说明（终态补读会按 `after_seq` 有限页循环拉取前向日志，若超单次页限或遇瞬时错误，后续刷新会继续补齐已展开且未完成的旧轮），正式结果按游标续读。初始化握手独立于面板是否可见。页面转入后台或嵌入区域离开视口时停止定时读取，恢复显示时立即补读。宿主明确发送的更新仍可触发读取，隐藏期间不回报正在展示的请求。切换选择、执行操作和更新时核对数据归属，保留用户的阅读位置与输入焦点。

首次自动打开时，若首屏加载完成前收到派发结果，且轮次仍匹配当前对话中该协作者的最新记录，优先展示该协作者。用户手动选择优先。刷新时如果目标协作者移到了后面的分页，继续读取，直到找到目标或到达目录末尾。后续派发不依赖宿主再次通知，面板可见时轮询目录，标记其他协作者的未读活动。关闭后可用侧栏中的 Asterhand 入口重新读取。

原生对话与面板各自更新。面板不发送模型消息，查看提问不认领或延期。对支持运行中插话（`supports_steer === true`）的正在执行轮次可同轮插话，不支持时禁用运行中提交并提示等待本轮结束；后续提问复用原 Worker，停止须明确原轮次。仅在宿主支持表单（`host.review_available`）且目标审批完整可审（`item.can_review`）时显示审批按钮并回报 `visible_requests`，点击才打开宿主原生必选表单。选择“暂不处理”并提交可关闭表单，原请求仍可再次打开。只有明确允许或拒绝才交给节点裁决。普通问题按共享校验结果区分未填写与缺必填答案，修改答案时同步更新已有的错误提示。Web 照常接收人工请求。面板结合页面可见状态和嵌入页面在视口中的实际显示区域判断是否可见，随详情刷新回报已展示、可处理的请求标识。关联审批和普通问题进入人工队列后，6 秒内没有对应展示回报才弹浮窗；目标不支持面板审批时不抑制浮窗。停止刷新后仍未解决的请求恢复浮窗。免审和秘密输入仍仅通过原入口处理。桌面原型的依据和验证边界见[实验方案](../development/features/codex-desktop-antigravity/preflight.md)。

## Coding Harness 设置与 Worker 观测（Milestone 1—4.1 已实现并通过本机用户验收）

对应[多 Coding Harness 中介计划](../development/features/multi-harness-broker/plan.md)与 `WEB-HARNESS-01`—`04`，前端按原生 ES module 拆分独立模块（[harnesses-settings.mjs](../../web/harnesses-settings.mjs)、[workers-panel.mjs](../../web/workers-panel.mjs)、[workers-interactions.mjs](../../web/workers-interactions.mjs) 与独立样式 [workers.css](../../web/workers.css)）并纳入 `web/embed.go` 嵌入清单：
- 「设置 → Coding Harness」经同源认证人工接口（`/api/harnesses/*`）展示全部四家本机 Harness 的发现状态、版本与路径，支持折叠式内联手工路径编辑，按实际能力展示权限开关（`worker_managed` 控制被调用开关，`workspace_write_level` 决定写入子开关）与活跃/待核对轮次操作，不要求用户在 Web 中逐个项目手工登记委派目录（任意常规本地项目直通协作，底层自动按规范化路径隔离并拦截系统/凭据敏感目录）；
- 页面保持极简无内部实现噪音并采用原位局部 DOM 复用：不常驻展示底层 MCP 或令牌实现状态、不出现内部代称或冗余吊销按钮（关闭全部发起方开关即自动吊销凭据并清理外部接入）；切换单个开关仅更新该控件本身而不引起无关卡片/文本闪烁；仅在外部配置冲突或同步失败/偏离时按需显示异常提示与「接管配置 / 重新接入」修复入口，绝不静默覆写或备份第三方凭据；刷新采用带图标按钮原位旋转指示，避免加载文本造成页面高度跳动；
- 顶栏「编程协作者」入口打开固定高度的双栏观测对话框（`/api/workers/*`，与 `workers_*` CLI/MCP 共用 `internal/workers.Service`），展示活跃与已归档 Worker 列表（统一左对齐名称与右对齐状态徽章、当前生效审批模式及撤销「本会话免审」入口）和选中 Worker 的右侧详情头部（展示访问档位，以及当 `memory_mode == "disabled"` 时经统一词表生成且同时适用于只读与可写 Worker 的「无记忆 / Memory off」徽标）、顶部同步待处理审批/提问队列条（由 [workers-interactions.mjs](../../web/workers-interactions.mjs) 独立托管，并与桌面交互浮窗 [worker-action.mjs](../../internal/quickinput/assets/worker-action.mjs) 共用跨端纯逻辑模型 [worker-interaction-model.mjs](../../web/sharedassets/worker-interaction-model.mjs) 收口 400ms 跨项防误触判定、命令换行阈值、风险分级、工作目录短名、问题归一化、秘密保留态判定及答案收集与必填校验，DOM、计时器、IME 与秘密缓存留在各端视图层，桌面端校验缺少必填项时按 `secretInputs -> questionInputs -> questionChips` 聚焦首个缺失控件；展示主控核实中倒计时与主控附带核实说明 `escalation_note`，允许人类随时提前抢答；对 `is_secret` 秘密提问渲染 `<input type="password" autocomplete="new-password">` 且秘密文本与秘密选项均采用仅限当前卡片生命周期的隔离状态、绕开普通内存草稿，切卡/提交/关闭立即销毁卡片 DOM 并重置渲染缓存确保重开后无残留值且可正常提交，同一秘密卡片保持激活期间其他 Worker 新增排队请求仅原位刷新页头与状态而不清空正在输入的秘密值；400ms 跨项防误触计时器与面板轮询计时器完全解耦，普通刷新与 `schedulePoll` 保留当前请求的保护期限，仅队列清空或关闭面板时清理）、轮次列表、Git/非 Git 工作树变更快照（含脏基线与外部并发修改提示）、结果正文或中断部分输出预览、打开期间持续增量轮询（单次请求失败不中断轮询链且弹窗内展示错误状态）叠加 `/api/stream` `workers` 事件即刻同步且原位追加不跳滚动条的结构化工具活动与 `steer` 插话日志流、单次原子切换右侧详情以及停止/对账/人工关闭/归档操作；主页面启动先完成 `/api/info` 即刻就绪并在后台异步并发探活 `/api/peers`，避免离线对端阻塞首屏连接态；右下角同步提供单一「待处理交互浮窗」（复用 `d6e4b7b` Z 序晋升校验、弹出 `SWP_NOACTIVATE` 不抢焦点且点击后支持中文 IME 输入、支持展示主控附带核实说明 `escalation_note`、对 `is_secret` 秘密提问的文本与选项同样遮蔽隔离并绕开普通草稿且经 IPC 透传标志、锚定底端使本地命令通知在上方按 `height + 12px` 避让、高度变化期间采用两阶段隐身显影消除扩高闪跳），桌面浮窗与 Web 队列条在队列自动前移切换条目时均施加 400ms 跨项防误触保护并共用服务端 `request_id` 幂等仲裁器实时消除已处理条目；全站模态弹窗统一挂载 `trapDialogWheel` 与外层滚动锁定，防止鼠标滚轮穿透到底层 Web 页（放行 `Ctrl+滚轮` 缩放）。
- 「编程协作者」详情区由[时间线控制器](../../web/workers-timeline.mjs)管理轮次数据，[轮次视图](../../web/workers-turn-view.mjs)与[轮次详情状态](../../web/workers-turn-detail.mjs)复用共享文本分页模块 [workers-text-page.mjs](../../web/sharedweb/workers-text-page.mjs) 渲染列表和详情（对应 `WEB-HARNESS-05` 与[编程协作者轮次时间线计划](../development/features/worker-turn-timeline/plan.md)），[workers-panel.mjs](../../web/workers-panel.mjs) 保留 Worker 选择、轮询与数据装载：面板严格按时间线实例实际绑定的 `timeline.workerID` 判定复用，并在加载成功后原子切换标题、汇总、时间线与操作目标（跨 Worker 切换失败时清空旧 Worker 详情以防串页误操作）。时间线控制器为首页刷新、筛选切换与“加载更早”维护统一的查询纪元、单调首页请求序号 `headSeq` 与缓存所属筛选 `itemsFilter`（两条首页读取路径共用 `applyFirstPage` 合并规则并忽略迟到的旧首页快照；切换筛选立即清空旧筛选行与游标，仅在同筛选且存在重叠时合并旧尾部，发生断档时重置为新首页游标以允许补读中间轮次）；“加载更早”与“只看异常”调用 `/api/workers/turns`，标题栏（`.worker-turns-head`，含带图标的「折叠全部」与「全部 / 只看异常」筛选器）在桌面端随 `.workers-detail` 局部吸顶常驻（不透明复合底色防透字、轮次项配置 `scroll-margin-top` 防焦点遮挡、窄屏回退随流滚动，切换筛选时若已滚过概要区则对齐回列表顶部；「折叠全部」按当前可见列表是否存在展开项自动启禁，点击仅收起当前可见列表中的展开轮次且保留已拉取详情缓存、不随轮询反弹）；展开轮次时经 `/api/workers/logs` 取完整轮次、日志与可读终态输出首页（复用 `CanReadStoredResult` 同时覆盖完成终答与非成功终态留存的 `partial` 部分输出），增量日志刷新保留在途或已翻页的 `result` 分页对象身份以免覆盖续读结果，长正文、部分输出和任务说明经 `/api/workers/result`（`part=answer|prompt`）按游标续读（独立记录是否已读达真实末尾 `reachedEnd`：续读与增量日志过期通知任意先后交叠时均保留实收文本并收起已失效的续读入口，迟到末页补齐全文时展示真实清理状态，仅当最终仍缺少后文时显示已加载前缀提示）且同时保持 `.worker-prompt-block`（160 px 上限）与 `.worker-answer-block`（340 px 上限）的滚动位置；内层文本块 `.worker-code-block` 与日志框 `.worker-logs-box` 不设 `overscroll-behavior: contain`，允许无溢出时直接滚动及滚到底后自然续滚右侧详情区 `.workers-detail`，由弹窗与左右分栏容器统一阻断向主页面穿透；日志按原始 `after_seq` 游标拉取并经共享归并器 [workers-action-log.mjs](../../web/sharedweb/workers-action-log.mjs) 在展示层按 `item_id` 原地合并动作行、驱动变更版本 `logRev` 原位更新（不依赖展示行数增长，且详情因轮次转终态、结果到达或语言切换重建时复挂既有日志容器与行节点，保持 `has_more` 按钮、滚动位置及四家统一红/绿/黄状态着色，读完的终态轮次不再重复请求）；先打开零轮次 Worker 时延后首次默认展开标记直至首条轮次到达（即使到达时已完成亦自动展开首轮）；Worker 头部操作栏与汇总时长计数器独立原位刷新（`wall_seconds` 递增不替换“关闭协作者”或角色提示按钮），关闭期间切换语言同步失效时间线本地化缓存以确保重开即显示新语言。时间线在列表成员变更时以 `Set` 线性清理缓存视图，展开详情通过单调版本号 `bodyRev` 判断是否重建，避免无变化轮询重复序列化长文本。行内序号、耗时与时间使用等宽数字列，并统一基线对齐。
- 「编程协作者」点时上下文共享观测由独立模块 `web/sharedweb/workers-context.mjs` 负责（对应 `WEB-HARNESS-06` 与[跨 Harness 点时上下文共享计划](../development/features/worker-context-sharing/plan.md)），由 [workers-panel.mjs](../../web/workers-panel.mjs) 在 Worker 详情头部引入并随语言切换原位重绘（不改动 `web/workers-timeline.mjs`）：仅根据 `Worker.context_snapshot` 渲染五态本地化徽标（`pending` / `dispatched` / `delivered` / `delivery_uncertain` / `expired`）及元数据摘要（来源、窗口数、冻结字节数、是否截断、告警），绝不向 DOM 输出原始快照正文，并随 `web/embed.go` 入包与静态模块闭包检查。
- 「编程协作者」列表多选与批量归档由独立模块 [workers-selection.mjs](../../web/workers-selection.mjs) 负责（对应 `WEB-HARNESS-07` 与[批量归档计划](../development/features/batch-archive-collaborators/plan.md)）：默认隐藏管理控件，点击工具栏右侧「管理」进入多选后高亮为「完成」，左侧栏显示全选空闲协作者与「归档所选」操作条并在底部按需展示失败/待确认结果；仅 `state === "idle"` 的协作者允许勾选，勾选不改变右侧选中详情；确认后按最多 32 项顺序分块调用同源接口 `POST /api/workers/close-batch`（`internal/app/workers_batch_close.go` 经 `DispatchHuman` 复用公共 `workers_close` 与操作日志幂等收据），成功项不保留提示并触发 `refresh()` 同步列表及右侧详情，部分失败不回滚成功项，传输中断停止后续分块并在结果区提供「核对原请求」按钮以原 `operation_id` 核对在途项，列表刷新通过 `listSeq` 丢弃旧快照，提交期间禁用关闭与模式切换。
- 「编程协作者」轮次富文本与 GFM 表格渲染由 [workers-markdown.mjs](../../web/sharedweb/workers-markdown.mjs) 复用共享 `web/sharedassets/markdown-render.mjs`、`web/sharedassets/markdown-table.mjs`、`web/sharedassets/markdown-markup.mjs` 与 `web/sharedassets/markdown.css` 承载（对应 `WEB-HARNESS-08` 与[编程协作者 Markdown 表格计划](../development/features/worker-markdown-tables/plan.md)）：「任务说明」「结果正文」及「中断前部分输出」以 `<div class="md-body worker-rich-block worker-prompt-block|worker-answer-block">` 安全渲染（关闭 `parseMath: false` 避免 Shell/代码 `$` 变量误识别为公式，不依赖 KaTeX），桌面管理工作区采用 `200px` / `min(460px, 50vh)` 阅读上限（浏览器兼容弹窗保留 `160px` / `340px`），均保持不设 `overscroll-behavior: contain` 的链式滚动及 `scrollTop` / `bodySig` 缓存稳定性；配合 `32 KiB` 分页续读将富文本退化阈值调整为 `65,536` UTF-16 码元与 `2,048` 标记（保留单表 `1,000` / 单块 `1,500` 单元格上限），超限无损回退 `<pre class="md-plain-text">`；顶栏「复制表格」「复制代码」经注入的 `browserActions().copy` 复制原文并遵守 `64 KiB` 上限，成功在按钮原地短暂反馈「已复制」，超限或失败在弹窗状态条与通知提示手动选中 Ctrl+C；「工作树快照」（`renderVCSSnapshot`）保持等宽路径块不变，避免误解析文件名。

## 管理应用壳与服务适配

[应用壳](../../web/shell/application.mjs)在发送就绪消息前挂接编辑器和消息订阅。视图首次进入时挂载，切页只停用已有视图。最小化改变可见性，保留编辑器和草稿。路由保存在内存中，聚焦当前命令不重填表单，跨命令激活在原视图允许离开且命令草稿检查通过后生效。取消时保留原选择。关窗由[关窗守卫](../../web/shell/close-guard.mjs)汇总草稿、录键、敏感输入和待核对提交，确认后释放订阅和编辑器再回复宿主。协作者的未提交回答、秘密输入、提交中操作和待核对批量归档也参与检查，守卫只接收标记与编辑版本。最小化时，只有需要用户确认的关窗请求才还原窗口。关窗保存失败会切回命令属性或角色高级设置，保留原稿并在全局显示错误。

从前台管理窗打开聊天或命令日志时，宿主先允许节点转交前台权限，再转发操作。关于页的日志目录与托盘一致，直接打开存放 `startup.log`、`error.log` 和 `launcher.log` 的节点数据目录。窗口坐标与尺寸在 DIP 和物理像素间双向就近取整，避免反复开关时累积偏移。

[管理传输](../../web/platform/admin-transport.mjs)对照 [Go 操作注册表](../../internal/managementipc/operations.go)选择已认证的浏览器客户端或私有桥。只有 [desktop-bridge.mjs](../../web/platform/desktop-bridge.mjs) 接触管理宿主的原生消息对象。标题栏读取平台、按钮位置和左侧安全区，快捷键按平台选择 Ctrl 或 Cmd。共享模块在自定义协议下用安全随机字节生成 UUID，并可在没有 Web Crypto 摘要接口时计算草稿指纹。

节点侧[按操作分发](../../internal/app/management.go)，不从管道接收任意 HTTP 路径或登录信息。凭据走独立的保存与删除入口，普通设置和截图设置经 `automation.human_call` 的 `settings_patch` 提交。角色创建可由本机用户显式开启工具，修改仍需对象修订。浏览器和管理窗共享热键、工作区和节点设置服务。录键身份绑定本次连接和页面，断开时只释放该连接的录键。

[响应消息](../../internal/managementipc/protocol.go)用信封字段 `failed: true` 表示请求失败。热键冲突和模型探活失败仍是可读取的业务状态，自动化调用保留自己的错误与收据。工作区设置修订冲突或忙时，桌面与 HTTP 返回同一错误码及 409 状态。节点按写入的领域发送 `changed`，同一轮刷新能合并多项变动。查看日志、停止运行、录键、检测热键与运行诊断不触发命令目录或设置的全量读取。

[命令编辑器](../../web/local-commands.mjs)在隐藏、加载详情、选文件或提交期间记住目录变更，恢复可见且空闲时合并读取摘要，保留选择、草稿与当前对象的修订。Worker 开始执行、结束、取消、核对或解决轮次时通知 Harness 设置页刷新活跃列表。结束通知在移除运行记录后发送，连续进度消息不触发刷新。Harness 设置页在确认或提交期间合并收到的变更，最后一个操作结束后补读一次，即使取消确认也会刷新。策略响应附带的轮次列表立即显示。

[设置中心](../../web/management-settings.mjs)按变更字段更新已加载的表单。

- 从另一入口归档角色后，恢复角色会解除只读并更新修订，保留未保存的名称、简介和人设。名称仍有草稿且没有排队或正在保存时，切换、新建或再次归档角色前都要确认放弃修改。更换节点默认模型或供应商也会更新角色页的继承选项。
- 快捷键的「应用」按钮和关窗检查都将手动输入与服务端最新按键比较。其他入口保存了相同按键时，表单更新修订并清除未保存提示。若按键不同，表单保留草稿并同步开关和主题。外部修改了按键时，首次应用提示冲突，用户可再次应用草稿。
- 密钥、供应商、模型或运行时变化后，模型页清除旧诊断并忽略迟到的响应。页面可见时只读取已有诊断，隐藏时等到下次显示再读。
- 「关于」从 `settings.get` 或 `GET /api/settings` 读取数据目录。初始化消息只向页面提供管理宿主自身的 WebView2 版本等公开信息，省略数据目录和受保护目录。版本缺失时再读取 `node.info` 中的快捷输入宿主版本。

浏览器和桌面[选择脚本](../../internal/app/commands_picker.go)都检查原路径与解析后的路径，拒绝本节点、同组兄弟节点及其他受保护目录。桌面拖放在读取逐项路径前拒绝超过 256 项的集合。STA 线程只提取 COM 路径并接收结果，单个后台任务负责解析路径、核对保护目录并读取元数据。关闭期间丢弃迟到结果。

[Worker 列表](../../internal/app/management_workers.go)按字节和条数分页，列表省略 `role_hint`，详情按需读取。待处理交互使用独立游标。审批列表变化时旧游标失效，调用方重新读取，单项的命令和授权范围保持完整。审批浮窗与管理窗使用同一服务按 `request_id` 认领请求，重复答复不会再次执行。

## 桌面管理中心与日志窗口视觉统一

启动器和命令行先按数据目录核对本机进程与节点健康，再经当前用户的激活通道唤醒管理窗。托盘和快捷输入的主页操作只聚焦窗口。命令配置和带命令标识的通知使用同一控制器转交目标，由内存路由处理草稿冲突。日志请求仍进入独立日志宿主。只有显式请求浏览器时才读取本地令牌并生成登录地址，外壳打开失败时也不回显该地址。无界面节点可通过显式浏览器入口管理。

对应 `WEB-MGMT-01`—`WEB-MGMT-08`、[实施计划](../development/features/desktop-management-center/plan.md)与 [ADR-003](adr/003-desktop-management-center.md)，管理界面在不引入第三方前端或桌面框架的前提下，沿零构建原生 ES Module + JSDoc TypeScript（`typescript@5.9.3`）升级为独立桌面应用壳：

- **共享样式单源化与窗口壳**：在唯一跨端共享包 `web/sharedassets` 抽离共享静态集合（含 `tokens.css`、`desktop-chrome.css`、`crypto-fallback.mjs` 与 `list-reconciler.mjs`，同步修正截图霜蓝底色漂移与 `data:image/svg+xml` CSP 冲突；外部协作面板独立归入 `web/panel`，管理宿主零依赖），由桌面管理主窗与独立日志窗共享；主窗默认 `1280×820` DIP（最小 `880×600`），通过宿主 `initialize` 下发的 `platform` 与 `chrome` 描述符驱动窗口控键布局与 `Ctrl`/`Cmd` 修饰键映射。
- **前端微内核与固定文档 URL 路由**：新增 `web/shell/`（`application.mjs`、`router.mjs`、`view-lifecycle.mjs`、`titlebar.mjs`、`close-guard.mjs`）与 `web/platform/`（`desktop-bridge.mjs` 单点隔离管理窗桥、`admin-transport.mjs`、`confirm-dialog.mjs`、`clipboard.mjs`），全量将管理前端 8 处 `crypto.randomUUID()` 与 `crypto.subtle.digest` 迁移至 `web/sharedassets/crypto-fallback.mjs`。桌面路由采用纯内存状态而不改写 `location.hash` 或文档 URL，满足 WebView2 来源精确校验；业务模块经 `admin-transport.mjs` 无缝支持桌面 `managementipc`（命令目录分页摘要 + 单条详情 + 分批精简运行状态、Worker 字节分页摘要 + 独立审批队列、脚本选择校验受保护目录后回填绝对路径、普通文件选择/拖放使用不透明 `ref_id`）与显式浏览器 HTTP/SSE 双模运行；全部同步 `window.confirm` 升级为异步主题化确认框并在确认后复核对象修订。
- **一级工作区与草稿接手**：原 `#settings`、`#local-commands` 与 `#coding-workers` 巨型 `<dialog>` 提升为左侧可折叠 Navigation Rail 下的平级全高视图（另为后续「节点间文件传输」预留 `transfers` 路由槽与平台无关拖放/选文件契约）；`live-editors.mjs` 脱耦 `dialog.open` 改用显式编辑会话并在命令提交时复用 1 MiB 预算，桌面态通过 `editors.Broker` 的 `"management"` 传输在最小化/挂起时无焦点静默唤醒，主动关闭窗口经确认后立即注销编辑器，并兼容 `human:web` 领域收据。
- **桌面工作区布局**　[工作台](../../web/shell/workbench.mjs)在 `management.html` 内用 `Ctrl+1/3/4` 和 `Ctrl+,` 切换设备、命令、协作者与设置。传输能力未上线时隐藏入口，预留的 `Ctrl+2` 不改变当前视图。设备的入组审批条跨工作区保留，未入组时直接在详情区创建或加入。命令属性浮层与专注模式只改变布局。普通激活不切换编辑对象，同一命令只聚焦，跨命令确认通过后才替换草稿。浏览器继续在 `index.html` 内使用兼容弹窗和带会话认证的 HTTP/SSE。
- **布局记忆**　[分栏控制器](../../web/shell/layout.mjs)通过 `window_action` 的 `layout` 动作同步用户偏好，由节点随窗口几何保存至 `<home>/ui/management/window-placement.json`。设备、命令、协作者列表默认宽度分别是 260、246、284 px，分隔条可拖拽、键盘调整或双击复位。只有左上角的 `#rail-toggle` 按钮能在收起（64 px）和展开（176 px）之间切换导航栏。每次点击立即保存 `preference.expanded`，切换工作区或设置子页均保持用户选择。角色页和命令页通过容器宽度断点适配窄窗口，脚本图专注模式只折叠命令列表与检视器。
- **协作者阅读与审批**　待处理交互单独分页，桌面队列最高 `min(34vh, 260px)`，可折叠到 36 px，操作按钮留在右侧。任务说明与结果正文分别在 200 px 与 `min(460px, 50vh)` 内滚动，浏览器弹窗保留 160 px 与 340 px。列表按键复用节点，结果分页保留当前滚动位置。
- **日志窗口生命周期**　[日志宿主](../../internal/logwindow/runtime_windows.go)按命令复用窗口，默认 920×640 DIP，最小拖动尺寸为 560×360 DIP，显示时沿用来源屏幕的工作区约束。首次显示由原生窗口应答。页面完成握手前或初始化失败时，[原生标题栏](../../internal/logwindow/loading_bar_windows.go)负责拖动和关闭，缩放边缘优先。页面就绪后由 WebView2 接管内容，最大化命中区与页面的 46×36 DIP 按钮对齐。关闭正在使用的日志只隐藏并暂停刷新，最多缓存最近使用的四个隐藏窗口，含退出中的窗口总数不超过 16。初始化失败的窗口关闭后释放，重开时重新初始化。
- **日志窗口消息**　[独立桥](../../internal/logwindow/bridge.go)在 `init` 发送 `platform`、`chrome` 和 `window_state`，后者在普通与最大化之间变更时单独通知。日志页仅能对当前代次发送 `minimize`、`maximize_toggle`、`start_drag` 或 `close`，这些动作不占用命令请求名额。切换主题时更新 DWM 边框和页面颜色，切换语言时就地更新标题与日志行前缀，按前缀长度变化修正选区的两个端点。各分屏独立保留历史页、滚动位置、选区、编码和跟随状态。
- **日志窗口资源隔离**　[日志页](../../internal/quickinput/assets/command-log.html)经[输入宿主白名单](../../internal/inputassets/surface_resources.go)加载 `tokens.css` 和 `desktop-chrome.css`，页面脚本只使用日志桥。Go 依赖规则和[前端模块闭包检查](../../internal/archcheck/log_assets_test.go)分别约束日志宿主和页面，禁止引入管理协议及管理桥。
