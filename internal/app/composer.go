package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/VaalaCat/mygo"
	"github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"

	"github.com/VaalaCat/openvaala/pkg/session"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/google/uuid"
	"golang.org/x/image/draw"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/VaalaCat/openvaala/pkg/runtime"
)

// getDraft 取得主输入区的草稿，首次编辑时创建。
func (c *sessionComposer) getDraft() *conversationDraft {
	// 1. 从其他标签添加材料也使用同一份草稿。
	if c.draft == nil {
		c.draft = &conversationDraft{}
	}
	return c.draft
}

// composerView 编辑完整 Content 草稿，保留材料、图片及异步提交归属。
func (d *Desktop) composerView(tab *sessionTab, availableHeight func() float32) {
	// 1. 草稿按服务器和对话只保存一份，文本是本次构建的临时编辑值。
	server := cmp.Or(tab.workspace.server, d.serverConnection)
	key := draftKey{cmp.Or(server.serverID, server.profileID), tab.workspace.record.ID}
	if tab.composer.draft == nil {
		tab.composer.draft = d.parkedDrafts[key]
		delete(d.parkedDrafts, key)
	}
	// 新建页草稿创建后迁出；只在草稿对象更换时重绑视图。
	ui.DynamicOn(func() *conversationDraft {
		draft := tab.composer.getDraft()
		draft.draftChanged.Get()
		return draft
	}, func(draft *conversationDraft) {
		t := kit.GetTheme()
		// 2. 输入卡只持有视图，附件和补全写入同一份草稿。
		kit.Composer(kit.ComposerOpt{
			Recessed:         tab.workspace.referenceOpen.Get,
			FileDropDisabled: func() bool { return !d.canUseComposerActions(tab) },
			Pending: func(_, _ float32, _ s.Color) {
				d.pendingInputsView(tab)
			},
			OnFileDrop: func(files []string) {
				executorID, _ := d.getWorkLocationExecutor()
				d.addDraftFiles(key, draft, executorID, files)
				draft.draftChanged.Notify()
			},
			Content: func(composer, content ui.Element) {
				text := draftText(draft.Content)
				d.attachmentsView(tab, draft)
				input := d.composerInput(tab, key, draft, &text)
				completionAnchor := kit.ComposerInput(composer, content, input, availableHeight)
				d.slashCompletionView(tab, completionAnchor, input, draft)
				ui.Dynamic(func() {
					draft.draftChanged.Get()
					if draft.Error != "" {
						ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(t.Space(2)), s.Padding(0, t.Space(1))).Children(func() {
							kit.FieldMessage(kit.MessageError, draft.Error).Style(s.Width(s.Fill), s.MinWidth(0))
							if draft.NeedsProvider {
								kit.PrimaryButton(d.t("onboarding.add")).Style(s.AlignSelf(s.Start), s.MaxWidth(s.Fill)).OnClick(func() {
									d.openProviderOnboarding()
								})
							}
						})
					}
				})
				d.composerToolbar(tab, composer, key, draft)
			},
		})
	})
}

