package desktop

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/mygo-kit"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
)

const composerTextInset = 1 // 输入文字相对输入控件左缘的网格单位数。

// composerView 编辑完整 Content 草稿，保留材料、图片及异步提交归属。
func (d *Desktop) composerView(tab *sessionTab, c *ui.Context) {
	// 1. 草稿按服务器和对话只保存一份，文本是本次构建的临时编辑值。
	key := draftKey{cmp.Or(d.serverID, d.profileID), tab.workspace.record.ID}
	if tab.composer.draft == nil {
		tab.composer.draft = &conversationDraft{}
	}
	draft := tab.composer.draft
	t := kit.GetTheme(c)
	floating := t.Style.ComposerStyle == kit.ComposerStyleFloating
	columnWidth := conversationColumnWidth + 2*t.Space(composerTextInset)
	outerInset := t.Space(3)
	// 2. 停靠输入区铺满中间区；悬浮输入卡居中，队列抽屉接在卡片上方。
	region := ui.Column(c).Shrink(0).Gap(0)
	if floating {
		region.Padding(0, t.Space(4), t.Space(4))
	}
	region.Children(func() {
		d.pendingInputsView(tab, c, key, floating)
		if !floating {
			kit.Divider(c, kit.DividerHorizontal)
		}
		composer := ui.Column(c.Key("composer")).Shrink(0).Gap(0).Background(t.Colors.Editor)
		if floating {
			composer.WidthPercent(100).MaxWidth(conversationColumnWidth).AlignSelf(ui.Center).
				Radius(t.Metrics.RadiusLarge+2).Background(t.Colors.Elevated).Border(1, t.Colors.Border)
			if shadow := t.Style.PopupShadow; shadow.Color.A > 0 {
				composer.Shadow(shadow.X, shadow.Y, shadow.Blur, shadow.Spread, shadow.Color)
			}
		}
		composer.Children(func() {
			// 3. 绘制可拖放区域、附件、文字和操作栏。
			contentInset := outerInset
			if floating {
				contentInset = t.Space(2)
			}
			zone := ui.Column(c).Padding(t.Space(2), contentInset)
			// 系统拖放与文件选择使用相同的草稿目标。
			if files := zone.DroppedFiles(); files != nil {
				executorID, _ := d.getWorkLocationExecutor()
				d.addDraftFiles(key, draft, executorID, files)
			}
			zone.Children(func() {
				ui.Row(c).Justify(ui.Center).Children(func() {
					content := ui.Column(c).Grow(1).Shrink(1).MinWidth(0).MaxWidth(columnWidth).Gap(t.Space(1))
					content.Children(func() {
						text := draftText(draft.Content)
						d.attachmentsView(tab, c, draft)
						input := d.composerInput(tab, c, key, draft, &text)
						completionAnchor := content
						if floating {
							completionAnchor = composer
						}
						d.slashCompletionView(tab, c, completionAnchor, input, draft, text)
						if draft.Error != "" {
							ui.Row(c).Gap(t.Space(2)).AlignItems(ui.Center).Padding(0, t.Space(1)).Children(func() {
								kit.FieldMessage(c, kit.MessageError, draft.Error)
								if draft.NeedsProvider {
									if kit.PrimaryButton(c, d.t("onboarding.add")).Clicked() {
										d.openProviderOnboarding()
									}
								}
							})
						}
						d.composerToolbar(tab, c, composer, key, draft, floating)
					})
				})
			})
		})
	})
}

// attachmentsView 在输入框上方显示附件和可折叠的上下文材料。
func (d *Desktop) attachmentsView(tab *sessionTab, c *ui.Context, draft *conversationDraft) {
	// 1. 引用与附件共用正文左缘，随输入宽度换行。上边距与正文的 16pt 左内缩相同。
	if slices.ContainsFunc(draft.Content, func(p *defs.Content) bool { return p != nil && (p.Reference != nil || p.Image != nil || p.File != nil) }) {
		t := kit.GetTheme(c)
		ui.Row(c.Key("composer-chips")).Wrap().MinWidth(0).Padding(t.Space(2), t.Space(composerTextInset), 0).Gap(t.Space(1)).Children(func() {
			for i, p := range draft.Content {
				if p == nil {
					continue
				}
				if p.Reference != nil {
					d.referenceChip(c.Key(i), tab, p, draft)
				} else if p.Image != nil || p.File != nil {
					d.attachmentCard(tab, c, p, draft, draft.Files[p])
				}
			}
		})
	}
	// 2. 上下文材料折叠显示，展开状态按材料指针记在桌面上。
	for index, part := range draft.Content {
		if part != nil && part.Text != nil && part.Text.IsContext {
			open := tab.itemExpanded[fmt.Sprintf("material-%p", part)]
			kit.Disclosure(c.Key(index), d.t("context.material"), &open, func() {
				d.outputView(c, d.t("context.material"), d.t("copy.output"), part.Text.Text)
			})
			tab.itemExpanded[fmt.Sprintf("material-%p", part)] = open
		}
	}
}

