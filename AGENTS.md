# 项目开发规则

## 开发取舍

- 当前处于快速开发阶段，以目标架构和真实产品能力为准；没有真实职责、功能重复或只服务旧结构的代码直接删除。
- 现有 API、schema、wire contract、测试或历史数据与目标冲突时直接迁移第一方调用方，不默认增加兼容别名、
  双读、双写或数据迁移；确实需要兼容时必须由当前任务明确提出。
- 不为了形式完整建立抽象层。一个角色必须拥有独立业务状态和行为；只转发调用、持有 goroutine 或包装返回值的
  `Manager`、`Worker`、`Registry`、`Gate`、Builder 或通用容器不要保留。

## 主链与职责

- 主链自顶向下直接调用下一层，显式传递当前已经拥有的业务事实；不要只传 ID 后让内层重复查询，也不要用函数指针
  隐藏真实下一跳。
- 每项状态和业务决定只有一个拥有者。上层负责路由和生命周期，下层负责自己的执行；不得跨层直接修改下级内部状态。
- Agent 输出由 `draftItems` 按首次出现顺序保存；事件处理直接定位并更新其中的 Item，工具调用按 `CallID` 关联。
- 对外稳定的 Framework 角色使用导出 `XXX` interface，默认实现使用未导出 `xxxImpl`；只有一个实现也可以用接口明确
  长期边界，但实现必须不是转发壳。
- 主链优先可读和可理解，不追求最少行数。错误使用 early return，正常路径保持从上到下连续。

## 并发与生命周期

- 需要顺序修改一组业务状态时，优先使用 Channel 和单 goroutine 事件循环；同一个业务对象串行，不同对象可以并发。
- 业务 Channel 不使用 `any`；同一条 Channel 承载多种业务事件时，使用所属实体的私有 marker interface 约束事件集合，
  同构数据流才使用泛型。只有与业务无关的基础设施事件总线可以使用 `any`。
- 每个运行对象直接在自己的 `xxxImpl` 中保存已校验配置和本对象拥有的运行状态；不要再建立与对象一一对应的
  `xxxState`、`xxxRuntimeState` 或 `xxxRunState` 镜像结构。
- `XXXOpt` 可以作为命名字段保存在 impl 中，但不要匿名嵌入；构造后视为只读配置，运行状态使用 impl 上含义明确的
  业务字段。
- 同一实例无法安全承载多个并发执行时，由父对象为每次子实体生命周期创建独立实例；不要用 `map[ID]*state`、
  Registry、Gate 或 Mutex 把它重新改造成共享调度器。
- 父对象显式启动、取消并等待自己创建的 goroutine；构造函数只校验和保存依赖，不读取业务事实，也不隐式启动 goroutine。
- 长期生命周期或阻塞到一次执行结束的入口统一使用 `Run`。`Run` 返回前必须等待自己启动的短生命周期任务，
  不把后台任务遗留给调用方猜测。
- Channel 必须有明确拥有者；由拥有者决定关闭和终态。通知可以合并中间状态，但不能丢失最终状态。

## API、命名与文件组织

- README 面向开源项目使用者，只保留项目定位、核心能力、最短上手方式和稳定公开入口，保持简明扼要；不要把开发过程、
  阶段性架构说明、内部实现细节、完整 API 用法或变更记录随手堆入 README。实现变化不自动要求扩写 README，只有影响
  使用者理解、安装或使用项目的稳定公开契约时才更新。
- 构造入口和配置类型必须带所属实体名，例如 `NewAgent(NewAgentOpt(...).WithXXX(...))`；不使用含义不明的
  `New`、`NewOptions`、`Options`，也不使用 functional options、通用 Builder 或完整 Runtime 依赖包向下透传。
- 查询方法使用 `Get...`；bool 判断使用 `Is...`，中文注释写成疑问句；事件处理使用 `handle...`，纯唤醒使用
  `wake...`，状态变化信号使用 `signal...`，生命周期入口使用 `Run`。