// attachmentsView 在输入框上方显示附件和可折叠的上下文材料。
func (d *Desktop) attachmentsView(tab *sessionTab, draft *conversationDraft) {
	// 1. 草稿预览只显示图片、引用、文件及显式附带的材料。
	parts := ui.NewMemoFunc(func() []*defs.Content {
		draft.draftChanged.Get()
		var out []*defs.Content
		for _, p := range draft.Content {
			if p != nil && (p.Reference != nil || p.Image != nil || p.File != nil) {
				out = append(out, p)
			}
		}
		return out
	}, slices.Equal[[]*defs.Content])
	materials := ui.NewMemoFunc(func() []*defs.Content {
		draft.draftChanged.Get()
		var out []*defs.Content
		for _, part := range draft.Content {
			if part != nil && part.Text != nil && part.Text.IsContext {
				out = append(out, part)
			}
		}
		return out
	}, slices.Equal[[]*defs.Content])
	ui.Show(func() bool { return len(parts.Get())+len(materials.Get()) > 0 }, func() {
		kit.ComposerPreviews(func() {
			ui.Show(func() bool { return len(parts.Get()) > 0 }, func() {
				t := kit.GetTheme()
				ui.Row().Key("composer-chips").Style(s.Wrap(true), s.MinWidth(0), s.Gap(t.Space(2))).Children(func() {
					ui.For(parts.Get, func(p *defs.Content) *defs.Content { return p }, func(p *defs.Content) {
						if p.Reference != nil {
							d.referenceChip(tab, p, draft)
							return
						}
						state := draft.Files[p]
						if state == nil {
							d.attachmentCard(tab, p, draft, nil)
							return
						}
						// 文件读取完成后可能改为图片，只更新对应的附件。
						ui.Dynamic(func() { state.changed.Get(); d.attachmentCard(tab, p, draft, draft.Files[p]) })
					})
				})
			})
			// 2. 只在材料增删时挂载或卸载折叠区。
			ui.For(materials.Get, func(part *defs.Content) *defs.Content { return part }, func(part *defs.Content) {
				key := fmt.Sprintf("material-%p", part)
				open := ui.NewSignal(tab.itemExpanded[key])
				kit.Disclosure(d.t("context.material"), open, func() { d.outputView(d.t("context.material"), d.t("copy.output"), part.Text.Text, false) })
				ui.Watch(open.Get, func(v, _ bool) { tab.itemExpanded[key] = v })
			})
		})
	})
}

// setText 在草稿正文改变时替换文字并清除原输入编号。
func (draft *conversationDraft) setText(text string) {
	// 1. 输入框同步相同正文时沿用原编号。
	if text != draftText(draft.Content) {
		draft.Content = replaceDraftText(draft.Content, text)
		draft.InputID = ""
	}
}

// focusOnActivation 在切换到主会话时聚焦已挂载的编辑器，或交给本次挂载处理。
func (c *sessionComposer) focusOnActivation() {
	// 1. 已显示的分屏直接接收键盘输入。
	if c.composerHandle.Valid() {
		c.composerHandle.Focus()
		return
	}
	c.focusOnMount = true
}