// setText 在草稿正文改变时替换文字并清除原输入编号。
func (draft *conversationDraft) setText(text string) {
	// 1. 输入框同步相同正文时沿用原编号。
	if text != draftText(draft.Content) {
		draft.Content = replaceDraftText(draft.Content, text)
		draft.InputID = ""
	}
}

// composerInput 绘制消息输入框并处理发送、排队、停止、取回上一条和粘贴附件；text 在输入变化时被改写。
func (d *Desktop) composerInput(tab *sessionTab, c *ui.Context, key draftKey, draft *conversationDraft, text *string) ui.Element {
	// 1. 占位符和输入内容统一使用界面正文字体，避免键入首字时字号和字体跳变。
	t := kit.GetTheme(c)
	area := kit.TextArea(c.Key("composer-text"), text).Label(d.t("message")).Placeholder(d.t("message.skill")).Border(0, ui.Transparent).Background(ui.Transparent).Padding(t.Space(composerTextInset)).FocusRing(false)
	t.TextRole(area, kit.TextUI)
	if d.getExternalAgent(tab) != nil {
		area.Placeholder(d.t("message.command"))
	}
	input := area.Lines(2, 8).Bind(&tab.composer.composerHandle)
	_, tab.composer.composerCaret = input.TextAnchorCaret()
	if tab.composer.composerCaretRequested {
		input.SetTextSelection(tab.composer.composerRequestedCaret, tab.composer.composerRequestedCaret)
		tab.composer.composerCaret = tab.composer.composerRequestedCaret
		tab.composer.composerCaretRequested = false
	}
	input.OnPaste(func(_ string) bool {
		if files, _ := mygo.Clipboard.ReadFiles(); len(files) > 0 {
			executorID, _ := d.getWorkLocationExecutor()
			d.addDraftFiles(key, draft, executorID, files)
			return true
		}
		png := mygo.Clipboard.ReadImage()
		if len(png) == 0 {
			return false
		}
		d.addImageBytes(draft, [][]byte{png}, []string{"clipboard.png"})
		return true
	})
	input.OnTextKey(func(k ui.TextKey) bool {
		// 1. MyGo 在组字期间不分发此回调；技能补全浮层在它之前接管 Enter、Tab、方向键和 Esc。
		// 手测：用拼音输入法组字时按 Enter 选词，消息不应被发送（TestComposerInput 只覆盖框架的组字事件，真实输入法要人工确认）。
		// 只同步本帧之后的新输入。补全菜单可能已改写草稿，而编辑器仍显示本帧的旧词。
		if typed := k.Text(); typed != *text {
			draft.setText(typed)
		}
		switch {
		case k.Key == ui.KeyEnter && k.Mods == 0:
			d.submitDraft(tab, key, session.SessionInputModeSteer)
			return true
		// 手测：真实按 Ctrl+Enter（macOS 是 Command+Enter）。Turn 运行中且输入框有内容时，消息进入排队区而不是插队，
		// 同时排队按钮的提示文字显示同一个快捷键；Turn 空闲时按它与 Enter 一样直接发送。
		case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
			d.submitDraft(tab, key, session.SessionInputModeNormal)
			return true
		// 2. 有运行中的 Turn 且输入框为空时，Escape 停止它。
		case k.Key == ui.KeyEscape && k.Mods == 0 && tab.getSessionInfo().ActiveTurnID != "" && !isContentPresent(draft.Content):
			d.interruptTurn(key.ConversationID)
			return true
		// 3. 输入框为空或内容还是上次取回的原样时，Up 取回更早的一条自己发的消息。
		case k.Key == ui.KeyUp && k.Mods == 0 && (k.Text() == "" || k.Text() == tab.composer.recalledMessage):
			offset := tab.composer.recalledOffset + 1
			if k.Text() == "" {
				offset = 1
			}
			previous, found := getPreviousUserMessage(tab.items, offset)
			if !found {
				return false
			}
			tab.composer.recalledOffset, tab.composer.recalledMessage = offset, previous
			tab.composer.composerRequestedCaret, tab.composer.composerCaretRequested = len([]rune(previous)), true
			k.SetText(previous)
			draft.setText(previous)
			return true
		}
		return false
	})
	if input.Changed() {
		draft.setText(*text)
	}
	// 先处理本帧的输入变化，再把焦点交给输入框，避免同一帧写入的文字被焦点切换吞掉。
	if tab.composer.composerFocusRequested {
		input.Focus()
		tab.composer.composerFocusRequested = false
	}
	return input
}

