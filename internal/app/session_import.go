package app

import (
	"cmp"
	"errors"
	"fmt"
	kit "github.com/VaalaCat/mygo-kit"
	s "github.com/VaalaCat/mygo/style"
	"github.com/VaalaCat/mygo/ui"
	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/externalagent"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"slices"
	"strings"
	"time"
)

// sessionImportDialog 保存本次导入打开时的工作位置和列表、预览的请求归属。
type sessionImportDialog struct {
	location                             runtime.ExternalAgentLocation
	icon                                 string
	query, cursor, selected, title       string
	sessions                             []externalagent.ExternalSessionInfo
	preview                              externalagent.ExternalSessionPreview
	listing, resolving, importing        bool
	listRequest, previewRequest          uint64
	listError, previewError, submitError error
}

func (d *Desktop) openSessionImport(agent *runtime.AgentInfo) {
	dialog := &sessionImportDialog{location: runtime.ExternalAgentLocation{AgentName: agent.Name, ExecutorID: d.newExecutor, Cwd: d.newDirectory}, icon: agent.Icon}
	d.importDialog = dialog
	if dialog.location.Cwd == "" {
		d.listImportSessions(dialog, false)
		return
	}
	dialog.resolving = true
	client, location := d.client, dialog.location
	d.tasks.Go(func() {
		cwd, err := client.ResolveWorkspaceDirectory(d.ctx, &runtimeclient.ResolveWorkspaceDirectoryRequest{ExecutorID: location.ExecutorID, Directory: location.Cwd})
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if d.closed || d.importDialog != dialog {
				return
			}
			dialog.resolving = false
			if err != nil {
				d.showFailure(err)
				d.importDialog = nil
				return
			}
			dialog.location.Cwd = cwd
			d.listImportSessions(dialog, false)
		})
	})
}

func (d *Desktop) listImportSessions(dialog *sessionImportDialog, more bool) {
	req := runtime.ExternalSessionsRequest{ExternalAgentLocation: dialog.location, Query: dialog.query}
	if more {
		req.Cursor = dialog.cursor
	} else {
		dialog.selected, dialog.title, dialog.cursor = "", "", ""
		dialog.sessions = nil
		dialog.previewRequest++
	}
	dialog.listing = true
	dialog.listError = nil
	dialog.listRequest++
	sequence, client := dialog.listRequest, d.client
	d.tasks.Go(func() {
		result, err := client.ListExternalSessions(d.ctx, &req)
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if d.closed || d.importDialog != dialog || dialog.listRequest != sequence {
				return
			}
			dialog.listing = false
			dialog.listError = err
			if err != nil {
				dialog.selected, dialog.title = "", ""
				return
			}
			dialog.sessions = append(dialog.sessions, result.Sessions...)
			slices.SortStableFunc(dialog.sessions, func(a, b externalagent.ExternalSessionInfo) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
			dialog.cursor = result.NextCursor
		})
	})
}

func (d *Desktop) previewImportSession(dialog *sessionImportDialog, info externalagent.ExternalSessionInfo) {
	dialog.previewRequest++
	sequence, client := dialog.previewRequest, d.client
	dialog.preview = externalagent.ExternalSessionPreview{}
	dialog.previewError, dialog.submitError = nil, nil
	if dialog.selected == info.SessionID {
		dialog.selected, dialog.title = "", ""
		return
	}
	dialog.selected, dialog.title = info.SessionID, info.Title
	req := runtime.ExternalSessionRequest{ExternalAgentLocation: dialog.location, ExternalSessionID: info.SessionID}
	d.tasks.Go(func() {
		result, err := client.PreviewExternalSession(d.ctx, &req)
		d.window.Update(func() {
			defer d.dialogsChanged.Notify()
			if !d.closed && d.importDialog == dialog && sequence == dialog.previewRequest {
				dialog.preview, dialog.previewError = result, err
			}
		})
	})
}

