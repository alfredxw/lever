---
name: ui
description: 设计、实现或评审 Lever Web UI 时，用工作台的字体、间距、色彩与布局建立视觉层级，按场景复用 shadcn 组件，按需使用 Motion for React。
---

# Lever UI 设计与组件选型

先确定用户进入面板要读什么、要对哪个对象操作。比如在 Changes，diff 正文占主要空间，比较范围与统计在工具栏左侧，操作靠右。改动现有页面时，先对照用途最接近的页面和共享组件。 [界面规范](../../../AGENTS.md) · [共享 UI 组件](../../../web/src/components/ui/)

## 字体与阅读层级

Avoid unnecessary secondary labels and descriptions. Let the layout do the explaining.

界面沿用 `--font-sans` 的 Geist Variable（含真斜体与度量校准回退 `"Geist Fallback"`）和 `--font-mono` 统一等宽字体栈。密集工作台使用整数像素的细粒度字号阶梯，**不要发明 `10.5px / 11.5px / 12.5px / 13.5px` 等半像素字号**，也不要把可读文字压到 `10px` 以下。按文字角色搭配字号、字重、字距和行高，再用真实的中英文内容看断行。 [主题与排版](../../../web/src/index.css) · [Carbon 产品排版](https://carbondesignsystem.com/elements/typography/overview/)

| 文字角色 | Token / 字号 | 用法 |
| --- | --- | --- |
| 设置分类、Profile 大标题 | `--page-title-size`（22 px） | 字重 600，行高 1.3–1.35，字距 `-0.025em`，启用 `text-wrap: balance`。 |
| 长回复阅读正文 | `--text-reading`（15 px）或 `--chat-font-size`（13 / 14 / 15 / 16 / 18 px） | 行高 1.7；Markdown 标题用相对 `em` 等比缩放且上松下紧，静态段落启用 `text-wrap: pretty`（流式输出中禁用以免跳行）。 |
| 分组标题、字段名、UI 正文 | `--text-body`（14 px） | 设置页分组标题用 600，字段名用 500，正文用 400。 |
| 按钮、控件、侧栏与工具主行 | `--text-control`（13 px） | 常规按钮字重 500，紧凑侧栏标题用 600，工具调用主行用 13 px 方便扫读。 |
| 辅助说明、时间、文件名 | `--text-caption`（12 px） | 多行字段说明行高 1.6 并启用 `text-wrap: pretty`。 |
| 紧凑标签、快捷键、徽标 | `--text-micro`（11 px） | 全大写英文微标签补正字距（如 `0.06em`），中文标签不加 `uppercase`。 |

代码、命令和快捷键统一使用 `var(--font-mono)`，不要散落手写字体栈。行内代码统一按 `0.875em` 随正文等比缩放，避免等宽字形视觉大于周围正文。需要纵向比较数值或显示实时耗时时，在原字体上用 `tabular-nums`，使每位数字等宽。

## 间距与对齐

- 让距离表达归属，优先用留白而不是每行一条细线。以设置页为例，字段名到说明相隔 4 px，行内独立操作相隔 8 px，同组设置行靠舒适行距与轻悬停高亮区分（去机械逐行分割线），设置组之间留 24 px，类别之间留 32 px。同级内容用父容器的 `gap` 统一节奏。 [设置分组与字段](../../../web/src/features/settings/SettingsControls.tsx) · [Carbon 间距示例](https://carbondesignsystem.com/elements/spacing/overview/)
- 侧栏的搜索、筛选和列表共用 `--sidebar-gutter`（12 px）。设置和 Profile 用 `--page-gutter`（16–36 px）对齐标题与面板外缘，面板内的字段名和操作再各自对齐成列。 [工作台样式](../../../web/src/index.css) · [Carbon 网格与对齐线](https://carbondesignsystem.com/elements/2x-grid/overview/)

## 色彩与表面

- 浅深主题都用中性画布承托内容。一级导航位于 `--canvas-background` 上，主内容使用 `--background`。相关设置共享一个 `panel-surface`，组内优先靠留白与悬停行高亮分层，只在结构边界保留细分隔线。菜单和弹窗分别复用 `floating-surface`、`dialog-surface` 的底色、圆角与阴影。 [主题与表面样式](../../../web/src/index.css)
- 正文和关键值用 `--foreground`，说明和时间用 `--muted-foreground`。同组操作中，把实心主按钮留给推进当前任务的动作。彩色用于识别状态或 Agent，例如用 `--status-attention` 点缀「等待审批」，保留可读的状态文字。
- 中性控件用 `--control-hover`、`--control-selected`、`--control-focus` 区分悬停、选中和键盘焦点。按钮沿用共享组件无外圈的焦点样式，通过底色或文字变化提示当前位置。 [Button 变体](../../../web/src/components/ui/button.tsx) · [Radix 状态色阶](https://www.radix-ui.com/colors/docs/palette-composition/understanding-the-scale)

## 布局与内容宽度

- 一级菜单下复用贯穿内容区全高、可折叠的 `SecondarySidebar`。标题、折叠入口和新增操作在栏头，搜索与筛选在下方。详情标题放在所属面板内。 [共享二级侧栏](../../../web/src/components/workbench/SecondarySidebar.tsx) · [Agents 侧栏](../../../web/src/features/agents/AgentSidebar.tsx)
- 按面板实际可用宽度重排。以「聊天字号」为例，宽栏内名称和说明在左，字号选项在右。字段组变窄时，`SettingsRow` 把整组选项移到说明下方并允许换行，保留原有字号和点击区域。 [设置页](../../../web/src/features/settings/SettingsPage.tsx) · [设置行](../../../web/src/features/settings/SettingsControls.tsx)
- 长文沿用随字号联动的阅读栏宽。聊天消息与输入区共用 `--chat-content-width`（`comfortable` 按字号等比缩放约 `50em` 正文栏宽）和左右留白，宽表格、可视化和宽代码块可居中突破栏宽展开；Markdown 文档预览沿用 `min(74ch, 760px)`，代码文件和 diff 视图则把可用宽度留给代码。 [阅读偏好](../../../web/src/features/settings/Preferences.tsx) · [会话布局](../../../web/src/index.css)

## 交互与组件

按用户动作查表选型，优先复用仓库已有组件及变体。 [组件选型表](references/components.md)

- 执行操作用按钮，跳转页面用链接。选值时先区分单选和多选，少量固定选项优先用 `ToggleGroup` 直接展示，独立开关用 `Switch`。选项较多时，按是否需要搜索选择下拉列表或搜索选择器。
- 少量固定互斥选项（通常 2–5 项）统一使用 `<ToggleGroup type="single" variant="segmented">`。整组只有一圈细边框，选项之间不画竖线。选中项用四周留白的内嵌圆角底色和较醒目的文字，未选项用次要文字色。不要用 `variant="outline" spacing={0}` 拼接单选按钮，也不要在业务页面重写分段样式。
- 分段单选按所在位置布局。设置行优先复用 [SettingsChoiceRow](../../../web/src/features/settings/SettingsControls.tsx)，像「界面语言」一样按内容定宽。紧凑工具栏用 `size="sm"`。表单或弹窗中需要铺满的选项沿用「执行方式」的等宽布局，组用 `w-full`，每项用 `flex-1`。窄栏和长译文下保留完整标签与点击区域，必要时让选项换行。可叠加的多选和独立筛选标签保留各自的边界，独立操作用按钮。 [ToggleGroup](../../../web/src/components/ui/toggle-group.tsx) · [执行方式](../../../web/src/features/tasks/TaskDispatchPanel.tsx)
- 常用操作靠近作用对象。多组低频筛选可收进一个 `Popover`，触发按钮与搜索框同排，并标记已生效的筛选。弹层内用 `ToggleGroup` 展示少量固定选项。 [Plugins 总览](../../../web/src/features/plugins/PluginsPage.tsx)
- 工作区标签默认把可用宽度留给标题，选中的标签也遵循这条规则。鼠标悬停或键盘焦点进入标签时才显示关闭按钮，由当前标题让出空间，相邻标签保持原位。无悬停能力的设备在选中标签上显示关闭按钮。 [工作区标签样式](../../../web/src/index.css)
- 次要内容按需展开，需要集中处理或确认时用模态弹窗。校验错误随字段显示，阻碍继续操作的提示保留在相关区域，完成反馈可用短通知。图标按钮提供可访问名称，选择和展开状态随控件更新。

## 动效

- 用动效说明状态变化或空间关系。悬停、聚焦和选中沿用共享组件的 CSS 过渡，菜单、提示和弹窗沿用 shadcn/Radix 的开合动画。 [Button](../../../web/src/components/ui/button.tsx) · [Dialog](../../../web/src/components/ui/dialog.tsx)
- 需要对布局变化或条件内容的进出场做过渡时，使用仓库已接入的 `motion/react`。用 `layout` 处理局部布局变化，需要退场时用 `AnimatePresence` 和带稳定 `key` 的子元素。用 `initial={false}` 让首屏已有内容直接呈现。 [Composer](../../../web/src/features/chat/Composer.tsx) · [布局动画](https://motion.dev/docs/react-layout-animations) · [退场动画](https://motion.dev/docs/react-animate-presence)
- 位移与淡入淡出优先用 `transform` 和 `opacity`，控件反馈通常约 150 ms。工作台侧栏和分栏收展复用 240 ms 的网格过渡，正文随面板实际宽度换行；手动调宽直接跟随指针。 [分栏布局](../../../web/src/components/workbench/WorkspaceLayout.tsx)
- 输入框焦点这类可连续反向的切换，从约 100 ms 的无延迟缓出开始。成对控件按实际内容高度同步展开和收起，中途反向时从当前尺寸接续。用单行和多行草稿分别快速切换，检查键盘与鼠标操作时的焦点、光标和消息区位置。 [Chat 输入框](../../../web/src/features/chat/composer.css)
- 列表和标签页排序沿用现有 `dnd-kit` 实现，由排序组件控制原元素的位移和相邻项的让位过渡。 [WorkspaceTabs](../../../web/src/components/workbench/WorkspaceTabs.tsx)
- 尊重系统「减少动态效果」设置。CSS 沿用 `prefers-reduced-motion`，自定义 Motion 过渡复用 `usePrefersReducedMotion`，在开启时直接呈现最终状态。验证快速切换和关闭动画时，界面状态、键盘焦点和操作反馈仍正确。 [全局 CSS](../../../web/src/index.css) · [系统动效偏好](../../../web/src/hooks/usePrefersReducedMotion.ts)

## 视觉复核

- 用多条真实记录沿名称列扫读。若每行最醒目的是次要操作按钮，可改用 `ghost`，让对象名称更容易辨认。
- 调整排版或布局后，在宽栏和拖窄的分栏里查看同一条长名称和两行说明。检查截断的名称能否查看全称、操作是否仍可达、换行后的控件是否紧邻对应字段。
- 调整颜色或交互状态后，在浅深主题中分别用 Tab 移动焦点，再将指针移入和移出选中项。检查当前选择和键盘焦点能否分别辨认。普通字号的正文和说明与实际底色的对比度至少为 4.5:1，选中行里的灰色小字也要检查。 [WCAG 文字对比度](https://www.w3.org/WAI/WCAG22/Understanding/contrast-minimum.html)