// slashCompletionView 在光标所在的词以 / 开头时，于输入区上方显示技能补全浮层；选中后把该词换成 /name。
func (d *Desktop) slashCompletionView(tab *sessionTab, c *ui.Context, anchor, input ui.Element, draft *conversationDraft, text string) {
	// 1. 只在输入框有焦点且光标所在的词以 / 开头时打开，同一来源的技能只请求一次。
	query, isSlash := getSlashQuery(text, tab.composer.composerCaret)
	key := getSkillCatalogKey(tab.workspace.record.ID, d.newAgent, d.newExecutor, d.newDirectory)
	agent := d.getExternalAgent(tab)
	opt := kit.CompletionOpt{Open: isSlash && input.Focused(), Empty: d.t("no.matching.skills")}
	var matches []skill.SkillInfo
	if opt.Open {
		// 两个浮层都在输入区上方，输入技能时先收起工作位置表单。
		d.workLocationPopoverOpen = false
		if agent != nil {
			opt.Empty = d.t("no.matching.commands")
			var commands []skill.SkillInfo
			for _, cmd := range tab.externalCommands {
				commands = append(commands, skill.SkillInfo{Name: cmd.Name, Description: cmd.Description})
			}
			matches = getSkillMatches(commands, query)
		} else {
			catalog := d.loadSkillCatalog(key)
			matches = getSkillMatches(catalog.Skills, query)
			opt.Loading = catalog.Loading
			if catalog.Err != nil {
				opt.Error = d.getErrorMessage(catalog.Err)
			}
			if tab.workspace.record.ID != "" && strings.TrimSpace(text) == "/"+query && strings.HasPrefix("compact", query) {
				matches = slices.DeleteFunc(matches, func(m skill.SkillInfo) bool { return m.Name == "compact" })
				matches = append([]skill.SkillInfo{{Name: "compact", Description: d.t("compact.description")}}, matches...)
			}
		}
		if agent != nil && len(matches) == 0 {
			opt.Open = false
		}
	} else if catalog := d.skillCatalogs[key]; catalog != nil && catalog.Err != nil {
		// 2. 失败的结果不缓存，下次再输入 / 时重试。
		delete(d.skillCatalogs, key)
	}
	for _, match := range matches {
		icon := kit.IconBookOpen
		if agent != nil {
			icon = agentBrandIcon(agent.Icon)
		} else if match.Name == "compact" {
			icon = kit.IconFold
		}
		opt.Items = append(opt.Items, kit.CompletionItem{Icon: icon, Title: "/" + match.Name, Description: getSingleLine(match.Description)})
	}
	// 3. 选中的技能替换光标所在的词，下一帧把光标放到补全后的空格后。
	selected := kit.CompletionMenu(c, anchor, input, opt)
	if selected < 0 || selected >= len(matches) {
		return
	}
	value, caret := insertSlashSkillAt(text, matches[selected].Name, tab.composer.composerCaret)
	draft.setText(value)
	tab.composer.composerRequestedCaret, tab.composer.composerCaretRequested = caret, true
	tab.composer.composerFocusRequested = true
	c.AnimationFrame()
}

// composerToolbar 绘制输入区底部：添加附件在左，会话控件、排队和发送（或停止）在右。
func (d *Desktop) composerToolbar(tab *sessionTab, c *ui.Context, composer ui.Element, key draftKey, draft *conversationDraft, floating bool) {
	t := kit.GetTheme(c)
	ui.Row(c).Gap(t.Space(1)).AlignItems(ui.Center).Children(kit.IconButtonGroup(c, kit.IconButtonRegular, func() {
		if kit.IconButtonTip(c, kit.IconPlus, d.t("add.files")).Clicked() {
			d.chooseFiles(key, draft)
		}
		ui.Spacer(c)
		d.sessionControls(tab, c, composer)
		running := tab.getSessionInfo().ActiveTurnID != ""
		canSend := d.connectionState == runtimeclient.ConnectionConnected && !draft.Pending && draft.filesReady() && isContentPresent(draft.Content) && d.isDraftTargetReady(tab, key)
		queueVisible := running && isContentPresent(draft.Content)
		// 排队按钮只在运行中且有内容时出现，宽度动画展开。
		queueSlot := ui.Box(c.Key("queue-entry")).ClipX().Disabled(!queueVisible)
		queueWidth := float32(0)
		if queueVisible {
			queueWidth = t.Metrics.ControlHeight
		}
		queueWidth = queueSlot.Animate("queue-width", queueWidth, 150*time.Millisecond)
		queueSlot.Width(queueWidth)
		queueSlot.Children(func() {
			if queueVisible || queueWidth > 0 {
				queue := kit.IconButton(c, kit.IconListEnd, d.t("queue")).Disabled(!canSend || !queueVisible)
				kit.Tooltip(c, queue, fmt.Sprintf(d.t("queue.hint"), getQueueShortcut()))
				if queue.Clicked() {
					d.submitDraft(tab, key, session.SessionInputModeNormal)
				}
			}
		})
		// 3. 同一位置显示发送或停止；禁用时都退回无底色的次要图标。
		stopping := running && !isContentPresent(draft.Content)
		icon, label, tone, enabled := kit.IconArrowUp, d.t("send"), kit.IconButtonPrimary, canSend
		hint := fmt.Sprintf(d.t("send.hint"), "Enter")
		if stopping {
			icon, label, tone, enabled = kit.IconStop, d.t("stop"), kit.IconButtonDanger, d.connectionState == runtimeclient.ConnectionConnected
			hint = fmt.Sprintf(d.t("stop.hint"), "Esc")
		} else if draft.Pending {
			label = d.t("sending")
			hint = label
		} else if !d.isDraftTargetReady(tab, key) {
			hint = d.t("loading.history")
		}
		if d.connectionState != runtimeclient.ConnectionConnected {
			hint = d.t("connecting")
		}
		if d.connectionError != nil {
			hint = d.getConnectionTooltip()
		}
		var button ui.Element
		if floating {
			button = kit.CirclePrimaryIconButton(c.Key("send-stop"), icon, label).Disabled(!enabled)
			kit.Tooltip(c, button, hint)
		} else {
			button = kit.IconButtonWith(c.Key("send-stop"), icon, label, kit.IconButtonOpt{Tone: tone, Tooltip: hint}).Disabled(!enabled)
		}
		if button.Clicked() {
			if stopping {
				d.interruptTurn(key.ConversationID)
			} else {
				d.submitDraft(tab, key, session.SessionInputModeSteer)
			}
		}
	}))
}