- 注释使用中文，只描述调用方关心的业务状态和契约；代码标识、JSON key 和 commit message 使用英文。
- 名字必须直接表达具体业务对象和动作；没有明确业务父子关系时，不要使用 `owner`、`child`、`children`、`current`
  等相对称呼。
  状态拥有者要写明拥有的状态或循环，例如 `conversationEventLoop`；内部运行记录使用“拥有者 + 实体”命名，例如
  `runtimeConversation`、`conversationSession`。只有对象在名字的整个使用周期内都处于 active 或 running 状态时，
  才能使用 `activeXXX` 或 `runningXXX`；不要用某一时刻的状态代替对象归属。包含不同种类异步任务的任务组统一
  命名为 `tasks`。
- 事件名描述已经发生的事实：正常结束也会发送的事件不得命名为 `Failed`，加载已有对象不得命名为 `Created`。
  调度函数必须区分“执行操作”和“根据当前状态安排下一项操作”，不要使用需要读实现才能理解的 `advance`、
  `runOwner`、`runChildren` 等含混名字。
- 核心文件顶部依次放 interface、私有 impl、`XXXOpt`/构造、`Run` 和主 handler，让读者打开文件即可看到主链。
- `pkg/agent/agent.go` 保留运行主链和事件分发；模型事件 handler 集中在 `handle_llm_event.go`，各自完整负责对应 Item 的更新。
- 同一目录中被多个业务文件共同使用的事件、请求、结果和小型状态定义集中放入 `types.go`，按所属实体分组；
  interface、impl、构造、生命周期和主 handler 仍留在对应核心业务文件中。
- `types.go` 必须同时按业务层级和类型类别聚类；只有同层级、同类别的定义才放在同一段。每段使用带实体名和类别的
  注释分割线形成肉眼可见的分组，例如 `Runtime 运行状态`、`Conversation 事件`，不要只依赖声明顺序聚类。
  每个业务事件类型都必须有中文注释，写清由谁在什么情况下触发；不要只把类型名翻译成中文。
- 不重要且无状态的切片、转换、比较、clone 和错误包装集中到本包 `helper.go`。生命周期、Channel 所有权、状态变化、
  retry/stop/repair 决策和 DAO 写入顺序不得藏进 helper。
- 不为少量定义或几行转发创建新文件；独立且较大的产品能力才保留专门文件。

## 验证与错误

- 每项事实只在真正拥有它、最靠近使用或写入的位置验证一次；内层已保证的条件，外层不要重复防御。
- 无效外部输入、乱序或重复通知、持久化损坏以及 Model、Tool、Executor、网络错误必须返回普通错误或
  `RepairRequired`；通过公开 API 和单线程状态机绝对不可达的内部状态可以直接 panic。
- 测试优先覆盖公开表现、真实主链、E2E 和 race；只在独立算法或关键状态规则上增加定向单元测试。
- 运行完整 Go E2E 用 `go test -race -count=1 ./internal/e2e`，16 核 Linux 上有构建缓存时约 5–6 分钟。
- 产品包的定向测试必须放入被测业务文件对应的 `<business>_test.go`；不要按场景、缺陷、fixture、review 或开发阶段
  随意拆分测试文件。公共测试 fixture 放入其主要业务归属的测试文件，包内其他测试直接复用。新建测试文件前先
  确认存在对应业务文件，否则并入已有测试文件。跨模块 E2E、外部 contract、平台兼容和 package boundary guard
  可以按独立验收场景命名。
- 不使用 AST、私有方法名、字段数量、文件数量或业务不可达状态排列锁定实现；旧测试只维护已删除 API、兼容行为或
  冗余防御时，直接删除或改成公开行为测试。
- 测试使用tabledriven

## Go 结构体状态

- 结构体内部状态必须使用接近业务事实的名称，例如 `lastRoutedPosition`、`activeExecutions`、
  `activeTurns`、`rootDirectoryLocks`；不要使用 `highWater`、`active` 等需要结合实现才能猜出含义的名称。
- 独立 Map 只需要并发 `Load`、`Store`、`LoadOrStore`、`Delete`、`DeleteIf` 等容器操作时，统一使用
  `pkg/utils/syncmap.SyncMap[K, V]`，不要再写 `map + Mutex`，也不要使用无类型的标准库 `sync.Map`。