func (d *Desktop) importSessionView() {
	open := ui.NewSignal(d.importDialog != nil)
	ui.Watch(func() bool { d.dialogsChanged.Get(); return d.importDialog != nil }, func(v, _ bool) { open.Set(v) })
	ui.Watch(open.Get, func(v, _ bool) {
		if !v {
			d.importDialog = nil
			d.dialogsChanged.Notify()
		}
	})
	t := kit.GetTheme()
	kit.DialogDynamic(open, func() kit.DialogOpt {
		dialog := d.importDialog
		opt := kit.DialogOpt{Body: kit.DialogBodyList, Title: fmt.Sprintf(d.t("import.agent.session"), dialog.location.AgentName), ConfirmLabel: d.t("import"), ConfirmDisabled: func() bool {
			d.dialogsChanged.Get()
			return dialog.importing || strings.TrimSpace(dialog.selected) == ""
		}}
		opt.HeaderExtra = func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(t.Space(2)), s.Align(s.Start)).Children(func() {
				ui.Icon(agentBrandIcon(dialog.icon)).Style(s.Width(kit.IconSizeLarge), s.Height(kit.IconSizeLarge), s.NoShrink(true))
				label := cmp.Or(dialog.location.Cwd, getDefaultDirectory(d.executors, dialog.location.ExecutorID))
				if defaultID, _ := d.getWorkLocationExecutor(); defaultID != dialog.location.ExecutorID {
					label += "@" + dialog.location.ExecutorID
				}
				kit.RowDescription(label).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0)).Selectable()
			})
		}
		opt.OnConfirm = func() {
			open.Set(true)
			defer d.dialogsChanged.Notify()

			dialog.importing = true
			req := runtime.ImportSessionRequest{ExternalSessionRequest: runtime.ExternalSessionRequest{ExternalAgentLocation: dialog.location, ExternalSessionID: strings.TrimSpace(dialog.selected)}, Title: dialog.title}
			client := d.client
			d.tasks.Go(func() {
				result, err := client.ImportSession(d.ctx, &req)
				d.window.Update(func() {
					defer d.dialogsChanged.Notify()
					if d.closed || client != d.client {
						return
					}
					if err == nil {
						d.refreshSidebarServer(d.serverConnection, getSidebarWorkLocation(result.Conversation))
					}
					if dialog != d.importDialog {
						return
					}
					dialog.submitError, dialog.importing = err, false
					if err == nil {
						d.importDialog = nil
						d.openSidebarConversation(d.serverConnection, result.Conversation)
					}
				})
			})
		}
		opt.FocusInput = true
		return opt
	}, func(confirm func()) {
		dialog := d.importDialog
		ui.Show(func() bool { d.dialogsChanged.Get(); return dialog.listError != nil }, func() {
			ui.Column().Style(s.Padding(0, t.Space(3))).Children(func() {
				kit.FieldMessage(kit.MessageError, externalErrorText(dialog.listError))
				id := ui.NewSignal(dialog.selected)
				input := kit.TextInputWith(id, kit.InputOpt{Placeholder: d.t("external.session.id")}).OnSubmit(confirm).OnChange(func() { dialog.selected = id.Peek(); d.dialogsChanged.Notify() }).Label(d.t("external.session.id"))
				if !d.isTouchPlatform() {
					input.AutoFocus()
				}
			})
		}, func() {
			query := ui.NewSignal(dialog.query)
			kit.SearchField(query, kit.SearchFieldOpt{Placeholder: d.t("search.sessions"), FocusOnOpen: !d.isTouchPlatform()}).OnSubmit(confirm).OnChange(func() { dialog.query = query.Peek(); d.listImportSessions(dialog, false); d.dialogsChanged.Notify() }).Disabled(func() bool { d.dialogsChanged.Get(); return dialog.resolving })
			ui.Column().Style(s.Gap(0)).Children(func() {
				ui.For(func() []externalagent.ExternalSessionInfo { d.dialogsChanged.Get(); return dialog.sessions }, func(info externalagent.ExternalSessionInfo) string { return info.SessionID }, func(info externalagent.ExternalSessionInfo) {
					type previewKey struct {
						selected             bool
						first, last, failure string
					}
					ui.DynamicOn(func() previewKey {
						d.dialogsChanged.Get()
						if info.SessionID != dialog.selected {
							return previewKey{}
						}
						return previewKey{true, dialog.preview.FirstUserMessage, dialog.preview.LastUserMessage, fmt.Sprint(dialog.previewError)}
					}, func(key previewKey) {
						selected := key.selected
						label := info.Title
						if label == "" {
							label = fmt.Sprintf("%s %s", d.t("untitled.session"), info.SessionID[:min(len(info.SessionID), 8)])
						}
						ui.Column().Key(info.SessionID).Style(s.Gap(0)).Children(func() {
							row := kit.ListRow(kit.ListRowOpt{Title: label, Description: info.Cwd, Selected: selected, Trailing: func() {
								if info.UpdatedAt != 0 {
									kit.RowDescription(time.UnixMilli(info.UpdatedAt).Local().Format("2006-01-02 15:04"))
								}
							}}).Key("title").Expanded(selected)
							kit.Tooltip(row, info.Cwd)
							row.OnClick(func() {
								d.previewImportSession(dialog, info)
								d.dialogsChanged.Notify()
							})
							if selected && (dialog.previewError != nil || dialog.preview.FirstUserMessage != "" || dialog.preview.LastUserMessage != "") {
								ui.Row().Key("preview").Style(kit.ComposerTransition(t)).Style(s.Padding(0, t.Space(3), t.Space(2), t.Space(3))).Children(func() {
									kit.ContentDivider(kit.DividerVertical)
									ui.Column().Style(s.Grow(1), s.MinWidth(0), s.PaddingStart(t.Space(2))).Children(func() {
										if dialog.previewError != nil {
											kit.FieldMessage(kit.MessageError, externalErrorText(dialog.previewError))
											return
										}
										first, last := dialog.preview.FirstUserMessage, dialog.preview.LastUserMessage
										if first != "" {
											t.TextRole(ui.Text(first), kit.TextCaption)
										}
										if last != "" && last != first {
											t.TextRole(ui.Text(last), kit.TextCaption)
										}
									})
								})
							}
						})
					})
				})
			})
			ui.Dynamic(func() {
				d.dialogsChanged.Get()
				if dialog.listing || dialog.resolving {
					kit.InlineHint(d.t("loading"), true)
				} else if dialog.cursor != "" {
					kit.Button(d.t("load.more")).OnClick(func() { d.listImportSessions(dialog, true); d.dialogsChanged.Notify() })
				}
			})
		})
		ui.Dynamic(func() {
			d.dialogsChanged.Get()
			if dialog.submitError != nil {
				d.errorMessageView(dialog.submitError)
			}
		})
	})
}

func externalErrorText(err error) string {
	var response *runtimeclient.ResponseError
	if errors.As(err, &response) {
		return response.Message
	}
	return err.Error()
}