// isDraftTargetReady 草稿能否发往新对话或已订阅的会话？外部历史恢复期间输入照常入队。
func (d *Desktop) isDraftTargetReady(tab *sessionTab, key draftKey) bool {
	return (d.opening == nil || d.opening.tab.workspace.server != d.serverConnection) && key.ConversationID == tab.workspace.record.ID && (key.ConversationID == "" || tab.readingReady || tab.historyRestoring)
}

// submitDraft 提交原草稿快照，成功只移除实际发送部分。
func (d *Desktop) submitDraft(tab *sessionTab, key draftKey, mode session.SessionInputMode) {
	// 1. 捕获完整内容和创建参数，禁止重复 pending 提交。
	draft := tab.composer.draft
	if draft == nil || draft.Pending || !draft.filesReady() || !isContentPresent(draft.Content) || d.client == nil || d.connectionState != runtimeclient.ConnectionConnected || !d.isDraftTargetReady(tab, key) {
		return
	}
	if len(draft.Content) == 1 && isDraftText(draft.Content[0]) && strings.TrimSpace(draft.Content[0].Text.Text) == "/compact" && d.getExternalAgent(tab) == nil {
		if reason := d.compactDisabledReason(tab); reason != "" {
			draft.Error = reason
			return
		}
		d.compactContext(tab)
		draft.Content = nil
		draft.InputID = ""
		draft.Error = ""
		tab.composer.composerFocusRequested = true
		return
	}
	draft.Pending = true
	draft.Error, draft.NeedsProvider = "", false
	tab.composer.composerFocusRequested = true
	if draft.InputID == "" {
		draft.InputID = defs.InputID(uuid.NewString())
	}
	inputID := draft.InputID
	sent := slices.Clone(draft.Content)
	server, client := d.serverConnection, d.client
	executorID, directory := d.getWorkLocationExecutor()
	staged := map[*defs.Content]draftFile{}
	for part, file := range draft.Files {
		if file.data != nil {
			staged[part] = *file
		}
	}
	requestID := tab.readingRequest
	var ref defs.ModelRef
	if d.newModel != "" {
		ref, _ = defs.ParseModelRef(d.newModel)
	}
	create := runtimeclient.CreateConversationRequest{AgentName: d.newAgent, Model: defs.ModelSelection{Ref: ref, ReasoningEffort: d.newEffort}, ExecutorSettings: defs.ExecutorSettings{DefaultExecutorID: d.newExecutor, WorkspaceDirectories: map[string]string{d.newExecutor: d.newDirectory}}}
	if d.getExternalAgent(tab) != nil {
		create.Model.ReasoningEffort = ""
		if tab.externalOptions != nil {
			create.InitialOptions = slices.Clone(d.draftOptions)
		}
	}
	if tab.externalCapabilities != nil && !tab.externalCapabilities.SupportsSteer && mode == session.SessionInputModeSteer && tab.getSessionInfo().ActiveTurnID != "" {
		mode = session.SessionInputModeInterrupt
	}
	// 2. 创建成功即迁移草稿身份；首次提交失败仍留在真实对话。
	d.tasks.Go(func() {
		conversationID := key.ConversationID
		var created defs.Conversation
		var err error
		resolveFailed := false
		if conversationID == "" {
			// 目录在 Executor 上解析成绝对路径后才创建对话；解析失败时不创建。
			if directory := create.ExecutorSettings.WorkspaceDirectories[create.ExecutorSettings.DefaultExecutorID]; directory != "" {
				var resolved string
				resolved, err = client.ResolveWorkspaceDirectory(d.ctx, &runtimeclient.ResolveWorkspaceDirectoryRequest{ExecutorID: create.ExecutorSettings.DefaultExecutorID, Directory: directory})
				create.ExecutorSettings.WorkspaceDirectories[create.ExecutorSettings.DefaultExecutorID] = resolved
				resolveFailed = err != nil
			}
			if err == nil {
				created, err = client.CreateConversation(d.ctx, &create)
			}
			if err == nil {
				conversationID = created.ID
				d.window.Update(func() {
					if d.closed {
						return
					}
					newKey := draftKey{key.ServerID, created.ID}
					d.parkedDrafts[newKey] = draft
					if tab.composer.draft == draft {
						tab.composer.draft = nil
					}
					if d.parkedDrafts[key] == draft {
						delete(d.parkedDrafts, key)
					}
					if d.serverConnection == server && d.getSelectedReadingTarget().Request == requestID {
						d.openConversation(created.ID, created.RootSessionID, created)
					}
				})
			}
		}
		outgoing := slices.Clone(sent)
		for i, part := range sent {
			stagedFile, ok := staged[part]
			if !ok || err != nil {
				continue
			}
			file, uploadErr := uploadDraftFile(d.ctx, client, conversationID, executorID, *part.File, stagedFile.uploadID, stagedFile.data)
			err = uploadErr
			d.window.Update(func() {
				if d.closed {
					return
				}
				if state := draft.Files[part]; state != nil {
					state.err = uploadErr
					if uploadErr == nil {
						part.File = &file
						delete(draft.Files, part)
					}
				}
			})
			if err == nil {
				outgoing[i] = &defs.Content{Kind: defs.ContentFile, File: &file}
			}
		}
		if err == nil {
			_, err = client.SubmitInput(d.ctx, &runtimeclient.SubmitInputRequest{ConversationID: conversationID, InputID: inputID, Mode: mode, Content: outgoing})
		}
		d.window.Update(func() {
			if d.closed {
				return
			}
			draft.Pending = false
			if err != nil {
				draft.Error, draft.NeedsProvider = d.getErrorMessage(err), isNoModelError(err)
				if resolveFailed {
					draft.Error = fmt.Sprintf(d.t("label.detail"), d.t("directory.invalid"), getDirectoryErrorDetail(err))
				}
				if errors.Is(err, runtimeclient.ErrConnectionLost) {
					draft.Error = d.t("result.not.confirmed.check.the.latest.conversation.before.sending.again")
				}
				return
			}
			draft.Content = removeSentContent(draft.Content, sent)
			if draft.InputID == inputID {
				draft.InputID = ""
			}
			draft.Error, draft.NeedsProvider = "", false
			d.refreshSidebarServer(server, defs.WorkLocation{ExecutorID: executorID, Directory: directory})
		})
	})
}