// composerInput 绘制消息输入框并处理发送、排队、停止、取回上一条和粘贴附件；text 在输入变化时被改写。
func (d *Desktop) composerInput(tab *sessionTab, key draftKey, draft *conversationDraft, text *string) *ui.TextAreaElement {
	// 1. 输入框绑定草稿内容与当前会话的占位提示。
	value := ui.NewSignal(*text)
	input := kit.TextAreaWith(value, kit.InputOpt{Role: kit.InputRoleEmbedded, Placeholder: d.t("message.skill")})
	input.Key("composer-text").Label(d.t("message")).Ref(&tab.composer.composerHandle)
	tab.composer.composerSelection = input.TextSelection
	tab.composer.composerClock = ui.Current().Now
	if selection := draft.resumeSelection; selection != nil {
		draft.resumeSelection = nil
		input.SetTextSelection(selection[0], selection[1])
	}
	if tab.composer.focusOnMount {
		tab.composer.focusOnMount = false
		input.AutoFocus()
	}
	if d.getExternalAgent(tab) != nil {
		input.Placeholder(d.t("message.command"))
	}
	ui.Watch(func() string { draft.draftChanged.Get(); return draftText(draft.Content) }, func(next, _ string) { *text = next; value.Set(next) })
	ui.Effect(func() {
		draft.draftChanged.Get()
		if tab.composer.composerCaretRequested {
			pos := tab.composer.composerRequestedCaret
			input.SetTextSelection(pos, pos)
			tab.composer.composerCaret = pos
			tab.composer.composerCaretRequested = false
		}
	})
	input.OnPaste(func(_ string) bool {
		if !d.canUseComposerActions(tab) {
			return false
		}
		defer draft.draftChanged.Notify()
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
		switch k.Key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyHome, ui.KeyEnd, ui.KeyUp, ui.KeyDown:
			draft.draftChanged.Notify()
		}
		// 1. MyGo 在组字期间不分发此回调；技能补全浮层在它之前接管 Enter、Tab、方向键和 Esc。
		// 手测：用拼音输入法组字时按 Enter 选词，消息不应被发送（TestComposerInput 只覆盖框架的组字事件，真实输入法要人工确认）。
		// 只同步本帧之后的新输入。补全菜单可能已改写草稿，而编辑器仍显示本帧的旧词。
		if typed := k.Text(); typed != *text {
			draft.setText(typed)
		}
		mods, previous, next := getAdjacentTabKeys()
		switch {
		case k.Mods == mods && (k.Key == previous || k.Key == next):
			pane := tab.workspace.selectedPane
			offset := 1
			if k.Key == previous {
				offset = -1
			}
			tab.workspace.activateTab(pane, pane.selectedTabIndex+offset)
			return true
		case k.Key == ui.KeyEnter && k.Mods == 0:
			d.submitDraft(tab, key, session.SessionInputModeSteer)
			return true
		// 手测：真实按 Ctrl+Enter（macOS 是 Command+Enter）。Turn 运行中且输入框有内容时，消息进入排队区而不是插队，
		// 同时排队按钮的提示文字显示同一个快捷键；Turn 空闲时按它与 Enter 一样直接发送。
		case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
			d.submitDraft(tab, key, session.SessionInputModeNormal)
			return true
		// 2. 有运行中的 Turn 且输入框为空时，Escape 停止它。
		case k.Key == ui.KeyEscape && k.Mods == 0 && d.canUseComposerActions(tab) && tab.getSessionInfo().ActiveTurnID != "" && !isContentPresent(draft.Content):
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
	input.OnChange(func() {
		*text = value.Peek()
		draft.setText(*text)
		_, tab.composer.composerCaret = input.TextSelection()
		draft.draftChanged.Notify()
	})
	return input
}

// slashCompletionView 在光标所在的词以 / 开头时，于输入区上方显示技能补全浮层；选中后把该词换成 /name。
func (d *Desktop) slashCompletionView(tab *sessionTab, anchor ui.Element, input *ui.TextAreaElement, draft *conversationDraft) {
	// 1. 只在输入框有焦点且光标所在的词以 / 开头时打开，同一来源的技能只请求一次。
	var matches []skill.SkillInfo
	kit.CompletionMenu(anchor, input, func() kit.CompletionOpt {
		if !d.canUseComposerActions(tab) {
			matches = nil
			return kit.CompletionOpt{}
		}
		draft.draftChanged.Get()
		tab.optionsChanged.Get()
		tab.activeTurnChanged.Get()
		text := draftText(draft.Content)
		_, tab.composer.composerCaret = input.TextSelection()
		matches = nil
		query, isSlash := getSlashQuery(text, tab.composer.composerCaret)
		key := getSkillCatalogKey(tab.workspace.record.ID, d.newAgent, d.newExecutor, d.newDirectory)
		agent := d.getExternalAgent(tab)
		opt := kit.CompletionOpt{Open: isSlash && input.Focused(), Empty: d.t("no.matching.skills")}
		if opt.Open {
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
		return opt
	}, func(selected int) {
		if !d.canUseComposerActions(tab) {
			return
		}
		text := draftText(draft.Content)
		if selected < 0 || selected >= len(matches) {
			return
		}
		value, caret := insertSlashSkillAt(text, matches[selected].Name, tab.composer.composerCaret)
		draft.setText(value)
		tab.composer.composerRequestedCaret, tab.composer.composerCaretRequested = caret, true
		input.Focus()
		draft.draftChanged.Notify()
	})
}

// composerToolbar 绘制输入区底部：添加附件在左，会话控件、排队和发送（或停止）在右。
func (d *Desktop) composerToolbar(tab *sessionTab, composer ui.Element, key draftKey, draft *conversationDraft) {
	tab.composer.composerClock = ui.Current().Now
	sheet := ui.NewSignal(false)
	// 组件形态选择：触控面板独立于会随通知重绘的触发器。
	if d.isTouchPlatform() {
		kit.BottomSheet(sheet, d.t("model"), func() { d.modelOptionsContent(tab, sheet) })
	}
	kit.ComposerToolbar(func() {
		add := kit.IconButtonTip(kit.IconPlus, d.t("add.files")).Disabled(func() bool { return !d.canUseComposerActions(tab) })
		add.OnClick(func() {
			d.chooseFiles(key, draft)
		})
	}, func() {
		// 1. 模型控件按结构更新，目录按钮和它的弹层常驻。
		size := composer.Size()
		narrow := ui.NewMemo(func() bool { w := size.Get().Width; return w > 0 && w < composerFoldWidth })
		ui.Row().Style(s.Shrink(1), s.MinWidth(0), s.Gap(kit.GetTheme().Metrics.ComposerGap), s.Align(s.Center)).Children(func() {
			ui.DynamicOn(func() sessionControlKey {
				key := d.getSessionControlKey(tab)
				key.narrow = narrow.Get()
				return key
			}, func(key sessionControlKey) { d.sessionControls(tab, key.narrow, sheet) })
			d.workLocationButton(tab, narrow.Get)
		})
	}, func() {
		// 2. 只有运行轮次的开始和结束改变排队入口，输入过程只更新禁用态。
		running := ui.NewMemo(func() bool { tab.activeTurnChanged.Get(); return tab.getRunningTurnID() != "" })
		canSubmit := ui.NewMemo(func() bool {
			d.navigationChanged.Get()
			draft.draftChanged.Get()
			d.connectionChanged.Get()
			tab.activeTurnChanged.Get()
			return d.connectionState == runtimeclient.ConnectionConnected && !draft.Pending && draft.filesReady() && isContentPresent(draft.Content) && d.isDraftTargetReady(tab, key)
		})
		usage := d.getContextUsageReading(tab)
		kit.ComposerActions(kit.ComposerActionsOpt{
			ShowContext: func() bool {
				if tab.workspace.record.ID == "" {
					return false
				}
				w := composer.Size().Get().Width
				return d.isTouchPlatform() || w > 0 && w < composerFoldWidth
			},
			ContextRatio: func() float32 { return usage.Get().ratio },
			ContextMenu: func(button ui.Element) {
				d.bindContextUsageMenu(tab, tab.getSessionInfo(), button, usage.Get)
			},
			ShowQueue:  running.Get,
			QueueLabel: d.t("queue"),
			QueueHint:  fmt.Sprintf(d.t("queue.hint"), getQueueShortcut()),
			CanSubmit:  canSubmit.Get,
			CanStop: func() bool {
				d.connectionChanged.Get()
				return d.connectionState == runtimeclient.ConnectionConnected && d.canUseComposerActions(tab)
			},
			Primary: func() kit.ComposerPrimaryAction {
				draft.draftChanged.Get()
				d.connectionChanged.Get()
				tab.activeTurnChanged.Get()
				action := kit.ComposerPrimaryAction{Label: d.t("send"), Hint: fmt.Sprintf(d.t("send.hint"), "Enter")}
				switch {
				case draft.Pending:
					action = kit.ComposerPrimaryAction{Label: d.t("sending"), Hint: d.t("sending"), Sending: true}
				case !d.canUseComposerActions(tab):
					action.Hint = d.t("loading.history")
				case running.Get() && !isContentPresent(draft.Content):
					action = kit.ComposerPrimaryAction{Label: d.t("stop"), Hint: fmt.Sprintf(d.t("stop.hint"), "Esc"), Stopping: true}
				}
				action.SendStarted, action.SendAcknowledged = draft.sendStarted, draft.sendAcknowledged
				if d.connectionState != runtimeclient.ConnectionConnected {
					action.Hint = d.t("connecting")
				}
				if d.connectionError != nil {
					action.Hint = d.getConnectionTooltip()
				}
				return action
			},
			OnQueue: func() { d.submitDraft(tab, key, session.SessionInputModeNormal) },
			OnStop:  func() { d.interruptTurn(key.ConversationID) },
			OnSend: func() bool {
				// 平台行为：触控首次发送时引导配置模型，发起新轮时收起键盘。
				if d.isTouchPlatform() && tab.workspace.record.ID == "" && d.isProviderMissing(tab) {
					d.openProviderOnboarding()
					return false
				}
				d.submitDraft(tab, key, session.SessionInputModeSteer)
				return d.isTouchPlatform() && !running.Peek() && draft.Pending
			},
		})
	})
}

// canUseComposerActions 当前输入区的服务器操作是否可用？首屏打开及服务器交接期间只编辑文字。
func (d *Desktop) canUseComposerActions(tab *sessionTab) bool {
	d.navigationChanged.Get()
	return tab.workspace == d.workspace && tab.workspace.server == d.serverConnection && d.getVisibleConversationOpening() == nil &&
		(d.opening == nil || d.opening.tab.workspace.server != d.serverConnection)
}

// isDraftTargetReady 草稿能否发往新对话或已订阅的会话？外部历史恢复期间输入照常入队。
func (d *Desktop) isDraftTargetReady(tab *sessionTab, key draftKey) bool {
	return d.canUseComposerActions(tab) && key.ConversationID == tab.workspace.record.ID &&
		(key.ConversationID == "" || tab.readingReady || tab.historyRestoring)
}

// submitDraft 提交原草稿快照，成功只移除实际发送部分。
func (d *Desktop) submitDraft(tab *sessionTab, key draftKey, mode session.SessionInputMode) {
	// 1. 捕获完整内容和创建参数，禁止重复 pending 提交。
	submittedSession, submittedSource := tab.sessionID, tab.historySource
	draft := tab.composer.draft
	if draft == nil || draft.Pending || !draft.filesReady() || !isContentPresent(draft.Content) || d.client == nil || d.connectionState != runtimeclient.ConnectionConnected || !d.isDraftTargetReady(tab, key) {
		return
	}
	defer draft.draftChanged.Notify()
	if !d.isTouchPlatform() {
		tab.composer.composerHandle.Focus()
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
		return
	}
	clock := tab.composer.composerClock
	if clock == nil {
		clock = time.Now
	}
	draft.Pending = true
	draft.sendStarted, draft.sendAcknowledged = clock(), time.Time{}
	queued := tab.getRunningTurnID() != ""
	draft.Error, draft.NeedsProvider = "", false
	if draft.InputID == "" {
		draft.InputID = defs.InputID(uuid.NewString())
	}
	inputID := draft.InputID
	sent := slices.Clone(draft.Content)
	server, client := d.serverConnection, d.client
	executorID, directory := d.getWorkLocationExecutor()
	type upload struct {
		uploadID string
		data     []byte
	}
	staged := map[*defs.Content]upload{}
	for part, file := range draft.Files {
		if file.data != nil {
			staged[part] = upload{file.uploadID, file.data}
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
	if tab.externalCapabilities != nil && !tab.externalCapabilities.SupportsSteer && mode == session.SessionInputModeSteer && queued {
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
					defer draft.draftChanged.Notify()

					if d.closed {
						return
					}
					newKey := draftKey{key.ServerID, created.ID}
					d.parkedDrafts[newKey] = draft
					if tab.composer.draft == draft {
						tab.composer.draft = nil
					}
					if d.workspace.record.ID == "" {
						composer := d.workspace.getRootSessionTab().composer
						if composer.draft == draft {
							composer.draft = nil
							composer.focusOnMount = composer.composerHandle.Focused()
						}
					}
					if d.parkedDrafts[key] == draft {
						delete(d.parkedDrafts, key)
					}
					if d.serverConnection == server && d.getSelectedReadingTarget().Request == requestID {
						focused := tab.composer.composerHandle.Focused()
						if tab.composer.composerHandle.Valid() {
							start, end := tab.composer.composerSelection()
							draft.resumeSelection = &[2]int{start, end}
						}
						d.openConversation(created.ID, created.RootSessionID, created)
						opened := d.opening.tab
						record := defs.Session{ID: created.RootSessionID, ConversationID: created.ID, AgentName: create.AgentName, Model: create.Model}
						if agent := d.getExternalAgent(tab); agent != nil {
							record.External = &defs.ExternalSession{AgentType: agent.Type}
							opened.externalOptions = tab.externalOptions
						}
						opened.workspace.sessionInfos = []runtime.SessionRuntimeInfo{{Session: record}}
						opened.models, opened.modelsLoaded = tab.models, tab.modelsLoaded
						opened.composer.focusOnMount = focused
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
				defer draft.draftChanged.Notify()

				if d.closed {
					return
				}
				if state := draft.Files[part]; state != nil {
					defer state.changed.Notify()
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
		var submitted defs.ItemID
		if err == nil {
			submitted, err = client.SubmitInput(d.ctx, &runtimeclient.SubmitInputRequest{ConversationID: conversationID, InputID: inputID, Mode: mode, Content: outgoing})
		}
		d.window.Update(func() {
			defer draft.draftChanged.Notify()

			if d.closed {
				return
			}
			draft.Pending = false
			draft.sendAcknowledged = clock()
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
			target := tab
			if key.ConversationID == "" {
				if d.opening != nil && d.opening.tab.workspace.server == server && d.opening.tab.workspace.record.ID == conversationID {
					target = d.opening.tab
				} else if d.workspace.server == server && d.workspace.record.ID == conversationID {
					target = d.workspace.getRootSessionTab()
				}
			}
			if submitted != "" && target.workspace.server == server && target.workspace.record.ID == conversationID && (target != tab || tab.sessionID == submittedSession && (submittedSource == "" || tab.historySource == submittedSource)) {
				if target.submittedItems == nil {
					target.submittedItems = make(map[defs.ItemID]bool)
				}
				target.submittedItems[submitted] = queued
				target.itemsChanged.Notify()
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

// pendingInputsView 在输入区上沿显示待处理队列，折叠时预览下一条。
func (d *Desktop) pendingInputsView(tab *sessionTab) {
	if tab.queueExpanded == nil {
		tab.queueExpanded = ui.NewSignal(false)
	}
	inputs := func() []session.PendingInput { tab.pendingInputsChanged.Get(); return tab.pendingInputs.Inputs }
	count := func() int { return len(inputs()) }
	title := func() string { return fmt.Sprintf(d.t("queued.count"), count()) }
	preview := func() (text, detail string) {
		// 1. 服务端按处理顺序排列，第一条即下一条。
		queue := inputs()
		if len(queue) == 0 {
			return "", ""
		}
		text, detail, images := d.getPendingInputSummary(queue[0])
		return cmp.Or(text, images), detail
	}
	ui.Show(func() bool { return count() > 0 }, func() {
		kit.ComposerQueue(title(), count(), func() {
			ui.For(inputs, func(v session.PendingInput) defs.ItemID { return v.ItemID }, func(v session.PendingInput) {
				type row struct {
					input       session.PendingInput
					steer, turn defs.TurnID
				}
				ui.DynamicOn(func() row {
					tab.pendingInputsChanged.Get()
					tab.optionsChanged.Get()
					tab.activeTurnChanged.Get()
					steer := tab.pendingInputs.SteerTurnID
					if tab.externalCapabilities != nil && !tab.externalCapabilities.SupportsSteer {
						steer = ""
					}
					for _, next := range tab.pendingInputs.Inputs {
						if next.ItemID == v.ItemID {
							return row{next, steer, tab.getSessionInfo().ActiveTurnID}
						}
					}
					return row{}
				}, func(r row) {
					if r.input.ItemID != "" {
						d.pendingInputRow(tab, r.input, r.steer, r.turn)
					}
				})
			})
		}, kit.ComposerQueueOpt{Expanded: tab.queueExpanded, Title: title, Count: count, Preview: preview})
	})
}

// setPendingInputs 更新待发队列，保留同一批队列的展开选择。
func (tab *sessionTab) setPendingInputs(next session.SessionPendingInputs) {
	// 1. 相同快照不刷新队列。
	if tab.pendingInputs.SteerTurnID == next.SteerTurnID && slices.Equal(tab.pendingInputs.Inputs, next.Inputs) {
		return
	}
	// 2. 旧队列没有任何一条保留时恢复默认折叠。
	if tab.queueExpanded != nil && tab.queueExpanded.Peek() {
		if !slices.ContainsFunc(next.Inputs, func(input session.PendingInput) bool {
			return slices.ContainsFunc(tab.pendingInputs.Inputs, func(previous session.PendingInput) bool {
				return previous.ItemID == input.ItemID
			})
		}) {
			tab.queueExpanded.Set(false)
		}
	}
	tab.pendingInputs = next
	tab.pendingInputsChanged.Notify()
}

// getPendingInputSummary 返回服务端的文字预览，以及补充标记和图片计数。
func (d *Desktop) getPendingInputSummary(input session.PendingInput) (preview, detail, images string) {
	// 1. 有图片的纯图片输入仅显示计数；空预览的其他输入显示占位。
	preview = input.Preview
	if preview == "" && input.ImageCount == 0 {
		preview = d.t("message")
	}
	if input.IsSteer {
		detail = d.t("pending.steer")
	}
	if input.ImageCount > 0 {
		images = fmt.Sprintf(d.t("pending.images"), input.ImageCount)
	}
	return preview, detail, images
}

// pendingInputRow 按输入类型和运行状态提供取回、插话与撤回操作。
func (d *Desktop) pendingInputRow(tab *sessionTab, input session.PendingInput, steerTurnID, turnID defs.TurnID) {
	preview, detail, images := d.getPendingInputSummary(input)
	kit.ComposerQueueRow(preview, detail, images, func() []ui.Element {
		retrieve := kit.IconButtonWith(kit.IconPencil, d.t("retrieve"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("retrieve")})
		retrieve.OnClick(func() {
			d.queueAction(tab, "retrieve", input.ItemID, "")
		})
		buttons := []ui.Element{retrieve}
		if !input.IsSteer && steerTurnID != "" {
			steer := kit.IconButtonWith(kit.IconArrowUp, d.t("join.this.turn"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("join.this.turn")})
			steer.OnClick(func() {
				d.queueAction(tab, "steer", input.ItemID, steerTurnID)
			})
			buttons = append(buttons, steer)
		}
		var items []kit.MenuItem
		if !input.IsSteer && turnID != "" {
			items = append(items, kit.MenuItem{Title: d.t("prioritize"), Secondary: true, OnSelect: func() { d.queueAction(tab, "prioritize", input.ItemID, turnID) }}, kit.MenuItem{Separator: true})
		}
		items = append(items, kit.MenuItem{Title: d.t("withdraw"), Secondary: true, OnSelect: func() {
			d.confirm = confirmation{Kind: "withdraw", Conversation: tab.workspace.record, ItemID: input.ItemID, Name: input.Preview}
			d.confirmOpen = true
			d.dialogsChanged.Notify()
		}})
		menu := kit.IconButtonWith(kit.IconEllipsis, d.t("pending.actions"), kit.IconButtonOpt{Size: kit.IconButtonRow, Tooltip: d.t("pending.actions")})
		d.handleMenuClosed(tab, kit.MenuButton(menu, items))
		return append(buttons, menu)
	})
}

// resendTurn 把该 Turn 的用户输入原样重新提交到当前对话。
func (d *Desktop) resendTurn(tab *sessionTab, turnID defs.TurnID) {
	// 1. 取该 Turn 的用户消息内容；找不到时没有可重发的输入。
	content := getLoadedTurnInput(tab.items, turnID, tab.turns[turnID].ItemsRange.FirstOrdinal, tab.itemCursor != 0)
	if len(content) == 0 || d.client == nil {
		return
	}
	// 2. 失败只提示，不改动草稿。
	content = slices.Clone(content)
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
	markdown := d.buildMarkdownExport(tab, title, d.t("you"), d.t("assistant"))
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
	// 1. 桌面端操作队列后继续编辑原草稿。
	if !d.isTouchPlatform() {
		tab.composer.composerHandle.Focus()
	}
	key := draftKey{cmp.Or(d.serverID, d.profileID), tab.workspace.record.ID}
	draft := tab.composer.getDraft()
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
			defer draft.draftChanged.Notify()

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
			defer draft.draftChanged.Notify()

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
			defer draft.draftChanged.Notify()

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
		attachment, err := newImageAttachment(payload, names[index])
		if err != nil {
			preparationError = errors.Join(preparationError, err)
			continue
		}
		attachments = append(attachments, attachment)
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
func (d *Desktop) acceptImageAttachments(draft *conversationDraft, attachments []imageAttachment, preparationError error) bool {
	// 1. 读取原草稿本次最新附件，容量只在写入处验证。
	total := draftImageBytes(draft.Content)
	for _, attachment := range attachments {
		total += attachment.Bytes
	}
	if total > attachmentLimit {
		d.showToast(kit.ToastOpt{Title: d.t("images.exceed.10.mib"), Kind: kit.ToastError})
		return false
	}
	// 2. 保留原图片顺序和提交生命周期，部分读取失败不丢其他内容。
	for _, attachment := range attachments {
		draft.Content = append(draft.Content, attachment.Content)
		draft.InputID = ""
		d.cacheImageAttachment(attachment)
	}
	if preparationError != nil {
		d.showToast(kit.ToastOpt{Title: d.t("image.read.failed"), Description: preparationError.Error(), Kind: kit.ToastError})
	}
	return len(attachments) > 0
}

// loadSkillCatalog 返回来源 key 下的技能目录；首次请求时发出 skill/list，同一来源之后直接复用结果。
func (d *Desktop) loadSkillCatalog(key skillCatalogKey) *skillCatalog {
	// 1. 已请求过的来源（含请求中）直接返回；没连上时不登记，连上后再请求。
	if catalog := d.skillCatalogs[key]; catalog != nil {
		return catalog
	}
	return d.refreshSkillCatalog(key, nil)
}

// refreshSkillCatalog 请求新目录，等待期间保留同一来源已经显示的管理列表。
func (d *Desktop) refreshSkillCatalog(key skillCatalogKey, previous []skill.SkillInfo) *skillCatalog {
	// 1. 保存这次请求和等待期间可见的行。
	catalog := &skillCatalog{Skills: previous, Loading: true}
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
			defer d.workspace.getRootSessionTab().optionsChanged.Notify()

			// 3. 仅接收仍登记在此键上的请求结果。
			if d.closed || d.skillCatalogs[key] != catalog {
				return
			}
			if err == nil {
				catalog.Skills = skills
			}
			catalog.Err, catalog.Loading = err, false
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

// newImageAttachment 用同一份编码数据构造发送内容和桌面预览。
func newImageAttachment(payload []byte, alt string) (imageAttachment, error) {
	// 1. 预览解码成功后保存原始字节。
	bitmap, err := ui.DecodeBitmap(payload)
	if err != nil {
		return imageAttachment{}, err
	}
	url := "data:" + http.DetectContentType(payload) + ";base64," + base64.StdEncoding.EncodeToString(payload)
	return imageAttachment{Content: &defs.Content{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: url, Alt: alt}}, Bitmap: bitmap, Bytes: len(payload)}, nil
}