- 直接复制模板时不重复为模板本身写测试；替换调用方后运行现有相关测试和 race 测试。
- 调用方直接使用 `SyncMap` 方法，不为单纯转发 `Load`、`Store`、`Delete` 新增短封装函数。
- 能用多个 `SyncMap` 替换一个锁的场景，优先使用多个 `SyncMap`，不要为了少数边界情况增加锁的粒度。
- 保持实现简洁，不为少见边界增加冗余抽象或防御代码。

## UI 与设计系统

以下通用视觉与交互原则适用于所有端（Web 与 Native）：

- 嵌套圆角遵循同心圆角原则：内部元素贴近外框角（水平与垂直内边距均为 `d` 且 `d < R`）时，外圆角与内圆角满足 `R = r + d`（内圆角不低于最小可读圆角），不贴角的元素不硬套公式；Native 端统一通过 `Theme.ConcentricRadius` / `Theme.NestedRadius` 计算，不写死数字。
- 所有带圆角高亮、悬停、按压或选中底框的文字和选项控件必须保留对称且充足的水平安全留白（按内容到实际底框边缘计算），禁止将水平内边距清零导致常态正常、展开或按压时底框切字。
- 同类操作图标必须统一视觉尺寸、描边粗细、状态色与点击热区；触控端同一竖列的操作按钮共用同宽点击槽位与右边距，保证竖向中心对齐。
- 避免白卡内再套重边框输入框或卡片套卡片的框套框；子面板（浏览器、文件、工具卡片、终端等）按实际可用宽度自动收起低频操作，不靠设备类型硬猜布局。

Web 菜单与选择控件的字号由 `www/src/components/ui/` 的默认文字角色统一提供（选项与触发值 `text-ui`，分组标题与快捷键 `text-caption`），业务调用点不重复声明或覆写常规字号，仅等宽代码等明确特例（如 `text-code`）允许覆写。

Native UI（`mygo-kit` + `internal/app`）额外遵守：

- 通用配色、字号阶梯、触控/桌面尺寸、图标按钮、列表行、表单行与浮层起点均由 `mygo-kit` 统一提供；业务层不得在 `mygo-kit` 组件返回值上继续 `.Style()` 覆写字号、字重、高度、圆角或颜色，也不得硬写裸像素尺寸和 `RGBA` 颜色。
- 业务层不写散落的 `if t.Touch` 样式分支；设备密度由 `mygo-kit` 主题一次算完，布局差异按可用宽度（窄屏/宽屏）交给 `Workspace` 与响应式容器处理。
- 纯图标按钮统一使用 `mygo-kit` 图标按钮入口（按档位选型，统一热区、居中对齐、响应式选中与独立角标），禁止用 `GhostButton` / `ButtonBase` 自拼图标按钮或业务层手改宽高、圆角与背景；表单由 `FormRow` 按控件类型自动排布。
- `internal/app` 不直接使用 `ui.Overlay`、`ui.PopoverBase`、`ui.DialogBase`、`ui/mobile` 或 `kit.StylePopupPanel`；仅 `browser_selection.go` 的网页框选高亮可用 `ui.Overlay`。弹层开关使用长期 `*ui.Signal[bool]` 直接传给 Kit，禁止外套 `ui.Show`。
- 业务层不手写 `ui.Animation`、`ui.Transition`、`ui.NewAnimated` 或 `ui.ContentTransition`，动效统一使用 Kit 提供的组件和主题预设。
- 面板标题、表单与列表行只用 `SheetSection`、`FormRow`、`SheetItem`，不手插行间距占位。列表行尾操作统一通过 `ListRowOpt.Buttons` 提供，`Trailing` 只放文字或徽标。
- 弹层及其开关信号、带进出场动画的控件、Spinner 等有状态或动效组件必须挂在稳定作用域，禁止放进高频 `ui.Dynamic` 内；只在内部刷新变化的内容。
- `ui.Dynamic` 只处理结构变化，优先用 `DynamicOn(结构键)`；数值变化用响应式属性。弹层、输入框、滚动区、动画和本地状态不得放在广播驱动的 `ui.Dynamic` 里；弹层的开关由所属对象持有。界面订阅按实体划分的细粒度信号，不新增全局脏信号。