// pendingInputsView 在输入区上沿显示可折叠抽屉和最多三行高的列表。
func (d *Desktop) pendingInputsView(tab *sessionTab, c *ui.Context, key draftKey, floating bool) {
	// 1. 折叠跟随对话视图；没有排队输入时不占高度。
	inputs := tab.pendingInputs.Inputs
	if len(inputs) == 0 {
		return
	}
	t := kit.GetTheme(c)
	columnInset, maxWidth := t.Space(3+composerTextInset), float32(conversationColumnWidth)
	background, radius := t.Colors.Editor, t.Metrics.RadiusLarge
	if floating {
		columnInset = t.Space(3)
		maxWidth -= 2 * columnInset
		background, radius = t.Colors.Elevated, 10
	}
	ui.Row(c).Padding(0, columnInset).Justify(ui.Center).Children(func() {
		// 抽屉只绘制上沿和两侧。
		inset := t.MenuPadding()
		queue := ui.Column(c.Key(key)).Grow(1).Shrink(1).MinWidth(0).MaxWidth(maxWidth).
			Padding(inset-1, inset-1, inset, inset-1).Gap(0).
			Background(background).Radius(radius, radius, 0, 0).BorderWidth(1, 1, 0, 1).BorderColor(t.Colors.Border)
		collapsed := ui.Local(queue, "collapsed", func() bool { return false })
		queue.Children(func() {
			// 2. 标题沿用过程行的图标和文字列。
			label := fmt.Sprintf(d.t("queued.count"), len(inputs))
			toggle := kit.StyleInlineListRow(c, ui.ButtonBase(c).Label(label).Expanded(!*collapsed))
			toggle.Children(func() {
				chevron := kit.IconChevronDown
				if *collapsed {
					chevron = kit.IconChevronRight
				}
				kit.ListRowIconSlot(c).Children(func() {
					ui.Icon(c, chevron).Size(kit.IconSizeDefault, kit.IconSizeDefault).TextColor(t.Colors.Muted)
				})
				t.TextRole(ui.Text(c, label).SingleLine(), kit.TextUI).TextColor(t.Colors.Muted)
			})
			if toggle.Clicked() {
				*collapsed = !*collapsed
			}
			// 3. 队列超出三行时只滚动条目，标题和输入框位置不变。
			kit.DisclosureBody(c, !*collapsed, func() {
				const maxVisibleInputs = 3
				steerTurnID := tab.pendingInputs.SteerTurnID
				if tab.externalCapabilities != nil && !tab.externalCapabilities.SupportsSteer {
					steerTurnID = ""
				}
				turnID := tab.getSessionInfo().ActiveTurnID
				ui.Scroll(c).Height(float32(min(len(inputs), maxVisibleInputs)) * t.Metrics.ControlHeight).Shrink(0).Gap(0).Children(func() {
					for _, input := range inputs {
						d.pendingInputRow(tab, c.Key(input.ItemID), input, steerTurnID, turnID)
					}
				})
			})
		})
	})
}

// pendingInputRow 绘制单行预览、补充和图片信息，以及可取回或移动该输入的操作。
func (d *Desktop) pendingInputRow(tab *sessionTab, c *ui.Context, input session.PendingInput, steerTurnID, turnID defs.TurnID) {
	t := kit.GetTheme(c)
	row := kit.StyleInlineListRow(c, ui.Row(c))
	row.Children(func() {
		// 1. 预览和辅助信息沿用标题的文字起点。
		kit.ListRowIconSlot(c)
		ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(t.Space(2)).AlignItems(ui.Center).Children(func() {
			label := input.Preview
			if label == "" && input.ImageCount == 0 {
				label = d.t("message")
			}
			if label != "" {
				preview := kit.RowTitle(c, label).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
				full, _ := c.MeasureText(0, ui.Span{Text: label, Font: t.Typography.Font, Size: t.Typography.BodySize, Weight: 400})
				if width := preview.Bounds().W; width > 0 && full > width {
					kit.Tooltip(c, preview, label)
				}
			}
			if input.IsSteer {
				t.TextRole(ui.Text(c, d.t("pending.steer")).SingleLine().Shrink(0), kit.TextCaption).TextColor(t.Colors.Muted)
			}
			if input.ImageCount > 0 {
				ui.Row(c).Shrink(0).Gap(t.Space(1)).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, kit.IconImage).Size(kit.IconSizeDefault, kit.IconSizeDefault).TextColor(t.Colors.Muted)
					t.TextRole(ui.Text(c, fmt.Sprintf(d.t("pending.images"), input.ImageCount)).SingleLine().Shrink(0), kit.TextCaption).TextColor(t.Colors.Muted)
				})
			}
		})
		// 2. 操作始终占位，光标或键盘焦点进入时只改变可见性。
		ui.Row(c).Shrink(0).Gap(t.Space(1)).AlignItems(ui.Center).Children(kit.IconButtonGroup(c, kit.IconButtonCompact, func() {
			retrieve := kit.IconButtonTip(c.Key("retrieve"), kit.IconPencil, d.t("retrieve"))
			if retrieve.Clicked() {
				d.queueAction(tab, "retrieve", input.ItemID, "")
			}
			buttons := []ui.Element{retrieve}
			if !input.IsSteer && steerTurnID != "" {
				steer := kit.IconButtonTip(c.Key("steer"), kit.IconArrowUp, d.t("join.this.turn"))
				if steer.Clicked() {
					d.queueAction(tab, "steer", input.ItemID, steerTurnID)
				}
				buttons = append(buttons, steer)
			}
			var items []kit.MenuItem
			if !input.IsSteer && turnID != "" {
				items = append(items, kit.MenuItem{Title: d.t("prioritize"), Secondary: true, OnSelect: func() { d.queueAction(tab, "prioritize", input.ItemID, turnID) }}, kit.MenuItem{Separator: true})
			}
			items = append(items, kit.MenuItem{Title: d.t("withdraw"), Secondary: true, OnSelect: func() {
				d.confirm = confirmation{Kind: "withdraw", Conversation: tab.workspace.record, ItemID: input.ItemID, Name: input.Preview}
				d.confirmOpen = true
			}})
			menu := kit.IconButtonTip(c.Key("actions"), kit.IconEllipsis, d.t("pending.actions"))
			d.handleMenuClosed(tab, kit.MenuButton(c, menu, items))
			kit.RevealListRowActions(row, append(buttons, menu)...)
		}))
	})
}

// resendTurn 把该 Turn 的用户输入原样重新提交到当前对话。
func (d *Desktop) resendTurn(tab *sessionTab, turnID defs.TurnID) {
	// 1. 取该 Turn 的用户消息内容；找不到时没有可重发的输入。
	var content []*defs.Content
	for _, view := range tab.items {
		if view.Item.TurnID == turnID && isUserMessage(view.Item) {
			content = slices.Clone(view.Item.Message.Content)
			break
		}
	}
	if len(content) == 0 || d.client == nil {
		return
	}
	// 2. 失败只提示，不改动草稿。
	conversationID, client := tab.workspace.record.ID, d.client
	d.tasks.Go(func() {
		_, err := client.SubmitInput(d.ctx, &runtimeclient.SubmitInputRequest{ConversationID: conversationID, Mode: session.SessionInputModeSteer, Content: content})
		d.window.Update(func() {
			if !d.closed && err != nil {
				d.showFailure(err)
			}
		})
	})
}

// exportConversation 把已加载的 Item 导出为 Markdown，写入用户在保存对话框里选的文件。
func (d *Desktop) exportConversation(tab *sessionTab, conv defs.Conversation) {
	// 1. 导出内容取窗口线程当下已加载的 Item。
	// 手测（macOS 真机）：对话菜单或命令面板选「导出为 Markdown」，应弹出系统保存对话框，默认文件名是对话标题加 .md；
	// 选位置确认后出现「已导出」通知并带路径，文件内容是整段对话；在对话框里点取消不应出现任何提示。
	title := conversationTitle(conv)
	markdown := buildMarkdownExport(title, d.t("you"), d.t("assistant"), tab.items)
	win := d.window
	parent, _ := win.(*mygo.Window)
	defaultName := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(title) + ".md"
	dialogTitle := d.t("export.markdown")
	// 2. 保存对话框和写文件在任务里进行；取消不产生提示。
	d.tasks.Go(func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: dialogTitle, DefaultPath: defaultName, Filters: []mygo.FileFilter{{Name: "Markdown", Extensions: []string{"md"}}}})
		if err == nil && path != "" {
			err = os.WriteFile(path, []byte(markdown), 0o644)
		}
		win.Update(func() {
			if d.closed || err == nil && path == "" {
				return
			}
			if err != nil {
				d.showToast(kit.ToastOpt{Title: d.t("export.failed"), Description: err.Error(), Kind: kit.ToastError})
				return
			}
			d.showSuccess(d.t("export.done"), path)
		})
	})
}

// queueAction 执行原子队列操作，取回成功才更新原对话草稿。
func (d *Desktop) queueAction(tab *sessionTab, kind string, itemID defs.ItemID, turnID defs.TurnID) {
	// 1. 保存原目标，异步失败不覆盖草稿；菜单选择后焦点回到输入框。
	tab.composer.composerFocusRequested = true
	key := draftKey{cmp.Or(d.serverID, d.profileID), tab.workspace.record.ID}
	if tab.composer.draft == nil {
		tab.composer.draft = &conversationDraft{}
	}
	draft := tab.composer.draft
	client := d.client
	d.tasks.Go(func() {
		var content []*defs.Content
		var err error
		switch kind {
		case "retrieve":
			content, err = client.WithdrawInput(d.ctx, key.ConversationID, itemID, true)
		case "steer":
			err = client.SteerInput(d.ctx, key.ConversationID, itemID, turnID)
		case "prioritize":
			err = client.InterruptTurnWithInput(d.ctx, key.ConversationID, turnID, itemID)
		}
		d.window.Update(func() {
			if d.closed {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			if kind == "retrieve" {
				draft.Content = content
				draft.InputID = ""
			}
		})
	})
}

// chooseFiles 将系统选择器的结果放入打开它的草稿。
func (d *Desktop) chooseFiles(key draftKey, draft *conversationDraft) {
	win := d.window
	parent, _ := win.(*mygo.Window)
	executorID, _ := d.getWorkLocationExecutor()
	d.tasks.Go(func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Multiple: true})
		win.Update(func() {
			if d.closed {
				return
			}
			if err != nil {
				d.showFailure(err)
				return
			}
			if key.ServerID == cmp.Or(d.serverID, d.profileID) {
				d.addDraftFiles(key, draft, executorID, paths)
			}
		})
	})
}

// addImageBytes 在桌面短任务中解码和编码剪贴板图片。
func (d *Desktop) addImageBytes(draft *conversationDraft, data [][]byte, names []string) {
	// 1. 任务捕获实际草稿对象，返回后不重新按当前页面查找。
	d.tasks.Go(func() {
		attachments, err := prepareImageAttachments(d.ctx, data, names)
		d.window.Update(func() {
			if !d.closed {
				d.acceptImageAttachments(draft, attachments, err)
			}
		})
	})
}

// prepareImageAttachments 按输入顺序解码图片并生成完整 Content。
func prepareImageAttachments(ctx context.Context, data [][]byte, names []string) ([]imageAttachment, error) {
	// 1. 图片处理不访问窗口状态，取消后不再读取后续图片。
	attachments := []imageAttachment{}
	var preparationError error
	for index, payload := range data {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 2. 大图缩放后编码；草稿和提交都使用同一份图片字节。
		payload, err := compressDraftImage(ctx, payload)
		if err != nil {
			preparationError = errors.Join(preparationError, err)
			continue
		}
		bitmap, err := ui.DecodeBitmap(payload)
		if err != nil {
			preparationError = errors.Join(preparationError, err)
			continue
		}
		url := "data:" + http.DetectContentType(payload) + ";base64," + base64.StdEncoding.EncodeToString(payload)
		attachments = append(attachments, imageAttachment{Content: &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: url, Alt: names[index]}}, Bitmap: bitmap, Bytes: len(payload)})
	}
	return attachments, preparationError
}

// compressDraftImage 保留小图，大图等比缩小并编码为 JPEG 或保留透明度的 PNG。
func compressDraftImage(ctx context.Context, payload []byte) ([]byte, error) {
	// 1. 保留不超过 1 MiB 的原始文件；大图解码为单帧像素。
	const targetSize = 1 << 20
	if len(payload) <= targetSize {
		return payload, nil
	}
	src, _, err := image.Decode(bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	longEdge := max(bounds.Dx(), bounds.Dy())
	opaque, _ := src.(interface{ Opaque() bool })
	useJPEG := opaque != nil && opaque.Opaque()
	// 2. 从长边最多 2048 开始编码，超过目标时继续缩小。
	var encoded bytes.Buffer
	for edge := min(longEdge, 2048); ; edge = max(1, edge*3/4) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var resized image.Image = src
		if edge < longEdge {
			dimensions := image.Rect(0, 0, max(1, bounds.Dx()*edge/longEdge), max(1, bounds.Dy()*edge/longEdge))
			pixels := image.NewNRGBA(dimensions)
			draw.BiLinear.Scale(pixels, dimensions, src, bounds, draw.Src, nil)
			resized = pixels
		}
		encoded.Reset()
		if useJPEG {
			err = jpeg.Encode(&encoded, resized, &jpeg.Options{Quality: 85})
		} else {
			err = png.Encode(&encoded, resized)
		}
		if err != nil {
			return nil, err
		}
		if encoded.Len() <= targetSize {
			return encoded.Bytes(), nil
		}
	}
}

// acceptImageAttachments 在主线程校验最新草稿容量并加入已准备图片。
func (d *Desktop) acceptImageAttachments(draft *conversationDraft, attachments []imageAttachment, preparationError error) {
	// 1. 读取原草稿本次最新附件，容量只在写入处验证。
	total := draftImageBytes(draft.Content)
	for _, attachment := range attachments {
		total += attachment.Bytes
	}
	if total > attachmentLimit {
		d.showToast(kit.ToastOpt{Title: d.t("images.exceed.10.mib"), Kind: kit.ToastError})
		return
	}
	// 2. 保留原图片顺序和提交生命周期，部分读取失败不丢其他内容。
	for _, attachment := range attachments {
		draft.Content = append(draft.Content, attachment.Content)
		draft.InputID = ""
		d.images[imageResourceKey{url: attachment.Content.Image.DataURL}] = &imageResource{Source: attachment.Bitmap}
	}
	if preparationError != nil {
		d.showToast(kit.ToastOpt{Title: d.t("image.read.failed"), Description: preparationError.Error(), Kind: kit.ToastError})
	}
}

// loadSkillCatalog 返回来源 key 下的技能目录；首次请求时发出 skill/list，同一来源之后直接复用结果。
func (d *Desktop) loadSkillCatalog(key skillCatalogKey) *skillCatalog {
	// 1. 已请求过的来源（含请求中）直接返回；没连上时不登记，连上后再请求。
	if catalog := d.skillCatalogs[key]; catalog != nil {
		return catalog
	}
	catalog := &skillCatalog{Loading: true}
	if d.client == nil {
		return catalog
	}
	d.skillCatalogs[key] = catalog
	// 2. 已有对话只带 ConversationID；草稿带 Agent 和默认 Executor 的目录。
	request := runtimeclient.GetSkillsRequest{ConversationID: key.ConversationID, IncludeDisabled: key.IncludeDisabled}
	if key.ConversationID == "" {
		request.AgentName = key.AgentName
		request.ExecutorSettings = defs.ExecutorSettings{DefaultExecutorID: key.ExecutorID, WorkspaceDirectories: map[string]string{key.ExecutorID: key.Directory}}
	}
	client := d.client
	d.tasks.Go(func() {
		skills, err := client.GetSkills(d.ctx, &request)
		d.window.Update(func() {
			// 3. 仅接收仍登记在此键上的请求结果。
			if d.closed || d.skillCatalogs[key] != catalog {
				return
			}
			catalog.Skills, catalog.Err, catalog.Loading = skills, err, false
		})
	})
	return catalog
}

// interruptTurn 请求停止对话里运行中的 Turn。
func (d *Desktop) interruptTurn(conversationID defs.ConversationID) {
	client := d.client
	d.tasks.Go(func() {
		_, err := client.InterruptTurn(d.ctx, conversationID)
		d.window.Update(func() {
			if !d.closed && err != nil {
				d.showFailure(err)
			}
		})
	})
}
