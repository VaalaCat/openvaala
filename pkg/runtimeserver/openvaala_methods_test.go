package runtimeserver_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/VaalaCat/llmkit"
	"github.com/VaalaCat/openvaala/internal/config"
	"github.com/VaalaCat/openvaala/pkg/agent"
	"github.com/VaalaCat/openvaala/pkg/conversation"
	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/VaalaCat/openvaala/pkg/hook"
	"github.com/VaalaCat/openvaala/pkg/mcpclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/runtimeserver"
	"github.com/VaalaCat/openvaala/pkg/sessiontoken"
	"github.com/VaalaCat/openvaala/pkg/skill"
	"github.com/VaalaCat/openvaala/pkg/storage"
	"github.com/VaalaCat/openvaala/pkg/telemetry/telemetrytest"
	"github.com/VaalaCat/openvaala/pkg/workspace"
	worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"
	"github.com/VaalaCat/openvaala/pkg/worldprotocol"
	"github.com/google/uuid"
)

// TestAttachmentUpload 检查上传路径、边界和删除对话时的清理。
func TestAttachmentUpload(t *testing.T) {
	h := startTestServer(t)
	remoteHome := t.TempDir()
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	executors, err := definitions.Executors.GetExecutors(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	definitions.Executors = executor.NewConfigExecutorProvider(append(executors, &attachmentSSHExecutor{
		definition: defs.ExecutorDefinition{ID: "remote", Kind: defs.ExecutorKindSSH, WorkspaceDirectory: h.defaultDirectory},
		home:       remoteHome,
	}))
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	operator := h.dial(t)
	operator.initialize(t)
	record := operator.createConversation(t)
	token := sessiontoken.Issue(testToken, record.ID, record.RootSessionID)
	conn, _, err := h.dialWith(t, "/api/v1/openvaala", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	scoped := newTestClient(t, conn)
	scoped.initialize(t)
	const name, mime = "report 1.pdf", "application/pdf"
	const maxBytes = 10 << 20
	var paths []string
	for _, test := range []struct {
		name, executorID, fileName, directory, wantError    string
		size                                                int
		scoped, otherConversation, invalidBase64, invalidID bool
		offset                                              int64
	}{
		{name: "local_at_limit", executorID: "local", fileName: name, directory: h.dataDirectory, size: maxBytes},
		{name: "same_name", executorID: "local", fileName: name, directory: h.dataDirectory, size: 2},
		{name: "ssh_home", executorID: "remote", fileName: name, directory: filepath.Join(remoteHome, ".cache", "openvaala"), size: 2, scoped: true},
		{name: "empty_file", executorID: "local", fileName: "empty", directory: h.dataDirectory},
		{name: "over_limit", executorID: "local", fileName: name, size: 1, offset: maxBytes, wantError: "attachment exceeds 10 MB"},
		{name: "invalid_base64", executorID: "local", fileName: name, invalidBase64: true, wantError: "illegal base64 data"},
		{name: "invalid_id", executorID: "local", fileName: name, invalidID: true, wantError: "invalid attachment upload_id"},
		{name: "missing_executor", fileName: name, wantError: "invalid executor settings: attachment upload requires executor_id"},
		{name: "empty_name", executorID: "local", wantError: "invalid attachment name"},
		{name: "dot", executorID: "local", fileName: ".", wantError: "invalid attachment name"},
		{name: "dot_dot", executorID: "local", fileName: "..", wantError: "invalid attachment name"},
		{name: "slash", executorID: "local", fileName: "dir/file", wantError: "invalid attachment name"},
		{name: "backslash", executorID: "local", fileName: `dir\file`, wantError: "invalid attachment name"},
		{name: "outside_conversation", executorID: "local", fileName: name, scoped: true, otherConversation: true, wantError: "permission denied"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := bytes.Repeat([]byte("x"), test.size)
			cid := record.ID
			if test.otherConversation {
				cid = defs.NewConversationID()
			}
			uploadID := uuid.NewString()
			if test.invalidID {
				uploadID = "../invalid"
			}
			params := map[string]any{"conversation_id": cid, "executor_id": test.executorID, "file_name": test.fileName, "mime_type": mime, "data": data, "upload_id": uploadID, "offset": test.offset, "final": true}
			if test.name == "missing_executor" {
				delete(params, "executor_id")
			}
			if test.invalidBase64 {
				params["data"] = "!!"
			}
			client := operator
			if test.scoped {
				client = scoped
			}
			if test.wantError != "" {
				response := client.call(t, "attachment/uploadChunk", params)
				if response.Error == nil || !strings.Contains(response.Error.Message, test.wantError) {
					t.Fatalf("attachment/uploadChunk = %+v, want %q", response.Error, test.wantError)
				}
				if test.name == "missing_executor" && response.Error.Code != runtimeprotocol.ErrorCodeInvalidParams {
					t.Fatalf("attachment/uploadChunk error code = %d, want %d", response.Error.Code, runtimeprotocol.ErrorCodeInvalidParams)
				}
				return
			}
			var result runtimeprotocol.UploadAttachmentChunkResult
			client.callResult(t, "attachment/uploadChunk", params, &result)
			ref := result.Attachment
			if ref == nil || result.ReceivedSize != int64(test.size) {
				t.Fatalf("upload result = %+v", result)
			}
			expectedRoot := filepath.Join(test.directory, "attachments", string(cid))
			relative, err := filepath.Rel(expectedRoot, ref.Path)
			if err != nil || !filepath.IsAbs(ref.Path) || filepath.Base(relative) != test.fileName ||
				filepath.Dir(relative) != uploadID || ref.Name != test.fileName || ref.MIME != mime || ref.Size != int64(test.size) {
				t.Fatalf("attachment = %+v, expected underneath %q", ref, expectedRoot)
			}
			written, err := os.ReadFile(ref.Path)
			if err != nil || !bytes.Equal(written, data) {
				t.Fatalf("attachment bytes = %d, %v", len(written), err)
			}
			if slices.Contains(paths, ref.Path) {
				t.Fatalf("upload reused %s", ref.Path)
			}
			paths = append(paths, ref.Path)
		})
	}
	for _, tc := range []struct {
		name, executorID, directory string
	}{
		{"local", "local", h.dataDirectory},
		{"ssh", "remote", filepath.Join(remoteHome, ".cache", "openvaala")},
	} {
		t.Run("resume_"+tc.name, func(t *testing.T) {
			params := runtimeprotocol.UploadAttachmentChunkParams{
				ConversationID: record.ID,
				ExecutorID:     tc.executorID,
				UploadID:       uuid.NewString(),
				FileName:       name,
				MimeType:       mime,
				Data:           []byte("abc"),
			}
			path := filepath.Join(tc.directory, "attachments", string(record.ID), params.UploadID, params.FileName)
			for _, chunk := range []struct {
				offset   int64
				data     string
				final    bool
				received int64
				complete bool
			}{
				{0, "abc", false, 3, false},
				{0, "xyz", true, 3, false},
				{4, "def", true, 3, false},
				{3, "def", true, 6, true},
				{3, "def", true, 6, true},
			} {
				params.Offset, params.Data, params.Final = chunk.offset, []byte(chunk.data), chunk.final
				var result runtimeprotocol.UploadAttachmentChunkResult
				operator.callResult(t, "attachment/uploadChunk", &params, &result)
				if result.ReceivedSize != chunk.received || (result.Attachment != nil) != chunk.complete {
					t.Fatalf("offset %d: %+v", params.Offset, result)
				}
				if !chunk.complete {
					if b, err := os.ReadFile(path + ".partial"); string(b) != "abc" || err != nil {
						t.Fatalf("partial file: %q, %v", b, err)
					}
					continue
				}
				if b, err := os.ReadFile(path); result.Attachment.Path != path || string(b) != "abcdef" || err != nil {
					t.Fatalf("final file: %+v, %q, %v", result.Attachment, b, err)
				}
				if _, err := os.Stat(path + ".partial"); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("partial file still exists: %v", err)
				}
			}
		})
	}
	t.Run("concurrent_chunks_at_same_offset", func(t *testing.T) {
		for _, executorID := range []string{"local", "remote"} {
			t.Run(executorID, func(t *testing.T) {
				// 两个调用使用不同长度，依据最终内容确认两者只写入一份。
				for range 12 {
					params := runtime.UploadAttachmentChunkRequest{ConversationID: record.ID, ExecutorID: executorID, UploadID: uuid.NewString(), FileName: name, MimeType: mime}
					chunks := [][]byte{bytes.Repeat([]byte{'a'}, 512<<10), bytes.Repeat([]byte{'b'}, 128<<10)}
					var results [2]*runtime.UploadAttachmentChunkResult
					var errs [2]error
					start := make(chan struct{})
					var uploads sync.WaitGroup
					for i, data := range chunks {
						uploads.Go(func() {
							request := params
							request.Data = data
							<-start
							results[i], errs[i] = h.runtime.UploadAttachmentChunk(t.Context(), &request)
						})
					}
					close(start)
					uploads.Wait()
					if err := errors.Join(errs[:]...); err != nil {
						t.Fatal(err)
					}
					if results[0].ReceivedSize != results[1].ReceivedSize {
						t.Fatalf("concurrent writes reported different lengths: %d and %d", results[0].ReceivedSize, results[1].ReceivedSize)
					}
					params.Offset, params.Final = results[0].ReceivedSize, true
					finished, err := h.runtime.UploadAttachmentChunk(t.Context(), &params)
					if err != nil || finished.Attachment == nil {
						t.Fatalf("finalize: %+v, %v", finished, err)
					}
					data, err := os.ReadFile(finished.Attachment.Path)
					if err != nil || !bytes.Equal(data, chunks[0]) && !bytes.Equal(data, chunks[1]) {
						t.Fatalf("final file size %d: %v", len(data), err)
					}
				}
			})
		}
	})
	completeFirstRound(t, h, operator, record)
	operator.callResult(t, "conversation/delete", map[string]any{"conversation_id": record.ID}, nil)
	for _, directory := range []string{h.dataDirectory, filepath.Join(remoteHome, ".cache", "openvaala")} {
		target := filepath.Join(directory, "attachments", string(record.ID))
		for deadline := time.Now().Add(5 * time.Second); ; {
			_, err := os.Stat(target)
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			if err != nil || time.Now().After(deadline) {
				t.Fatalf("attachment directory %s was not removed: %v", target, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// attachmentSSHExecutor 提供使用独立主目录的 SSH Executor 测试替身。
type attachmentSSHExecutor struct {
	definition defs.ExecutorDefinition
	home       string
}

// GetDefinition 返回远端 Executor 的定义。
func (e *attachmentSSHExecutor) GetDefinition() *defs.ExecutorDefinition { return &e.definition }

// NewWorkspace 用本机文件操作模拟远端文件操作。
func (e *attachmentSSHExecutor) NewWorkspace(_ context.Context, request *executor.NewWorkspaceRequest) (workspace.Workspace, error) {
	work, err := workspace.NewLocalWorkspace(workspace.NewLocalWorkspaceOpt(request.RootDirectory))
	if err != nil {
		return nil, err
	}
	return &attachmentSSHWorkspace{AppendableWorkspace: work.(workspace.AppendableWorkspace), home: e.home}, nil
}

type attachmentSSHWorkspace struct {
	workspace.AppendableWorkspace
	home string
}

// GetHomeDirectory 返回测试指定的远端主目录。
func (w *attachmentSSHWorkspace) GetHomeDirectory(context.Context) (string, error) {
	return w.home, nil
}

// TestOpenVaalaMethods 检查对话与 Session 查询、输入、压缩和模型选择。
func TestOpenVaalaMethods(t *testing.T) {
	// 1. 列出对话与 Session 查询、输入、压缩和模型选择的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *serverHarness, client *testClient)
	}{
		{
			name: "create_read_list_and_title",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				created := client.createConversation(t)
				client.callResult(t, "conversation/setTitle", map[string]any{"conversation_id": created.ID, "title": "周报"}, nil)
				var read struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/read", map[string]any{"conversation_id": created.ID}, &read)
				if read.Conversation.Title != "周报" || read.Conversation.RootSessionID != created.RootSessionID {
					t.Fatalf("read = %+v", read.Conversation)
				}
				completeFirstRound(t, h, client, created)
				var list struct {
					Conversations []dao.ConversationListEntry `json:"conversations"`
				}
				client.callResult(t, "conversation/list", nil, &list)
				if len(list.Conversations) != 1 || list.Conversations[0].Conversation.ID != created.ID {
					t.Fatalf("list = %+v", list.Conversations)
				}
			},
		},
		{
			name: "create_ephemeral",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				stored := client.createConversation(t)
				completeFirstRound(t, h, client, stored)
				var created struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/create", map[string]any{"agent_name": "assistant", "ephemeral": true}, &created)
				var list struct {
					Conversations []dao.ConversationListEntry `json:"conversations"`
				}
				client.callResult(t, "conversation/list", nil, &list)
				if len(list.Conversations) != 1 || list.Conversations[0].Conversation.ID != stored.ID {
					t.Fatalf("list = %+v, want only the stored conversation %s", list.Conversations, stored.ID)
				}
				var read struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/read", map[string]any{"conversation_id": created.Conversation.ID}, &read)
				if read.Conversation.ID != created.Conversation.ID || read.Conversation.RootSessionID != created.Conversation.RootSessionID {
					t.Fatalf("read = %+v, want the ephemeral conversation %+v", read.Conversation, created.Conversation)
				}
			},
		},
		{
			name: "list_by_activity_with_cursor",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				first, second := client.createConversation(t), client.createConversation(t)
				completeFirstRound(t, h, client, first)
				completeFirstRound(t, h, client, second)
				time.Sleep(2 * time.Millisecond) // 让改标题的写入时间严格晚于两次保存
				client.callResult(t, "conversation/setTitle", map[string]any{"conversation_id": first.ID, "title": "最近活跃"}, nil)
				order := map[string]any{"by": "updated_at", "direction": "desc"}
				var page struct {
					Conversations []dao.ConversationListEntry           `json:"conversations"`
					NextCursor    dao.RecordCursor[defs.ConversationID] `json:"next_cursor"`
				}
				client.callResult(t, "conversation/list", map[string]any{"order": order, "limit": 1}, &page)
				if len(page.Conversations) != 1 || page.Conversations[0].Conversation.ID != first.ID || page.Conversations[0].Conversation.UpdatedAt == 0 || page.NextCursor.ID != first.ID {
					t.Fatalf("first page = %+v", page)
				}
				var rest struct {
					Conversations []dao.ConversationListEntry `json:"conversations"`
					NextCursor    json.RawMessage             `json:"next_cursor"`
				}
				client.callResult(t, "conversation/list", map[string]any{"order": order, "cursor": page.NextCursor, "limit": 1}, &rest)
				if len(rest.Conversations) != 1 || rest.Conversations[0].Conversation.ID != second.ID || rest.NextCursor != nil {
					t.Fatalf("second page = %+v", rest)
				}
			},
		},
		{
			name: "empty_list_is_array",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				response := client.callResult(t, "conversation/list", nil, nil)
				if string(response.Result) != `{"conversations":[]}` {
					t.Fatalf("empty list result = %s", response.Result)
				}
			},
		},
		{
			name: "list_order_object",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				first, second := client.createConversation(t), client.createConversation(t)
				completeFirstRound(t, h, client, first)
				completeFirstRound(t, h, client, second)
				var list struct {
					Conversations []dao.ConversationListEntry `json:"conversations"`
				}
				client.callResult(t, "conversation/list", map[string]any{"order": map[string]any{"direction": "desc"}, "limit": 10}, &list)
				if len(list.Conversations) != 2 || list.Conversations[0].Conversation.ID != second.ID || list.Conversations[1].Conversation.ID != first.ID {
					t.Fatalf("descending list = %+v", list.Conversations)
				}
			},
		},
		{
			name: "invalid_order_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				created := client.createConversation(t)
				calls := []struct {
					method string
					params map[string]any
				}{
					{
						method: "conversation/list",
						params: map[string]any{"order": map[string]any{"by": "title"}},
					},
					{
						method: "conversation/list",
						params: map[string]any{"order": map[string]any{"direction": "ascending"}},
					},
					{
						method: "session/turns/list",
						params: map[string]any{"conversation_id": created.ID, "session_id": created.RootSessionID, "order": map[string]any{"by": "title"}},
					},
					{
						method: "session/items/list",
						params: map[string]any{"conversation_id": created.ID, "session_id": created.RootSessionID, "order": "ascending"},
					},
				}
				for _, call := range calls {
					if response := client.call(t, call.method, call.params); response.Error == nil || response.Error.Code != -32602 {
						t.Fatalf("%s %v response = %+v, want invalid params", call.method, call.params, response)
					}
				}
			},
		},
		{
			name: "submit_and_list_items",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				var submitted struct {
					ItemID defs.ItemID `json:"item_id"`
				}
				client.callResult(t, "conversation/submitInput", map[string]any{
					"conversation_id": conversation.ID,
					"content":         textContent("你好"),
				}, &submitted)
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"你好！"}}
				items := client.waitItems(t, conversation, conversation.RootSessionID, 2)
				if items[0].Ordinal != 1 || items[0].Item.ID != submitted.ItemID || items[1].Ordinal != 2 || items[1].Item.Kind != defs.ItemMessage {
					t.Fatalf("items = %+v", items)
				}
			},
		},
		{
			// 每条输入约 1 MiB：一页的 JSON 累计超过 4 MiB 就在那条 Item 之后截断，next_cursor 指向它，沿它翻完每条恰好出现一次。
			name: "items_page_truncated_by_bytes",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				var items []*defs.Item
				largeText := strings.Repeat("x", 1<<20)
				for range 5 {
					items = append(items,
						&defs.Item{ID: defs.NewItemID(), Kind: defs.ItemMessage, Message: &defs.Message{
							From:    &defs.Address{Kind: defs.IdentityUser},
							Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: largeText}}},
						}},
						&defs.Item{ID: defs.NewItemID(), Kind: defs.ItemMessage, Message: &defs.Message{
							From:    &defs.Address{Kind: defs.IdentityAgent, ID: string(conversation.RootSessionID)},
							Content: []*defs.Content{{Kind: defs.ContentText, Text: &defs.TextContent{Text: "收到"}}},
						}},
					)
				}
				if _, err := h.store.mutation.AppendItems(t.Context(), conversation.ID, conversation.RootSessionID, items...); err != nil {
					t.Fatal(err)
				}
				const totalItems = 10
				first, ordinals := client.listItemsPage(t, conversation, 0)
				if len(first.Items) == 0 || len(first.Items) >= totalItems {
					t.Fatalf("first page has %d items, want a truncated page of fewer than %d", len(first.Items), totalItems)
				}
				if beforeLast, whole := getRawBytes(first.Items[:len(first.Items)-1]), getRawBytes(first.Items); beforeLast > 4<<20 || whole <= 4<<20 {
					t.Fatalf("first page bytes before last item = %d, whole page = %d, want <= 4 MiB and > 4 MiB", beforeLast, whole)
				}
				if first.NextCursor != ordinals[len(ordinals)-1] {
					t.Fatalf("first page next_cursor = %d, want last ordinal %d", first.NextCursor, ordinals[len(ordinals)-1])
				}
				for cursor, pages := first.NextCursor, 0; cursor != 0; pages++ {
					if pages == totalItems {
						t.Fatalf("pages did not end after %d pages", pages)
					}
					page, pageOrdinals := client.listItemsPage(t, conversation, cursor)
					ordinals = append(ordinals, pageOrdinals...)
					cursor = page.NextCursor
				}
				if want := []storage.Ordinal{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}; !slices.Equal(ordinals, want) {
					t.Fatalf("ordinals across pages = %v, want %v", ordinals, want)
				}
			},
		},
		{
			// 单条 Item 自己就超过 4 MiB 时，它所在的页仍然返回这 1 条，下一页从它之后继续。
			name: "single_large_item_returned",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, strings.Repeat("x", 5<<20))
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"收到"}}
				client.collectNotifications(t, isMethod("turn/finished"))
				first, ordinals := client.listItemsPage(t, conversation, 0)
				if !slices.Equal(ordinals, []storage.Ordinal{1}) || first.NextCursor != 1 {
					t.Fatalf("first page ordinals = %v next_cursor = %d, want only ordinal 1 and next_cursor 1", ordinals, first.NextCursor)
				}
				rest, restOrdinals := client.listItemsPage(t, conversation, first.NextCursor)
				if !slices.Equal(restOrdinals, []storage.Ordinal{2}) || rest.NextCursor != 0 {
					t.Fatalf("second page ordinals = %v next_cursor = %d, want only ordinal 2 and no next_cursor", restOrdinals, rest.NextCursor)
				}
			},
		},
		{
			name: "submit_image_and_context",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "conversation/submitInput", map[string]any{
					"conversation_id": conversation.ID,
					"content": []map[string]any{
						{"kind": "text", "text": map[string]any{"text": "请看这张图"}},
						{"kind": "text", "text": map[string]any{"text": "附带的文件内容", "is_context": true}},
						{"kind": "image", "image": map[string]any{"data_url": "data:image/png;base64,iVBORw0KGgo="}},
					},
				}, nil)
				request := h.model.receive(t)
				body, err := json.Marshal(request.body["messages"])
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range []string{"请看这张图", "附带的文件内容", "data:image/png;base64,iVBORw0KGgo="} {
					if !strings.Contains(string(body), want) {
						t.Fatalf("model messages = %s, want %q", body, want)
					}
				}
				request.reply <- serverModelResponse{chunks: []string{"好"}}
			},
		},
		{
			// 外部提交的内容在 Session 接收前校验：无效内容返回普通错误（-32000），不保存输入、不开始 Turn。
			name: "submit_malformed_content_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				tests := []struct {
					name    string
					content any
				}{
					{
						name:    "null_entry",
						content: []any{nil},
					},
					{
						name:    "empty_list",
						content: []any{},
					},
					{
						name:    "missing_list",
						content: nil,
					},
					{
						name:    "text_without_payload",
						content: []any{map[string]any{"kind": "text"}},
					},
					{
						name:    "image_without_source",
						content: []any{map[string]any{"kind": "image", "image": map[string]any{}}},
					},
					{
						name:    "unknown_kind",
						content: []any{map[string]any{"kind": "audio"}},
					},
				}
				for _, tt := range tests {
					response := client.call(t, "conversation/submitInput", map[string]any{"conversation_id": conversation.ID, "content": tt.content})
					if response.Error == nil || response.Error.Code != -32000 {
						t.Fatalf("%s response = %+v, want error -32000", tt.name, response)
					}
				}
				h.model.requireNoRequest(t)
				var items struct {
					Items []loggedItemView `json:"items"`
				}
				client.callResult(t, "session/items/list", map[string]any{"conversation_id": conversation.ID, "session_id": conversation.RootSessionID, "limit": 100}, &items)
				if len(items.Items) != 0 {
					t.Fatalf("session log after rejected inputs = %+v, want empty", items.Items)
				}
			},
		},
		{
			name: "busy_error_code",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				submitText(t, client, conversation, "长任务")
				request := h.model.receive(t)
				requireErrorCode(t, client.call(t, "conversation/submitInput", map[string]any{
					"conversation_id": conversation.ID,
					"mode":            "idle_only",
					"content":         textContent("再来一个"),
				}), -32001, "session is busy")
				request.reply <- serverModelResponse{chunks: []string{"好"}}
			},
		},
		{
			name: "not_found_error_code",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "conversation/open", map[string]any{"conversation_id": defs.NewConversationID()}), -32002, "conversation not found")
			},
		},
		{
			name: "duplicate_input_id_runs_once",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				params := map[string]any{
					"conversation_id": conversation.ID,
					"input_id":        "retry-1",
					"content":         textContent("只执行一次"),
				}
				var first, second struct {
					ItemID defs.ItemID `json:"item_id"`
				}
				client.callResult(t, "conversation/submitInput", params, &first)
				client.callResult(t, "conversation/submitInput", params, &second)
				if first.ItemID == "" || first.ItemID != second.ItemID {
					t.Fatalf("retry item_id = %s, want %s", second.ItemID, first.ItemID)
				}
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				client.waitItems(t, conversation, conversation.RootSessionID, 2)
				h.model.requireNoRequest(t)
			},
		},
		{
			name: "interrupt_active_turn",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "conversation/submitInput", map[string]any{
					"conversation_id": conversation.ID,
					"content":         textContent("长任务"),
				}, nil)
				h.model.receive(t).reply <- serverModelResponse{
					chunks:  []string{"处理中"},
					release: make(chan struct{}),
				}
				var interrupted struct {
					TurnID defs.TurnID `json:"turn_id"`
				}
				client.callResult(t, "conversation/interruptTurn", map[string]any{"conversation_id": conversation.ID}, &interrupted)
				if interrupted.TurnID == "" {
					t.Fatal("interruptTurn turn_id is empty for an active Turn")
				}
			},
		},
		{
			// 三轮之后按创建时间倒序、每页 2 条翻完：第二页没有 next_cursor，cursor 原样回传即可继续。
			name: "list_turns_pages_in_descending_order",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				var turnIDs []defs.TurnID
				for _, text := range []string{"一", "二", "三"} {
					submitText(t, client, conversation, text)
					h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
					notifications := client.collectNotifications(t, isMethod("turn/finished"))
					turnIDs = append(turnIDs, decodeNotification(t, notifications[len(notifications)-1]).TurnID)
				}
				params := map[string]any{"conversation_id": conversation.ID, "session_id": conversation.RootSessionID, "order": map[string]any{"direction": "desc"}, "limit": 2}
				var first turnsPageView
				client.callResult(t, "session/turns/list", params, &first)
				if got := getTurnIDs(first.Turns); !slices.Equal(got, []defs.TurnID{turnIDs[2], turnIDs[1]}) || first.NextCursor.ID != turnIDs[1] {
					t.Fatalf("first page turns = %v next_cursor = %+v, want %v then cursor %s", got, first.NextCursor, []defs.TurnID{turnIDs[2], turnIDs[1]}, turnIDs[1])
				}
				for _, turn := range first.Turns {
					if turn.SessionID != conversation.RootSessionID || turn.Status != defs.TurnStatusCompleted {
						t.Fatalf("turn = %+v, want a completed Turn of the root Session", turn)
					}
				}
				params["cursor"] = first.NextCursor
				var rest struct {
					Turns      []defs.Turn     `json:"turns"`
					NextCursor json.RawMessage `json:"next_cursor"`
				}
				client.callResult(t, "session/turns/list", params, &rest)
				if got := getTurnIDs(rest.Turns); !slices.Equal(got, []defs.TurnID{turnIDs[0]}) || rest.NextCursor != nil {
					t.Fatalf("second page turns = %v next_cursor = %s, want %v and no next_cursor", got, rest.NextCursor, []defs.TurnID{turnIDs[0]})
				}
			},
		},
		{
			name: "list_turns_empty_is_array",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				response := client.callResult(t, "session/turns/list", map[string]any{"conversation_id": conversation.ID, "session_id": conversation.RootSessionID}, nil)
				if string(response.Result) != `{"turns":[]}` {
					t.Fatalf("empty turns result = %s", response.Result)
				}
			},
		},
		{
			// 按 turn_ids 的顺序返回找到的 Turn，不存在的跳过；一条都没找到时 turns 是空数组。
			name: "get_turns_in_request_order_skipping_missing",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				var turnIDs []defs.TurnID
				for _, text := range []string{"一", "二", "三"} {
					submitText(t, client, conversation, text)
					h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
					notifications := client.collectNotifications(t, isMethod("turn/finished"))
					turnIDs = append(turnIDs, decodeNotification(t, notifications[len(notifications)-1]).TurnID)
				}
				params := map[string]any{"conversation_id": conversation.ID, "session_id": conversation.RootSessionID, "turn_ids": []defs.TurnID{turnIDs[2], "missing", turnIDs[0]}}
				var found turnsPageView
				client.callResult(t, "session/turns/get", params, &found)
				if got := getTurnIDs(found.Turns); !slices.Equal(got, []defs.TurnID{turnIDs[2], turnIDs[0]}) {
					t.Fatalf("session/turns/get turns = %v, want %v", got, []defs.TurnID{turnIDs[2], turnIDs[0]})
				}
				for _, turn := range found.Turns {
					if turn.SessionID != conversation.RootSessionID || turn.Status != defs.TurnStatusCompleted {
						t.Fatalf("turn = %+v, want a completed Turn of the root Session", turn)
					}
				}
				params["turn_ids"] = []defs.TurnID{"missing"}
				response := client.callResult(t, "session/turns/get", params, nil)
				if string(response.Result) != `{"turns":[]}` {
					t.Fatalf("session/turns/get of a missing Turn = %s, want an empty array", response.Result)
				}
			},
		},
		{
			// 缺 conversation_id 或 session_id 时，session/turns/list 和 session/turns/get 都回 -32000 和同样的缺失说明。
			name: "turns_require_conversation_id_and_session_id",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				tests := []struct {
					method      string
					params      map[string]any
					wantMessage string
				}{
					{
						method:      "session/turns/list",
						params:      map[string]any{"session_id": conversation.RootSessionID},
						wantMessage: "list Turns requires a conversation ID",
					},
					{
						method:      "session/turns/list",
						params:      map[string]any{"conversation_id": conversation.ID},
						wantMessage: "list Turns requires a session ID",
					},
					{
						method:      "session/turns/get",
						params:      map[string]any{"session_id": conversation.RootSessionID, "turn_ids": []defs.TurnID{"t1"}},
						wantMessage: "get Turns requires a conversation ID",
					},
					{
						method:      "session/turns/get",
						params:      map[string]any{"conversation_id": conversation.ID, "turn_ids": []defs.TurnID{"t1"}},
						wantMessage: "get Turns requires a session ID",
					},
				}
				for _, tt := range tests {
					requireErrorCode(t, client.call(t, tt.method, tt.params), -32000, tt.wantMessage)
				}
			},
		},
		{
			// 空闲的对话手动压缩：立即返回压缩 Turn 的 turn_id，摘要由同一个模型生成，随后 Session 订阅收到这个 Turn 的 turn/finished。
			name: "compact_idle_conversation",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "第一轮")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				client.collectNotifications(t, isMethod("turn/finished"))

				turnID := compactWhenIdle(t, client, conversation)
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"摘要内容"}}
				notifications := client.collectNotifications(t, isMethod("turn/finished"))
				if finished := decodeNotification(t, notifications[len(notifications)-1]); finished.TurnID != turnID || finished.Status != defs.TurnStatusCompleted {
					t.Fatalf("turn/finished = %+v, want completed Turn %s", finished, turnID)
				}
				items := client.waitItems(t, conversation, conversation.RootSessionID, 3)
				if summary := items[2].Item; summary.Kind != defs.ItemContextSummary || summary.ContextSummary.Text != "摘要内容" || summary.TurnID != turnID {
					t.Fatalf("last item = %+v, want the context summary of Turn %s", summary, turnID)
				}
			},
		},
		{
			name: "compact_busy_error_code",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				submitText(t, client, conversation, "长任务")
				request := h.model.receive(t)
				requireErrorCode(t, client.call(t, "conversation/compact", map[string]any{"conversation_id": conversation.ID}), -32001, "session is busy")
				request.reply <- serverModelResponse{chunks: []string{"好"}}
			},
		},
		{
			name: "list_sessions",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				var result struct {
					Sessions []defs.Session `json:"sessions"`
				}
				client.callResult(t, "session/list", map[string]any{"conversation_id": conversation.ID}, &result)
				if len(result.Sessions) != 1 || result.Sessions[0].ID != conversation.RootSessionID {
					t.Fatalf("sessions = %+v", result.Sessions)
				}
			},
		},
		{
			// 只凭 SessionID 找到 Session 和它所属的对话；Session 写过 Item 之后才找得到。
			name: "get_session_by_id",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				completeFirstRound(t, h, client, conversation)
				var result struct {
					Session defs.Session `json:"session"`
				}
				client.callResult(t, "session/get", map[string]any{"session_id": conversation.RootSessionID}, &result)
				if result.Session.ID != conversation.RootSessionID || result.Session.ConversationID != conversation.ID {
					t.Fatalf("session/get = %+v, want the root Session of %s", result.Session, conversation.ID)
				}
			},
		},
		{
			name: "get_session_by_id_not_found_error_code",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "session/get", map[string]any{"session_id": defs.NewSessionID()}), -32003, "session not found")
			},
		},
		{
			// 刚加载的对话还没有测量：来源 unknown，items 是空数组而不是 null，没有 last_request。
			name: "session_context_usage_before_measurement",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				response := client.callResult(t, "session/contextUsage", sessionTarget(conversation, conversation.RootSessionID), nil)
				var usage map[string]json.RawMessage
				if err := json.Unmarshal(response.Result, &usage); err != nil {
					t.Fatal(err)
				}
				if !hasKeys(usage, "window", "threshold_tokens", "next_request", "system_tokens", "tool_tokens", "items") || hasKeys(usage, "last_request") {
					t.Fatalf("contextUsage result = %s", response.Result)
				}
				var nextRequest struct {
					Source string `json:"source"`
				}
				if err := json.Unmarshal(usage["next_request"], &nextRequest); err != nil || nextRequest.Source != "unknown" || string(usage["items"]) != "[]" {
					t.Fatalf("next_request = %s, items = %s", usage["next_request"], usage["items"])
				}
				h.model.requireNoRequest(t)
			},
		},
		{
			name: "session_context_usage_after_turn",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "conversation/subscribe", map[string]any{"conversation_id": conversation.ID}, nil)
				submitText(t, client, conversation, "你好")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				client.collectNotifications(t, func(message clientMessage) bool {
					info := decodeNotification(t, message).Info
					return info["state"] == "idle" && info["last_turn_status"] == "completed"
				})
				var usage struct {
					NextRequest struct {
						Source string `json:"source"`
					} `json:"next_request"`
					SystemTokens int `json:"system_tokens"`
					Items        []struct {
						Category string `json:"category"`
					} `json:"items"`
				}
				client.callResult(t, "session/contextUsage", sessionTarget(conversation, conversation.RootSessionID), &usage)
				if usage.NextRequest.Source != "estimated" || usage.SystemTokens <= 0 || len(usage.Items) < 2 || usage.Items[0].Category != "user_input" {
					t.Fatalf("contextUsage = %+v", usage)
				}
			},
		},
		{
			name: "session_details",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				client.callResult(t, "conversation/setTitle", map[string]any{"conversation_id": conversation.ID, "title": "周报"}, nil)
				response := client.callResult(t, "session/details", sessionTarget(conversation, conversation.RootSessionID), nil)
				var details map[string]json.RawMessage
				if err := json.Unmarshal(response.Result, &details); err != nil {
					t.Fatal(err)
				}
				if !hasKeys(details, "conversation_id", "title", "session", "model", "compact_model", "executors", "skills", "tools") {
					t.Fatalf("details result = %s", response.Result)
				}
				var view struct {
					Title string `json:"title"`
					Model struct {
						Ref defs.ModelRef `json:"ref"`
					} `json:"model"`
					Executors []struct {
						ID                 string `json:"id"`
						Description        string `json:"description"`
						WorkspaceDirectory string `json:"workspace_directory"`
					} `json:"executors"`
					Tools []defs.ToolDefinition `json:"tools"`
				}
				if err := json.Unmarshal(response.Result, &view); err != nil {
					t.Fatal(err)
				}
				if view.Title != "周报" || view.Model.Ref != (defs.ModelRef{
					ProviderID: "test",
					ModelID:    "test",
				}) || len(view.Executors) != 2 || view.Executors[0].ID != "local" ||
					view.Executors[0].Description != "本机" || view.Executors[0].WorkspaceDirectory != h.defaultDirectory ||
					string(details["skills"]) != `["`+filepath.Base(h.defaultDirectory)+`"]` {
					t.Fatalf("details = %s", response.Result)
				}
				for _, name := range []string{"read_file", "spawn_agent"} {
					index := slices.IndexFunc(view.Tools, func(tool defs.ToolDefinition) bool { return tool.Name == name })
					if index < 0 {
						t.Fatalf("details tools missing %q", name)
					}
					tool := view.Tools[index]
					var schema map[string]json.RawMessage
					if strings.TrimSpace(tool.Description) == "" || json.Unmarshal(tool.InputSchema, &schema) != nil || len(schema) == 0 {
						t.Fatalf("details tool %q: description = %q, input_schema = %s", name, tool.Description, tool.InputSchema)
					}
				}
				// 默认测试模型没有推理强度，model 和 compact_model 都应输出 [] 而不是 null。
				if strings.Count(string(response.Result), `"reasoning_efforts":[]`) != 2 {
					t.Fatalf("details reasoning_efforts = %s", response.Result)
				}
				h.model.requireNoRequest(t)
			},
		},
		{
			name: "session_details_removed_model_has_no_model",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				record := defs.Conversation{
					ID:            defs.NewConversationID(),
					RootSessionID: defs.NewSessionID(),
				}
				root := defs.Session{
					ID:             record.RootSessionID,
					ConversationID: record.ID,
					AgentName:      "assistant",
					Model: defs.ModelSelection{Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "gone",
					}},
				}
				if err := h.store.mutation.SetSession(t.Context(), root); err != nil {
					t.Fatal(err)
				}
				if err := h.store.mutation.SetConversation(t.Context(), record); err != nil {
					t.Fatal(err)
				}
				client.callResult(t, "conversation/open", map[string]any{"conversation_id": record.ID}, nil)
				response := client.callResult(t, "session/details", sessionTarget(record, record.RootSessionID), nil)
				var details map[string]json.RawMessage
				if err := json.Unmarshal(response.Result, &details); err != nil {
					t.Fatal(err)
				}
				if string(details["model"]) != "null" || string(details["compact_model"]) != "null" {
					t.Fatalf("details result = %s, want null model and compact_model", response.Result)
				}
				h.model.requireNoRequest(t)
			},
		},
		{
			name: "session_pulls_reject_unknown_session",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				for _, method := range []string{"session/contextUsage", "session/details"} {
					requireErrorCode(t, client.call(t, method, sessionTarget(conversation, defs.NewSessionID())), -32000, "")
				}
			},
		},
		{
			name: "agent_list_hides_instructions",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				response := client.callResult(t, "agent/list", nil, nil)
				const want = `{"agents":[{"name":"assistant","type":"native","description":"主 Agent","default_model":{"provider_id":"test","model_id":"test"}}]}`
				if string(response.Result) != want {
					t.Fatalf("agent/list = %s, want %s", response.Result, want)
				}
			},
		},
		{
			name: "model_list_hides_connection",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				response := client.callResult(t, "model/list", map[string]any{"agent_name": "assistant"}, nil)
				raw := string(response.Result)
				for _, secret := range []string{h.model.server.URL, "api_key", "base_url", "protocol", "model-b"} {
					if strings.Contains(raw, secret) {
						t.Fatalf("model/list exposes %q: %s", secret, raw)
					}
				}
				if !strings.Contains(raw, `"agent_default_model":{"provider_id":"test","model_id":"test"}`) || !strings.Contains(raw, `"reasoning_efforts":[]`) {
					t.Fatalf("model/list = %s", raw)
				}
				withoutAgent := client.callResult(t, "model/list", nil, nil)
				if strings.Contains(string(withoutAgent.Result), "agent_default_model") {
					t.Fatalf("model/list without agent = %s", withoutAgent.Result)
				}
				requireErrorCode(t, client.call(t, "model/list", map[string]any{"agent_name": "missing"}), -32000, "not configured")
			},
		},
		{
			name: "set_model_and_create_with_model",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				target := map[string]any{"conversation_id": conversation.ID, "session_id": conversation.RootSessionID}
				var result struct {
					Session defs.Session `json:"session"`
				}
				target["model"] = map[string]any{"ref": map[string]any{"provider_id": "test", "model_id": "b"}}
				client.callResult(t, "session/setModel", target, &result)
				if result.Session.Model != (defs.ModelSelection{
					Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "b",
					},
					ReasoningEffort: "low",
				}) {
					t.Fatalf("setModel = %+v", result.Session.Model)
				}
				target["model"] = map[string]any{"ref": map[string]any{"provider_id": "test", "model_id": "b"}, "reasoning_effort": "max"}
				requireErrorCode(t, client.call(t, "session/setModel", target), -32000, "does not support reasoning effort")
				target["model"] = map[string]any{"ref": map[string]any{"provider_id": "test", "model_id": "gone"}}
				requireErrorCode(t, client.call(t, "session/setModel", target), -32000, "not configured")

				var created struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/create", map[string]any{"agent_name": "assistant",
					"model": map[string]any{"ref": map[string]any{"provider_id": "test", "model_id": "b"}, "reasoning_effort": "high"}}, &created)
				var sessions struct {
					Sessions []defs.Session `json:"sessions"`
				}
				client.callResult(t, "session/list", map[string]any{"conversation_id": created.Conversation.ID}, &sessions)
				if len(sessions.Sessions) != 1 || sessions.Sessions[0].Model != (defs.ModelSelection{
					Ref: defs.ModelRef{
						ProviderID: "test",
						ModelID:    "b",
					},
					ReasoningEffort: "high",
				}) {
					t.Fatalf("created root = %+v", sessions.Sessions)
				}
			},
		},
	}
	// 2. 初始化协议客户端，检查对话与 Session 方法的返回字段、输入去重、压缩结果和业务错误码。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client)
		})
	}
}

// TestOpenVaalaInitialize 检查初始化返回的协议版本和 ServerID。
func TestOpenVaalaInitialize(t *testing.T) {
	// 1. 列出配置了和没配 ServerID 的测试场景。
	tests := []struct {
		name     string
		serverID string
	}{
		{
			name:     "returns_configured_server_id",
			serverID: "server-abc",
		},
		{name: "empty_server_id_when_not_configured"},
	}
	// 2. 配置各场景的 ServerID，检查初始化响应中的服务标识和协议版本。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.ServerID = tt.serverID })
			var result struct {
				ProtocolVersion string `json:"protocol_version"`
				ServerID        string `json:"server_id"`
			}
			h.dial(t).callResult(t, "initialize", map[string]any{"client_info": map[string]any{"name": "test"}, "protocol_version": "6"}, &result)
			if result.ServerID != tt.serverID || result.ProtocolVersion != "6" {
				t.Fatalf("initialize result = %+v, want server_id %q and protocol version 6", result, tt.serverID)
			}
		})
	}
}

// TestOpenVaalaConversationManagement 检查协议分叉、归档、删除及对应错误码。
func TestOpenVaalaConversationManagement(t *testing.T) {
	// 1. 列出协议分叉、归档、删除及对应错误码的测试场景。
	tests := []struct {
		name string
		// run 的 pipeline 是 serve 的内存遥测管道，用来查日志。
		run func(t *testing.T, h *serverHarness, client *testClient, pipeline *telemetrytest.Pipeline)
	}{
		{
			name: "fork_assembles_environment_and_opens",
			run: func(t *testing.T, h *serverHarness, client *testClient, _ *telemetrytest.Pipeline) {
				source := client.createConversation(t)
				completeFirstRound(t, h, client, source)
				settings := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: t.TempDir()}}
				var forked struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/fork", map[string]any{
					"conversation_id": source.ID, "executor_settings": settings, "environment": []string{"FORK_MARK=forked"},
				}, &forked)
				record := forked.Conversation
				if record.ID == source.ID || record.ForkedFromID != source.ID || record.MessageCount != 2 || !reflect.DeepEqual(record.ExecutorSettings, settings) {
					t.Fatalf("forked = %+v, want a new conversation forked from %s with 2 messages and %+v", record, source.ID, settings)
				}
				isOpen, err := h.runtime.IsConversationOpen(t.Context(), &runtime.GetConversationRequest{ConversationID: record.ID})
				if err != nil || !isOpen {
					t.Fatalf("forked conversation open = %v, %v, want open", isOpen, err)
				}
				client.callResult(t, "session/subscribe", sessionTarget(record, record.RootSessionID), nil)
				if result := runToolTurn(t, h, client, record, "bash", `{"command":"echo $FORK_MARK"}`); !strings.Contains(result, `"output":"forked\n"`) {
					t.Fatalf("bash result = %s, want the environment given to fork", result)
				}
			},
		},
		{
			// 来源记录里原本就有、已从配置删除的 Executor 分叉时可以原样带上；新加入的未知 ID 仍然拒绝。
			name: "fork_keeps_source_unknown_executor",
			run: func(t *testing.T, h *serverHarness, client *testClient, _ *telemetrytest.Pipeline) {
				settings := defs.ExecutorSettings{
					ExecutorIDs:          []string{defs.LocalExecutorID, "gone"},
					WorkspaceDirectories: map[string]string{defs.LocalExecutorID: h.defaultDirectory},
				}
				source := saveStoredConversation(t, h, settings)
				// 来源有一轮历史，走复制历史再打开的分叉；没有历史、按新建对话走的见下一个用例。
				client.callResult(t, "conversation/open", map[string]any{"conversation_id": source.ID}, nil)
				client.callResult(t, "session/subscribe", sessionTarget(source, source.RootSessionID), nil)
				completeFirstRound(t, h, client, source)
				var forked struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/fork", map[string]any{"conversation_id": source.ID, "executor_settings": settings}, &forked)
				if forked.Conversation.ID == "" || forked.Conversation.ID == source.ID || !reflect.DeepEqual(forked.Conversation.ExecutorSettings, settings) {
					t.Fatalf("forked = %+v, want a new conversation with %+v", forked.Conversation, settings)
				}
				added := defs.ExecutorSettings{ExecutorIDs: []string{defs.LocalExecutorID, "gone", "gpu"}}
				response := client.call(t, "conversation/fork", map[string]any{"conversation_id": source.ID, "executor_settings": added})
				if want := `invalid executor settings: unknown executor "gpu"`; response.Error == nil || response.Error.Code != -32602 || response.Error.Message != want {
					t.Fatalf("fork adding an unknown executor error = %+v, want -32602 %q", response.Error, want)
				}
				// 打开失败的分叉不留下复制出的对话：列表里只有来源和第一次分叉出的。
				if got := listConversationIDs(t, client, nil); len(got) != 2 {
					t.Fatalf("list after the rejected fork = %v, want the source and the first fork", got)
				}
			},
		},
		{
			// 截取点之前一轮都没有（回退到开头）时按新建对话打开：来源记录里原本就有、已从配置删除的 Executor 同样原样带上，只记 Warn。
			name: "fork_before_first_turn_keeps_source_unknown_executor",
			run: func(t *testing.T, h *serverHarness, client *testClient, pipeline *telemetrytest.Pipeline) {
				settings := defs.ExecutorSettings{
					ExecutorIDs:          []string{defs.LocalExecutorID, "gone"},
					WorkspaceDirectories: map[string]string{defs.LocalExecutorID: h.defaultDirectory},
				}
				source := saveStoredConversation(t, h, settings)
				var forked struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/fork", map[string]any{"conversation_id": source.ID, "executor_settings": settings}, &forked)
				if forked.Conversation.ID == "" || forked.Conversation.ID == source.ID || forked.Conversation.ForkedFromID != source.ID ||
					!reflect.DeepEqual(forked.Conversation.ExecutorSettings, settings) {
					t.Fatalf("forked = %+v, want a new conversation created with %+v", forked.Conversation, settings)
				}
				records := pipeline.WaitLogRecords(t, "executor in conversation record not found", 1)
				if records[0]["level"] != "WARN" || records[0]["openvaala.executor.id"] != "gone" {
					t.Fatalf("warn records = %v, want one for gone", records)
				}
			},
		},
		{
			name: "fork_boundary_errors",
			run: func(t *testing.T, h *serverHarness, client *testClient, _ *telemetrytest.Pipeline) {
				source := client.createConversation(t)
				completeFirstRound(t, h, client, source)
				submitText(t, client, source, "长任务")
				request := h.model.receive(t)
				var turns turnsPageView
				client.callResult(t, "session/turns/list", map[string]any{"conversation_id": source.ID, "session_id": source.RootSessionID}, &turns)
				if len(turns.Turns) != 2 || turns.Turns[1].Status != defs.TurnStatusRunning {
					t.Fatalf("turns = %+v, want a finished turn and a running one", turns.Turns)
				}
				finished, running := turns.Turns[0].ID, turns.Turns[1].ID
				for _, tt := range []struct {
					name   string
					params map[string]any
					want   error
				}{
					{
						name:   "turn_not_found",
						params: map[string]any{"before_turn_id": "missing-turn"},
						want:   conversation.ErrForkTurnNotFound,
					},
					{
						name:   "boundary_conflict",
						params: map[string]any{"before_turn_id": running, "last_turn_id": finished},
						want:   conversation.ErrForkBoundaryConflict,
					},
				} {
					tt.params["conversation_id"], tt.params["executor_settings"] = source.ID, defs.ExecutorSettings{}
					response := client.call(t, "conversation/fork", tt.params)
					if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != tt.want.Error() {
						t.Fatalf("%s error = %+v, want -32602 %q", tt.name, response.Error, tt.want.Error())
					}
				}
				request.reply <- serverModelResponse{chunks: []string{"好"}}
			},
		},
		{
			name: "archive_and_list",
			run: func(t *testing.T, h *serverHarness, client *testClient, _ *telemetrytest.Pipeline) {
				archived, kept := client.createConversation(t), client.createConversation(t)
				completeFirstRound(t, h, client, archived)
				completeFirstRound(t, h, client, kept)
				var result struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/setArchived", map[string]any{"conversation_id": archived.ID, "archived": true}, &result)
				if result.Conversation.ID != archived.ID || result.Conversation.ArchivedAt == 0 {
					t.Fatalf("archived = %+v, want a non-zero archived_at", result.Conversation)
				}
				if got := listConversationIDs(t, client, nil); !slices.Equal(got, []defs.ConversationID{kept.ID}) {
					t.Fatalf("list = %v, want only %s", got, kept.ID)
				}
				if got := listConversationIDs(t, client, map[string]any{"archived": true}); !slices.Equal(got, []defs.ConversationID{archived.ID}) {
					t.Fatalf("archived list = %v, want only %s", got, archived.ID)
				}
				var unarchived struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/setArchived", map[string]any{"conversation_id": archived.ID, "archived": false}, &unarchived)
				if unarchived.Conversation.ID != archived.ID || unarchived.Conversation.ArchivedAt != 0 {
					t.Fatalf("unarchived = %+v, want archived_at 0", unarchived.Conversation)
				}
				if got := listConversationIDs(t, client, nil); !slices.Equal(got, []defs.ConversationID{archived.ID, kept.ID}) {
					t.Fatalf("list after unarchive = %v, want %s and %s", got, archived.ID, kept.ID)
				}
			},
		},
		{
			name: "delete",
			run: func(t *testing.T, h *serverHarness, client *testClient, _ *telemetrytest.Pipeline) {
				created := client.createConversation(t)
				completeFirstRound(t, h, client, created)
				submitText(t, client, created, "长任务")
				request := h.model.receive(t)
				target := map[string]any{"conversation_id": created.ID}
				requireErrorCode(t, client.call(t, "conversation/delete", target), -32001, "session is busy")
				request.reply <- serverModelResponse{chunks: []string{"好"}}
				// 上一轮的结束先于 Session 清掉活动 Turn 可见，遇到 -32001 时重试到空闲。
				deadline := time.Now().Add(5 * time.Second)
				for {
					response := client.call(t, "conversation/delete", target)
					if response.Error == nil {
						if string(response.Result) != "{}" {
							t.Fatalf("conversation/delete result = %s, want {}", response.Result)
						}
						break
					}
					if response.Error.Code != -32001 || time.Now().After(deadline) {
						t.Fatalf("conversation/delete error = %+v", response.Error)
					}
					time.Sleep(10 * time.Millisecond)
				}
				requireErrorCode(t, client.call(t, "conversation/open", target), -32002, "conversation not found")
				if got := listConversationIDs(t, client, nil); len(got) != 0 {
					t.Fatalf("list after delete = %v, want empty", got)
				}
			},
		},
	}
	// 2. 通过协议分叉、归档和删除对话，检查环境、列表分组、错误码及删除后的查询结果。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pipeline := telemetrytest.NewPipeline(t)
			h := startTestServerWithTelemetry(t, pipeline.Telemetry)
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client, pipeline)
		})
	}
}

// listConversationIDs 按创建顺序返回一页对话 ID。
func listConversationIDs(t *testing.T, client *testClient, params map[string]any) []defs.ConversationID {
	t.Helper()
	// 1. 调用 conversation/list 并解析列表。
	var list struct {
		Conversations []dao.ConversationListEntry `json:"conversations"`
	}
	client.callResult(t, "conversation/list", params, &list)
	// 2. 按结果顺序提取对话 ID。
	ids := make([]defs.ConversationID, len(list.Conversations))
	for index, record := range list.Conversations {
		ids[index] = record.Conversation.ID
	}
	return ids
}

// TestOpenVaalaExecutorSettings 检查 Executor 设置、环境变量和改设置后换目录。
func TestOpenVaalaExecutorSettings(t *testing.T) {
	// 1. 列出 Executor 设置、环境变量和改设置后换目录的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *serverHarness, client *testClient)
	}{
		{
			name: "create_with_local_directory",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				directory := newMarkerDirectory(t, "A_MARKER")
				settings := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: directory}}
				conversation := createConversationWith(t, client, map[string]any{"executor_settings": settings})
				if !reflect.DeepEqual(conversation.ExecutorSettings, settings) {
					t.Fatalf("executor_settings = %+v, want %+v", conversation.ExecutorSettings, settings)
				}
				if result := runToolTurn(t, h, client, conversation, "read_file", `{"path":"marker.txt"}`); !strings.Contains(result, "A_MARKER") {
					t.Fatalf("read_file result = %s, want the file in the requested directory", result)
				}
			},
		},
		{
			name: "create_without_settings_uses_serve_directory",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := client.createConversation(t)
				want := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: h.defaultDirectory}}
				if !reflect.DeepEqual(conversation.ExecutorSettings, want) {
					t.Fatalf("executor_settings = %+v, want %+v", conversation.ExecutorSettings, want)
				}
			},
		},
		{
			name: "create_rejects_invalid_settings",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				for _, tt := range []struct {
					settings map[string]any
					want     string
				}{
					{
						settings: map[string]any{"executor_ids": []string{"local", "gone"}},
						want:     `invalid executor settings: unknown executor "gone"`,
					},
					{
						settings: map[string]any{"default_executor_id": "gone"},
						want:     `invalid executor settings: unknown executor "gone"`,
					},
					{
						settings: map[string]any{"default_executor_id": "a", "executor_ids": []string{"local"}},
						want:     `invalid executor settings: default executor "a" is not in executor_ids`,
					},
				} {
					response := client.call(t, "conversation/create", map[string]any{"agent_name": "assistant", "executor_settings": tt.settings})
					if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != tt.want {
						t.Fatalf("create with %v error = %+v, want -32602 %q", tt.settings, response.Error, tt.want)
					}
				}
				var list struct {
					Conversations []dao.ConversationListEntry `json:"conversations"`
				}
				client.callResult(t, "conversation/list", nil, &list)
				if len(list.Conversations) != 0 {
					t.Fatalf("conversations = %+v, want none saved", list.Conversations)
				}
			},
		},
		{
			// 不合法的设置什么都不改，记录不变。
			name: "set_rejects_invalid_settings",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, nil)
				for _, tt := range []struct {
					settings map[string]any
					want     string
				}{
					{
						settings: map[string]any{"executor_ids": []string{"local", "gone"}},
						want:     `invalid executor settings: unknown executor "gone"`,
					},
					{
						settings: map[string]any{"default_executor_id": "a", "executor_ids": []string{"local"}},
						want:     `invalid executor settings: default executor "a" is not in executor_ids`,
					},
				} {
					response := client.call(t, "conversation/setExecutorSettings", map[string]any{"conversation_id": conversation.ID, "executor_settings": tt.settings})
					if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != tt.want {
						t.Fatalf("set %v error = %+v, want -32602 %q", tt.settings, response.Error, tt.want)
					}
				}
				var read struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/read", map[string]any{"conversation_id": conversation.ID}, &read)
				if !reflect.DeepEqual(read.Conversation.ExecutorSettings, conversation.ExecutorSettings) {
					t.Fatalf("saved executor_settings = %+v, want unchanged %+v", read.Conversation.ExecutorSettings, conversation.ExecutorSettings)
				}
			},
		},
		{
			// 记录里原本就有、已从配置删除的 Executor 改设置时可以保留；新加入的未知 ID、改成未知的默认 Executor 仍然拒绝。
			name: "set_keeps_stored_unknown_executor",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				stored := saveStoredConversation(t, h, defs.ExecutorSettings{
					ExecutorIDs:          []string{defs.LocalExecutorID, "gone"},
					WorkspaceDirectories: map[string]string{defs.LocalExecutorID: h.defaultDirectory},
				})
				for _, tt := range []struct {
					name      string
					settings  defs.ExecutorSettings
					wantError string
				}{
					{
						name:      "add_new_unknown",
						settings:  defs.ExecutorSettings{ExecutorIDs: []string{defs.LocalExecutorID, "gone", "gpu"}},
						wantError: `invalid executor settings: unknown executor "gpu"`,
					},
					{
						name: "unknown_default_changed",
						settings: defs.ExecutorSettings{
							DefaultExecutorID: "gone",
							ExecutorIDs:       []string{defs.LocalExecutorID, "gone"},
						},
						wantError: `invalid executor settings: unknown executor "gone"`,
					},
					{
						name: "change_directory_only",
						settings: defs.ExecutorSettings{
							ExecutorIDs:          []string{defs.LocalExecutorID, "gone"},
							WorkspaceDirectories: map[string]string{defs.LocalExecutorID: t.TempDir()},
						},
					},
				} {
					params := map[string]any{"conversation_id": stored.ID, "executor_settings": tt.settings}
					if tt.wantError != "" {
						response := client.call(t, "conversation/setExecutorSettings", params)
						if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != tt.wantError {
							t.Fatalf("%s error = %+v, want -32602 %q", tt.name, response.Error, tt.wantError)
						}
						continue
					}
					var result struct {
						Conversation defs.Conversation `json:"conversation"`
					}
					client.callResult(t, "conversation/setExecutorSettings", params, &result)
					if !reflect.DeepEqual(result.Conversation.ExecutorSettings, tt.settings) {
						t.Fatalf("%s executor_settings = %+v, want %+v", tt.name, result.Conversation.ExecutorSettings, tt.settings)
					}
				}
			},
		},
		{
			name: "set_while_turn_running_is_busy",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, nil)
				submitText(t, client, conversation, "长任务")
				request := h.model.receive(t)
				client.collectNotifications(t, isMethod("turn/started"))
				settings := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: t.TempDir()}}
				response := client.call(t, "conversation/setExecutorSettings", map[string]any{"conversation_id": conversation.ID, "executor_settings": settings})
				requireErrorCode(t, response, -32001, "session is busy")
				request.reply <- serverModelResponse{chunks: []string{"好"}}
				client.collectNotifications(t, isMethod("turn/finished"))
			},
		},
		{
			// 对话按新设置原地重新装配，返回保存后的记录；旧订阅关闭，重新订阅后的工具在新目录执行。
			name: "set_reconfigures_conversation",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, nil)
				settings := defs.ExecutorSettings{WorkspaceDirectories: map[string]string{defs.LocalExecutorID: newMarkerDirectory(t, "B_MARKER")}}
				var result struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/setExecutorSettings", map[string]any{"conversation_id": conversation.ID, "executor_settings": settings}, &result)
				if result.Conversation.ID != conversation.ID || !reflect.DeepEqual(result.Conversation.ExecutorSettings, settings) {
					t.Fatalf("set result = %+v, want conversation %s with executor_settings %+v", result.Conversation, conversation.ID, settings)
				}
				client.collectNotifications(t, isMethod("subscription/closed"))
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				if result := runToolTurn(t, h, client, conversation, "read_file", `{"path":"marker.txt"}`); !strings.Contains(result, "B_MARKER") {
					t.Fatalf("read_file result = %s, want the file in the new directory", result)
				}
			},
		},
		{
			// 记录里的 Executor 被删出配置后，打开对话只记 Warn，不报错。
			name: "cold_open_tolerates_unknown_executor",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				settings := defs.ExecutorSettings{
					DefaultExecutorID:    "gone",
					ExecutorIDs:          []string{defs.LocalExecutorID, "gone"},
					WorkspaceDirectories: map[string]string{defs.LocalExecutorID: h.defaultDirectory},
				}
				stored := saveStoredConversation(t, h, settings)
				var opened struct {
					Conversation defs.Conversation `json:"conversation"`
				}
				client.callResult(t, "conversation/open", map[string]any{"conversation_id": stored.ID}, &opened)
				if !reflect.DeepEqual(opened.Conversation.ExecutorSettings, settings) {
					t.Fatalf("opened executor_settings = %+v, want the record unchanged %+v", opened.Conversation.ExecutorSettings, settings)
				}
			},
		},
		{
			name: "open_unknown_conversation_fails",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "conversation/open", map[string]any{"conversation_id": defs.NewConversationID()}), -32002, "not found")
			},
		},
		{
			name: "draft_skill_list_by_settings",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				directory := filepath.Join(t.TempDir(), "project-b")
				writeTestSkill(t, filepath.Join(directory, ".agents", "skills"), "project-b")
				for _, tt := range []struct {
					name   string
					params map[string]any
					want   string
				}{
					{
						name:   "with_local_directory",
						params: map[string]any{"agent_name": "assistant", "executor_settings": map[string]any{"workspace_directories": map[string]string{"local": directory}}},
						want:   "project-b",
					},
					{
						name:   "without_settings",
						params: map[string]any{"agent_name": "assistant"},
						want:   filepath.Base(h.defaultDirectory),
					},
				} {
					var skills []skill.SkillInfo
					client.callResult(t, "skill/list", tt.params, &skills)
					wantNames := []string{"openvaala", tt.want}
					slices.Sort(wantNames)
					if len(skills) != 2 || skills[0].Name != wantNames[0] || skills[1].Name != wantNames[1] ||
						!slices.ContainsFunc(skills, func(info skill.SkillInfo) bool {
							return info.Name == tt.want && info.Executor == defs.LocalExecutorID
						}) {
						t.Fatalf("%s skills = %+v, want %v with %s on local", tt.name, skills, wantNames, tt.want)
					}
				}
			},
		},
		{
			name: "create_with_environment",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, map[string]any{"environment": []string{"TOOL_ENV_MARK=first"}})
				if result := runToolTurn(t, h, client, conversation, "bash", `{"command":"echo $TOOL_ENV_MARK"}`); !strings.Contains(result, `"output":"first\n"`) {
					t.Fatalf("bash result = %s, want the requested environment", result)
				}
			},
		},
		{
			name: "open_running_keeps_environment",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, map[string]any{"environment": []string{"TOOL_ENV_MARK=first"}})
				runToolTurn(t, h, client, conversation, "bash", `{"command":"echo $TOOL_ENV_MARK"}`)
				client.callResult(t, "conversation/open", map[string]any{"conversation_id": conversation.ID, "environment": []string{"TOOL_ENV_MARK=second"}}, nil)
				if result := runToolTurn(t, h, client, conversation, "bash", `{"command":"echo $TOOL_ENV_MARK"}`); !strings.Contains(result, `"output":"first\n"`) {
					t.Fatalf("bash result = %s, want the environment of the first open", result)
				}
			},
		},
		{
			name: "multiline_environment_value",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				conversation := createConversationWith(t, client, map[string]any{"environment": []string{"BASH_FUNC_greet%%=() {  echo hi\n}"}})
				if result := runToolTurn(t, h, client, conversation, "bash", `{"command":"greet"}`); !strings.Contains(result, `"output":"hi\n"`) {
					t.Fatalf("bash result = %s, want the exported function to run", result)
				}
			},
		},
	}
	// 2. 创建对话或改设置，运行文件与命令工具，检查工作目录、环境变量、设置保存和无效设置错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client)
		})
	}
}

// TestOpenVaalaExecutorMethods 检查 Executor 列表、目录解析及参数错误。
func TestOpenVaalaExecutorMethods(t *testing.T) {
	// 1. 列出 Executor 列表、目录解析及参数错误的测试场景。
	tests := []struct {
		name   string
		method string
		// params 在测试里按 serve 的工作目录生成。
		params func(defaultDirectory string) map[string]any
		// wantResult 是成功响应的 result 原文。
		wantResult func(defaultDirectory string) string
		// wantErrorMessage 非空时期望 -32602 和这条消息。
		wantErrorMessage string
	}{
		{
			name:   "list",
			method: "executor/list",
			wantResult: func(defaultDirectory string) string {
				localStyle := "posix"
				if os.PathSeparator == '\\' {
					localStyle = "windows"
				}
				return `{"executors":[{"id":"local","kind":"local","description":"本机","workspace_directory":` + strconv.Quote(defaultDirectory) + `,"path_style":` + strconv.Quote(localStyle) + `,"capabilities":["file","command","terminal","browser","desktop"]},` +
					`{"id":"a","kind":"virtual","description":"虚拟","workspace_directory":"/workspace","path_style":"posix","capabilities":["file","command"]}]}`
			},
		},
		{
			name:   "resolve_with_base_directory",
			method: "executor/resolveDirectory",
			params: func(defaultDirectory string) map[string]any {
				return map[string]any{"executor_id": "local", "directory": "sub", "base_directory": filepath.Join(defaultDirectory, "proj")}
			},
			wantResult: func(defaultDirectory string) string {
				return `{"workspace_directory":` + strconv.Quote(filepath.Join(defaultDirectory, "proj", "sub")) + `}`
			},
		},
		{
			name:   "resolve_without_base_directory",
			method: "executor/resolveDirectory",
			params: func(string) map[string]any { return map[string]any{"executor_id": "local", "directory": "sub"} },
			wantResult: func(defaultDirectory string) string {
				return `{"workspace_directory":` + strconv.Quote(filepath.Join(defaultDirectory, "sub")) + `}`
			},
		},
		{
			name:             "resolve_invalid_executor_settings",
			method:           "executor/resolveDirectory",
			params:           func(string) map[string]any { return map[string]any{"executor_id": "gone", "directory": "sub"} },
			wantErrorMessage: `invalid executor settings: unknown executor "gone"`,
		},
		{
			name:   "directories_without_base_directory",
			method: "executor/listDirectories",
			params: func(string) map[string]any { return map[string]any{"executor_id": "local", "directory": ""} },
			wantResult: func(defaultDirectory string) string {
				return `{"directory":` + strconv.Quote(defaultDirectory) + `,"directories":[".agents","proj","sub"]}`
			},
		},
		{
			name:   "directories_with_base_directory",
			method: "executor/listDirectories",
			params: func(defaultDirectory string) map[string]any {
				return map[string]any{"executor_id": "local", "directory": ".", "base_directory": filepath.Join(defaultDirectory, "proj")}
			},
			wantResult: func(defaultDirectory string) string {
				return `{"directory":` + strconv.Quote(filepath.Join(defaultDirectory, "proj")) + `,"directories":["sub"]}`
			},
		},
		{
			name:   "directories_empty_array",
			method: "executor/listDirectories",
			params: func(string) map[string]any { return map[string]any{"executor_id": "local", "directory": "sub"} },
			wantResult: func(defaultDirectory string) string {
				return `{"directory":` + strconv.Quote(filepath.Join(defaultDirectory, "sub")) + `,"directories":[]}`
			},
		},
		{
			name:             "directories_unknown_executor",
			method:           "executor/listDirectories",
			params:           func(string) map[string]any { return map[string]any{"executor_id": "gone", "directory": ""} },
			wantErrorMessage: `invalid executor settings: unknown executor "gone"`,
		},
		{
			name:             "directories_virtual_rejected",
			method:           "executor/listDirectories",
			params:           func(string) map[string]any { return map[string]any{"executor_id": "a", "directory": ""} },
			wantErrorMessage: `invalid executor settings: executor "a" does not support changing directory`,
		},
	}
	// 2. 创建测试目录，通过协议检查 Executor 列表、目录解析结果与无效 Executor 错误文本。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestServer(t)
			if err := os.MkdirAll(filepath.Join(h.defaultDirectory, "proj", "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(h.defaultDirectory, "sub"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(h.defaultDirectory, "proj"), filepath.Join(h.defaultDirectory, "link")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(h.defaultDirectory, "file"), []byte("text"), 0600); err != nil {
				t.Fatal(err)
			}
			client := h.dial(t)
			client.initialize(t)
			var params map[string]any
			if tt.params != nil {
				params = tt.params(h.defaultDirectory)
			}
			response := client.call(t, tt.method, params)
			if tt.wantErrorMessage != "" {
				if response.Error == nil || response.Error.Code != -32602 || response.Error.Message != tt.wantErrorMessage {
					t.Fatalf("%s error = %+v, want -32602 %q", tt.method, response.Error, tt.wantErrorMessage)
				}
				return
			}
			if response.Error != nil || string(response.Result) != tt.wantResult(h.defaultDirectory) {
				t.Fatalf("%s response = %s (error %+v), want result %s", tt.method, response.Result, response.Error, tt.wantResult(h.defaultDirectory))
			}
		})
	}
}

// TestOpenVaalaMCPServerList 检查 MCP 连接字段、空列表和未打开对话错误。
func TestOpenVaalaMCPServerList(t *testing.T) {
	// 1. 准备多 Executor 的 MCP 连接记录与预期 JSON。
	servers := []conversation.MCPServerInfo{
		{
			ExecutorID: "local",
			ConnectionInfo: mcpclient.ConnectionInfo{
				ServerID: "fake",
				State:    mcpclient.ConnectionStateConnected,
				Required: true,
				Tools: []mcpclient.ConnectionTool{{
					Name:         "mcp__fake__echo",
					OriginalName: "echo",
					Description:  "回显",
					InputSchema:  json.RawMessage(`{"type":"object"}`),
				}},
			},
		},
		{
			ExecutorID: "extra",
			ConnectionInfo: mcpclient.ConnectionInfo{
				ServerID: "fake",
				State:    mcpclient.ConnectionStateFailed,
				Error:    "dial tcp: i/o timeout",
			},
		},
	}
	tests := []struct {
		name string
		// runtimeServers 非 nil 时 Runtime.GetMCPServers 返回它；为 nil 时用真实 Runtime。
		runtimeServers []conversation.MCPServerInfo
		// isOpen 是否先新建对话再查它？否则查一个从没打开过的对话。
		isOpen            bool
		wantResult        string
		wantMessage       string
		wantRuntimeCalled bool
	}{
		{
			name:           "servers_on_two_executors",
			runtimeServers: servers,
			isOpen:         true,
			wantResult: `{"servers":[` +
				`{"executor_id":"local","server_id":"fake","state":"connected","required":true,"tools":[{"name":"mcp__fake__echo","original_name":"echo","description":"回显","input_schema":{"type":"object"}}]},` +
				`{"executor_id":"extra","server_id":"fake","state":"failed","required":false,"tools":[],"error":"dial tcp: i/o timeout"}]}`,
			wantRuntimeCalled: true,
		},
		{
			name:       "no_servers_is_empty_array",
			isOpen:     true,
			wantResult: `{"servers":[]}`,
		},
		{
			name:        "conversation_not_open",
			wantMessage: "conversation is not open",
		},
	}
	// 2. 按场景打开对话，检查 MCP 连接 JSON、空工具列表及未打开对话错误。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := make(testCalls, 16)
			recording := &mcpServersRuntime{
				servers: tt.runtimeServers,
				calls:   calls,
			}
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
				recording.Runtime = opt.Runtime
				if tt.runtimeServers != nil {
					opt.Runtime = recording
				}
			})
			client := h.dial(t)
			client.initialize(t)
			conversationID := defs.ConversationID(uuid.NewString())
			if tt.isOpen {
				conversationID = client.createConversation(t).ID
			}
			response := client.call(t, "mcpServer/list", map[string]any{"conversation_id": conversationID})
			if tt.wantMessage != "" {
				if response.Error == nil || response.Error.Code != -32000 || response.Error.Message != tt.wantMessage {
					t.Fatalf("mcpServer/list error = %+v, want -32000 %q", response.Error, tt.wantMessage)
				}
				return
			}
			if response.Error != nil || string(response.Result) != tt.wantResult {
				t.Fatalf("mcpServer/list response = %s (error %+v), want result %s", response.Result, response.Error, tt.wantResult)
			}
			wantCalls := []testCall(nil)
			if tt.wantRuntimeCalled {
				wantCalls = []testCall{{
					method:   "GetMCPServers",
					argument: conversationID,
				}}
			}
			if got := calls.drain(); !reflect.DeepEqual(got, wantCalls) {
				t.Fatalf("Runtime calls = %+v, want %+v", got, wantCalls)
			}
		})
	}
}

// mcpServersRuntime 是测试用的 Runtime：GetMCPServers 把请求的对话 id 记进 calls 并返回 servers；其余方法用真实 Runtime。
type mcpServersRuntime struct {
	runtime.Runtime
	servers []conversation.MCPServerInfo
	calls   testCalls
}

// GetMCPServers 记录对话查询并返回预设 MCP 连接。
func (r *mcpServersRuntime) GetMCPServers(_ context.Context, request *runtime.GetConversationRequest) ([]conversation.MCPServerInfo, error) {
	// 1. 登记对话 ID 并返回 server 列表。
	r.calls.record("GetMCPServers", request.ConversationID)
	return r.servers, nil
}

// TestOpenVaalaConfigurationMethods 检查模型配置与目录方法的调用顺序和结果编码。
func TestOpenVaalaConfigurationMethods(t *testing.T) {
	// 1. 准备 Provider、目录模型和定义替换的预期调用。
	provider := defs.ProviderConfig{
		ID:       "gw",
		Protocol: "openai_chat",
		BaseURL:  "https://gw.example/v1",
		APIKey:   "sk-test",
		Models: map[string]*defs.ProviderModelConfig{"m1": {
			DisplayName:   "M1",
			ContextWindow: 128000,
		}},
	}
	const providerJSON = `{"id":"gw","protocol":"openai_chat","base_url":"https://gw.example/v1","api_key":"sk-test","models":{"m1":{"display_name":"M1","context_window":128000}}}`
	const modelsJSON = `{"models":{"m1":{"display_name":"M1","context_window":128000}}}`
	defaults := defs.ModelDefaults{
		ContextWindow:          200000,
		MaxOutputTokens:        16000,
		Thinking:               false,
		ReasoningEfforts:       []string{"low"},
		DefaultReasoningEffort: "custom",
		MergeMessageRoles:      []string{},
		Capabilities: defs.ProviderModelCapabilities{
			Input: defs.OptionalStringList{"text", "image"},
		},
	}
	const defaultsJSON = `{"context_window":200000,"max_output_tokens":16000,"thinking":false,"reasoning_efforts":["low"],"default_reasoning_effort":"custom","merge_message_roles":[],"capabilities":{"input":["text","image"]}}`
	agents := []*agent.AgentDefinition{{
		Name:         "assistant",
		Instructions: "reloaded",
	}}
	models := []*defs.ModelDefinition{{Ref: defs.ModelRef{
		ProviderID: "gw",
		ModelID:    "m1",
	}}}
	definitionsSet := testCall{
		method: "PublishDefinitions",
		argument: runtime.Definitions{
			Agents: agents,
			Models: models,
		},
	}
	tests := []struct {
		name   string
		method string
		params any
		// defaultModel 是 Configuration.ListProviders 返回的默认模型。
		defaultModel defs.ModelRef
		// wantCalls 是 Configuration、ModelCatalog 和 Runtime.SetDefinitions 按顺序收到的调用。
		wantCalls  []testCall
		wantResult string
	}{
		{
			name:   "provider_list",
			method: "provider/list",
			defaultModel: defs.ModelRef{
				ProviderID: "gw",
				ModelID:    "m1",
			},
			wantCalls:  []testCall{{method: "ListProviders"}},
			wantResult: `{"providers":[` + providerJSON + `],"default_model":"gw/m1","defaults":` + defaultsJSON + `}`,
		},
		{
			// 模型目录为空、没有默认模型时 default_model 是空字符串。
			name:       "provider_list_without_default_model",
			method:     "provider/list",
			wantCalls:  []testCall{{method: "ListProviders"}},
			wantResult: `{"providers":[` + providerJSON + `],"default_model":"","defaults":` + defaultsJSON + `}`,
		},
		{
			name:   "provider_set",
			method: "provider/set",
			params: map[string]any{"provider": json.RawMessage(providerJSON)},
			wantCalls: []testCall{{
				method:   "SetProvider",
				argument: testProviderWrite{provider: provider},
			}, definitionsSet},
			wantResult: `{"pending_conversation_ids":[]}`,
		},
		{
			// 带 default_model 时 Provider 和默认模型一起交给 Configuration，只替换一次 Runtime。
			name:   "provider_set_with_default_model",
			method: "provider/set",
			params: map[string]any{"provider": json.RawMessage(providerJSON), "default_model": "gw/m1"},
			wantCalls: []testCall{{
				method: "SetProvider",
				argument: testProviderWrite{
					provider: provider,
					defaultModel: defs.ModelRef{
						ProviderID: "gw",
						ModelID:    "m1",
					},
				},
			}, definitionsSet},
			wantResult: `{"pending_conversation_ids":[]}`,
		},
		{
			name:   "provider_delete",
			method: "provider/delete",
			params: map[string]any{"provider_id": "gw"},
			wantCalls: []testCall{{
				method:   "DeleteProvider",
				argument: "gw",
			}, definitionsSet},
			wantResult: `{"pending_conversation_ids":[]}`,
		},
		{
			name:   "set_default_model",
			method: "config/setDefaultModel",
			params: map[string]any{"model": "gw/m1"},
			wantCalls: []testCall{{
				method: "SetDefaultModel",
				argument: defs.ModelRef{
					ProviderID: "gw",
					ModelID:    "m1",
				},
			}, definitionsSet},
			wantResult: `{"pending_conversation_ids":[]}`,
		},
		{
			// 没有忙的对话时输出 []，不是 null。
			name:       "reload_without_busy_conversations",
			method:     "config/reload",
			wantCalls:  []testCall{{method: "Reload"}, {method: "PublishDefinitions", argument: definitionsSet.argument}},
			wantResult: `{"pending_conversation_ids":[]}`,
		},
		{
			name:       "catalog_providers_list",
			method:     "catalog/providers/list",
			wantCalls:  []testCall{{method: "ListCatalogProviders"}},
			wantResult: `{"providers":[{"id":"openai","name":"OpenAI","protocol":"openai_responses","base_url":"https://api.openai.com/v1","model_count":1}]}`,
		},
		{
			name:   "catalog_models_list",
			method: "catalog/models/list",
			params: map[string]any{"provider_id": "openai"},
			wantCalls: []testCall{{
				method:   "ListCatalogModels",
				argument: "openai",
			}},
			wantResult: modelsJSON,
		},
		{
			name:   "provider_fetch_models",
			method: "provider/fetchModels",
			params: map[string]any{"provider": json.RawMessage(providerJSON)},
			wantCalls: []testCall{{
				method:   "FetchProviderModels",
				argument: provider,
			}},
			wantResult: modelsJSON,
		},
	}
	// 2. 注入配置与目录夹具，检查协议结果及 Configuration、ModelCatalog、SetDefinitions 的调用顺序和参数。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := make(testCalls, 16)
			recording := &definitionsRecordingRuntime{
				calls: calls,
			}
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
				recording.Runtime = opt.Runtime
				opt.Runtime = recording
				opt.Configuration = &testConfiguration{
					providers:    []defs.ProviderConfig{provider},
					defaultModel: tt.defaultModel,
					defaults:     defaults,
					agents:       agents,
					models:       models,
					calls:        calls,
				}
				opt.ModelCatalog = &testModelCatalog{
					providers: []defs.CatalogProvider{{
						ID:         "openai",
						Name:       "OpenAI",
						Protocol:   "openai_responses",
						BaseURL:    "https://api.openai.com/v1",
						ModelCount: 1,
					}},
					models: provider.Models,
					calls:  calls,
				}
			})
			client := h.dial(t)
			client.initialize(t)
			response := client.call(t, tt.method, tt.params)
			if response.Error != nil || string(response.Result) != tt.wantResult {
				t.Fatalf("%s response = %s (error %+v), want result %s", tt.method, response.Result, response.Error, tt.wantResult)
			}
			if got := calls.drain(); !reflect.DeepEqual(got, tt.wantCalls) {
				t.Fatalf("%s calls = %+v, want %+v", tt.method, got, tt.wantCalls)
			}
		})
	}
}

// TestOpenVaalaConfigurationErrors 检查配置加载失败和模型引用格式错误。
func TestOpenVaalaConfigurationErrors(t *testing.T) {
	// 1. 列出配置加载失败和模型引用格式错误的测试场景。
	loadErr := errors.New(`agent "assistant" uses model gw/m1, which is not configured`)
	tests := []struct {
		name   string
		method string
		params any
		// wantCalls 是 Configuration 和 Runtime.SetDefinitions 按顺序收到的调用。
		wantCalls   []testCall
		wantCode    int
		wantMessage string
	}{
		{
			name:   "provider_set",
			method: "provider/set",
			params: map[string]any{"provider": map[string]any{"id": "gw"}},
			wantCalls: []testCall{{
				method:   "SetProvider",
				argument: testProviderWrite{provider: defs.ProviderConfig{ID: "gw"}},
			}},
			wantCode:    -32000,
			wantMessage: loadErr.Error(),
		},
		{
			name:   "provider_delete",
			method: "provider/delete",
			params: map[string]any{"provider_id": "gw"},
			wantCalls: []testCall{{
				method:   "DeleteProvider",
				argument: "gw",
			}},
			wantCode:    -32000,
			wantMessage: loadErr.Error(),
		},
		{
			name:   "set_default_model",
			method: "config/setDefaultModel",
			params: map[string]any{"model": "gw/m1"},
			wantCalls: []testCall{{
				method: "SetDefaultModel",
				argument: defs.ModelRef{
					ProviderID: "gw",
					ModelID:    "m1",
				},
			}},
			wantCode:    -32000,
			wantMessage: loadErr.Error(),
		},
		{
			name:        "reload",
			method:      "config/reload",
			wantCalls:   []testCall{{method: "Reload"}},
			wantCode:    -32000,
			wantMessage: loadErr.Error(),
		},
		{
			name:        "provider_set_with_default_model_without_provider",
			method:      "provider/set",
			params:      map[string]any{"provider": map[string]any{"id": "gw"}, "default_model": "m1"},
			wantCode:    -32602,
			wantMessage: `model "m1" must be provider_id/model_id`,
		},
		{
			name:        "set_default_model_without_provider",
			method:      "config/setDefaultModel",
			params:      map[string]any{"model": "m1"},
			wantCode:    -32602,
			wantMessage: `model "m1" must be provider_id/model_id`,
		},
	}
	// 2. 注入加载错误或无效模型引用，检查错误码、原始消息及未发生后续 Runtime 调用。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := make(testCalls, 16)
			recording := &definitionsRecordingRuntime{calls: calls}
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
				recording.Runtime = opt.Runtime
				opt.Runtime = recording
				opt.Configuration = &testConfiguration{
					err:   loadErr,
					calls: calls,
				}
			})
			client := h.dial(t)
			client.initialize(t)
			response := client.call(t, tt.method, tt.params)
			if response.Error == nil || response.Error.Code != tt.wantCode || response.Error.Message != tt.wantMessage {
				t.Fatalf("%s error = %+v, want %d %q", tt.method, response.Error, tt.wantCode, tt.wantMessage)
			}
			if got := calls.drain(); !reflect.DeepEqual(got, tt.wantCalls) {
				t.Fatalf("%s calls = %+v, want %+v", tt.method, got, tt.wantCalls)
			}
		})
	}
}

// TestExecutorConnectCommandAddresses 验证代理路径、IPv6 和 World 分享链接的机器地址。
func TestExecutorConnectCommandAddresses(t *testing.T) {
	const machineToken = "test-machine-token"
	worldTarget := worldpeer.RemoteAccessTarget{PublicKey: make(ed25519.PublicKey, ed25519.PublicKeySize), Entries: worldprotocol.PeerEntries{DirectURLs: []string{"wss://node.test/api/v1/openvaala"}}, Token: "original-token"}
	worldLink, err := worldpeer.FormatRemoteAccessURL("https://node.test", worldTarget)
	if err != nil {
		t.Fatal(err)
	}
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
		opt.Configuration = &testConfiguration{executors: []defs.ExecutorConfig{{ID: "test-pc", Kind: defs.ExecutorKindEnvd, Envd: &defs.EnvdExecutorConfig{Token: machineToken}}}}
	})
	client := h.dial(t)
	client.initialize(t)
	for _, tc := range []struct {
		name, input, want string
		loopback          bool
	}{
		{"prefix", "https://node.test/serve/web/v1/", "https://node.test/serve/api/v1/openvaala#token=" + machineToken, false},
		{"ipv6", "http://[::1]:8080/web/v1/", "http://[::1]:8080/api/v1/openvaala#token=" + machineToken, true},
		{"world", worldLink, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reply := client.call(t, "executor/getConnectCommands", runtimeprotocol.GetExecutorConnectCommandsParams{ExecutorID: "test-pc", ServerURL: tc.input})
			if reply.Error != nil {
				t.Fatal(reply.Error)
			}
			var result runtimeprotocol.GetExecutorConnectCommandsResult
			if err := json.Unmarshal(reply.Result, &result); err != nil {
				t.Fatal(err)
			}
			if result.IsLoopback != tc.loopback {
				t.Fatal("wrong loopback flag")
			}
			if tc.want != "" {
				if result.Link != tc.want {
					t.Fatalf("link=%q, want %q", result.Link, tc.want)
				}
				return
			}
			target, err := worldpeer.ParseRemoteAccessURL(result.Link)
			if err != nil || target.Token != machineToken || !slices.Equal(target.Entries.DirectURLs, worldTarget.Entries.DirectURLs) {
				t.Fatal("World link did not preserve the target and replace the token", err)
			}
		})
	}
}

// TestExecutorConfigMethods 验证 5 个 Executor 配置与测试 RPC 的正常调用与错误透传。
func TestExecutorConfigMethods(t *testing.T) {
	sampleExecutor := defs.ExecutorConfig{
		ID:                 "dev-box",
		Kind:               defs.ExecutorKindSSH,
		Description:        "Remote Linux box",
		WorkspaceDirectory: "/home/coder/workspace",
		SSH: &defs.SSHExecutorConfig{
			Address:      "coder@10.0.0.5:2222",
			IdentityFile: "~/.ssh/id_ed25519",
		},
	}
	sampleHost := defs.SSHConfigHost{
		Alias:        "dev-box",
		Address:      "coder@10.0.0.5:2222",
		IdentityFile: "~/.ssh/id_ed25519",
	}
	calls := make(testCalls, 16)
	recording := &definitionsRecordingRuntime{calls: calls}
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
		recording.Runtime = opt.Runtime
		opt.Runtime = recording
		opt.Configuration = &testConfiguration{
			executors: []defs.ExecutorConfig{sampleExecutor},
			sshHosts:  []defs.SSHConfigHost{sampleHost},
			calls:     calls,
		}
	})
	client := h.dial(t)
	client.initialize(t)

	// 1. executor/config/list
	desktop := &defs.DesktopConfig{VNCAddress: "127.0.0.1:5900", VNCPassword: "12345678"}
	if reply := client.call(t, "executor/setLocalDesktop", runtimeprotocol.SetLocalDesktopParams{Desktop: desktop}); reply.Error != nil {
		t.Fatalf("executor/setLocalDesktop error = %+v", reply.Error)
	}
	listResp := client.call(t, "executor/config/list", nil)
	if listResp.Error != nil {
		t.Fatalf("executor/config/list error = %+v", listResp.Error)
	}
	var listResult runtimeprotocol.ListExecutorConfigsResult
	if err := json.Unmarshal(listResp.Result, &listResult); err != nil || !reflect.DeepEqual(listResult.Executors, []defs.ExecutorConfig{sampleExecutor}) {
		t.Fatalf("executor/config/list = %+v, %v", listResult, err)
	}
	if !reflect.DeepEqual(listResult.LocalDesktop, desktop) {
		t.Fatal("local desktop did not round-trip")
	}

	// 2. executor/sshConfigHosts
	hostsResp := client.call(t, "executor/sshConfigHosts", nil)
	if hostsResp.Error != nil {
		t.Fatalf("executor/sshConfigHosts error = %+v", hostsResp.Error)
	}
	var hostsResult runtimeprotocol.ListSSHConfigHostsResult
	if err := json.Unmarshal(hostsResp.Result, &hostsResult); err != nil || !reflect.DeepEqual(hostsResult.Hosts, []defs.SSHConfigHost{sampleHost}) {
		t.Fatalf("executor/sshConfigHosts = %+v, %v", hostsResult, err)
	}

	// 3. executor/test
	testResp := client.call(t, "executor/test", runtimeprotocol.TestSSHExecutorParams{
		SSH:                *sampleExecutor.SSH,
		WorkspaceDirectory: "/home/coder/workspace",
	})
	if testResp.Error != nil {
		t.Fatalf("executor/test error = %+v", testResp.Error)
	}
	var testResult runtimeprotocol.TestSSHExecutorResult
	if err := json.Unmarshal(testResp.Result, &testResult); err != nil || testResult.ResolvedDirectory != "/home/coder/workspace" {
		t.Fatalf("executor/test = %+v, %v", testResult, err)
	}

	// 4. executor/set & executor/delete
	if setResp := client.call(t, "executor/set", runtimeprotocol.SetExecutorParams{Executor: sampleExecutor}); setResp.Error != nil {
		t.Fatalf("executor/set error = %+v", setResp.Error)
	}
	if delResp := client.call(t, "executor/delete", runtimeprotocol.DeleteExecutorParams{ExecutorID: "dev-box"}); delResp.Error != nil {
		t.Fatalf("executor/delete error = %+v", delResp.Error)
	}
}

// definitionsRecordingRuntime 是测试用的 Runtime：定义替换只把请求记进 calls，不交给真实 Runtime；
// 其余方法用真实 Runtime。
type definitionsRecordingRuntime struct {
	runtime.Runtime
	calls testCalls
}

// PublishDefinitions 记录定义发布请求，这个测试 Runtime 没有需要重新装配的对话。
func (r *definitionsRecordingRuntime) PublishDefinitions(_ context.Context, request *runtime.Definitions) (*runtime.PublishedDefinitions, error) {
	r.calls.record("PublishDefinitions", *request)
	return nil, nil
}

// ── Executor 设置测试夹具 ──

// newMarkerDirectory 创建带 marker.txt 的临时目录。
func newMarkerDirectory(t *testing.T, content string) string {
	t.Helper()
	// 1. 分配目录并写入指定标记文本。
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "marker.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return directory
}

// saveStoredConversation 直接保存对话和根 Session，返回尚未打开的记录。
func saveStoredConversation(t *testing.T, h *serverHarness, settings defs.ExecutorSettings) defs.Conversation {
	t.Helper()
	// 1. 生成对话和根 Session ID，填入 Executor 设置及 assistant 模型。
	record := defs.Conversation{
		ID:               defs.NewConversationID(),
		RootSessionID:    defs.NewSessionID(),
		ExecutorSettings: settings,
	}
	root := defs.Session{
		ID:             record.RootSessionID,
		ConversationID: record.ID,
		AgentName:      "assistant",
		Model: defs.ModelSelection{Ref: defs.ModelRef{
			ProviderID: "test",
			ModelID:    "test",
		}},
	}
	// 2. 先保存根 Session，再保存对话记录。
	if err := h.store.mutation.SetSession(t.Context(), root); err != nil {
		t.Fatal(err)
	}
	if err := h.store.mutation.SetConversation(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return record
}

// createConversationWith 附加指定参数创建对话，并订阅根 Session。
func createConversationWith(t *testing.T, client *testClient, extra map[string]any) defs.Conversation {
	t.Helper()
	// 1. 以 assistant 为 Agent 合并附加参数。
	params := map[string]any{"agent_name": "assistant"}
	for key, value := range extra {
		params[key] = value
	}
	// 2. 发送创建请求，登记根 Session 内容订阅并返回记录。
	var result struct {
		Conversation defs.Conversation `json:"conversation"`
	}
	client.callResult(t, "conversation/create", params, &result)
	client.callResult(t, "session/subscribe", sessionTarget(result.Conversation, result.Conversation.RootSessionID), nil)
	return result.Conversation
}

// runToolTurn 运行指定工具，返回模型请求中的最后一条工具结果文本。
func runToolTurn(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation, toolName, arguments string) string {
	t.Helper()
	// 1. 提交输入，让模型调用指定工具。
	submitText(t, client, conversation, "执行工具")
	h.model.receive(t).reply <- serverModelResponse{calls: []llmkit.ToolCall{{
		ID:        "call-" + uuid.NewString(),
		Name:      toolName,
		Arguments: arguments,
	}}}
	// 2. 读取后续模型请求，提取最后一条工具结果文本。
	second := h.model.receive(t)
	messages, _ := second.body["messages"].([]any)
	var result string
	for _, message := range messages {
		if fields, _ := message.(map[string]any); fields["role"] == "tool" {
			result, _ = fields["content"].(string)
		}
	}
	// 3. 回复最终文本，等到 Turn 结束后返回工具结果。
	second.reply <- serverModelResponse{chunks: []string{"好"}}
	client.collectNotifications(t, isMethod("turn/finished"))
	return result
}

// TestOpenVaalaSubscriptions 检查内容与状态订阅、续传、响应顺序和退订。
func TestOpenVaalaSubscriptions(t *testing.T) {
	// 1. 列出内容与状态订阅、续传、响应顺序和退订的测试场景。
	tests := []struct {
		name string
		run  func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation)
	}{
		{
			name: "session_stream_events",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				var subscribed subscribeSessionView
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), &subscribed)
				if subscribed.LastSavedOrdinal != 0 || len(subscribed.StreamingItems) != 0 {
					t.Fatalf("snapshot = %+v", subscribed)
				}
				submitText(t, client, conversation, "你好")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"你好", "！"}}
				notifications := client.collectNotifications(t, isMethod("turn/finished"))
				var methods []string
				var savedOrdinals []storage.Ordinal
				for _, message := range notifications {
					view := decodeNotification(t, message)
					if view.ConversationID != conversation.ID || view.SessionID != conversation.RootSessionID {
						t.Fatalf("%s target = %s/%s", message.Method, view.ConversationID, view.SessionID)
					}
					if view.Subscription != "session" {
						t.Fatalf("%s subscription = %q, want session", message.Method, view.Subscription)
					}
					if message.Method != "session/pendingInputsUpdated" {
						methods = append(methods, message.Method)
					}
					for _, logged := range view.Items {
						savedOrdinals = append(savedOrdinals, logged.Ordinal)
					}
				}
				// 根 Session 异步启动，session/started 若被本次订阅读到，应当位于所有通知之前。
				if methods[0] == "session/started" {
					methods = methods[1:]
				}
				if methods[0] != "turn/started" || !containsAll(methods, "item/started", "item/delta", "item/completed", "items/saved") {
					t.Fatalf("notification methods = %v", methods)
				}
				if len(savedOrdinals) != 2 || savedOrdinals[0] != 1 || savedOrdinals[1] != 2 {
					t.Fatalf("saved ordinals = %v, want [1 2]", savedOrdinals)
				}
			},
		},
		{
			// Agent 的 context_measured 和 model_call_finished 更新 Runtime 运行信息；内容订阅只接收前后的 item/* 等通知。
			name: "step_events_produce_no_content_notification",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "你好")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"你好", "！"}}
				var methods []string
				for _, message := range client.collectNotifications(t, isMethod("turn/finished")) {
					if message.Method == "" || len(message.Params) == 0 || string(message.Params) == "null" {
						t.Fatalf("notification method %q params %s: want a method and params", message.Method, message.Params)
					}
					if message.Method != "session/pendingInputsUpdated" {
						methods = append(methods, message.Method)
					}
				}
				contentMethods := []string{"session/started", "turn/started", "item/started", "item/delta", "item/completed", "items/saved", "turn/finished"}
				for _, method := range methods {
					if !slices.Contains(contentMethods, method) {
						t.Fatalf("content subscription received unexpected %s in %v", method, methods)
					}
				}
				if !containsAll(methods, "turn/started", "item/started", "item/delta", "item/completed", "items/saved", "turn/finished") {
					t.Fatalf("notification methods = %v", methods)
				}
			},
		},
		{
			name: "subscribe_result_precedes_notifications",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				submitText(t, client, conversation, "长回答")
				release := make(chan struct{})
				h.model.receive(t).reply <- serverModelResponse{
					chunks:  strings.Split(strings.Repeat("字", 3000), ""),
					release: release,
				}
				client.waitItems(t, conversation, conversation.RootSessionID, 1)
				// 在事件持续产生时登记订阅，检查响应先于首条通知到达。
				// 请求循环先入队响应再启动转发，writer 按入队顺序发送。
				close(release)
				response := client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				// 再提交一轮，读取订阅登记之后的通知。
				submitText(t, client, conversation, "再来")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				first := client.collectNotifications(t, func(clientMessage) bool { return true })[0]
				if first.sequence < response.sequence {
					t.Fatalf("notification %s arrived before the subscribe result", first.Method)
				}
			},
		},
		{
			name: "snapshot_mid_generation",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "天气怎么样")
				release := make(chan struct{})
				h.model.receive(t).reply <- serverModelResponse{
					chunks:  []string{"今天", "晴"},
					release: release,
				}
				client.collectNotifications(t, isMethod("item/delta"))

				late := h.dial(t)
				late.initialize(t)
				var snapshot subscribeSessionView
				late.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), &snapshot)
				if len(snapshot.StreamingItems) != 1 || itemText(snapshot.StreamingItems[0].Item) != "今天" {
					t.Fatalf("streaming items = %+v", snapshot.StreamingItems)
				}
				text := itemText(snapshot.StreamingItems[0].Item)
				close(release)
				var savedText string
				for _, message := range late.collectNotifications(t, isMethod("turn/finished")) {
					view := decodeNotification(t, message)
					switch message.Method {
					case "item/delta":
						if view.ItemIndex == snapshot.StreamingItems[0].ItemIndex {
							text += view.Delta.Text
						}
					case "items/saved":
						for _, logged := range view.Items {
							if logged.Item.Kind == defs.ItemMessage {
								savedText = itemText(logged.Item)
							}
						}
					}
				}
				if text != "今天晴" || savedText != "今天晴" {
					t.Fatalf("stream text = %q, saved = %q", text, savedText)
				}
			},
		},
		{
			name: "resume_after_disconnect",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "第一轮")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"一"}}
				client.collectNotifications(t, isMethod("turn/finished"))
				_ = client.conn.CloseNow()

				resumed := h.dial(t)
				resumed.initialize(t)
				var snapshot subscribeSessionView
				resumed.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), &snapshot)
				history := resumed.waitItems(t, conversation, conversation.RootSessionID, 2)
				if snapshot.LastSavedOrdinal != 2 || history[len(history)-1].Ordinal != snapshot.LastSavedOrdinal {
					t.Fatalf("resume point = %d, history tail = %d", snapshot.LastSavedOrdinal, history[len(history)-1].Ordinal)
				}
				submitText(t, resumed, conversation, "第二轮")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"二"}}
				var ordinals []storage.Ordinal
				for _, message := range resumed.collectNotifications(t, isMethod("turn/finished")) {
					for _, logged := range decodeNotification(t, message).Items {
						ordinals = append(ordinals, logged.Ordinal)
					}
				}
				if len(ordinals) != 2 || ordinals[0] != 3 || ordinals[1] != 4 {
					t.Fatalf("live ordinals = %v, want [3 4]", ordinals)
				}
			},
		},
		{
			name: "duplicate_subscription_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				target := sessionTarget(conversation, conversation.RootSessionID)
				client.callResult(t, "session/subscribe", target, nil)
				requireErrorCode(t, client.call(t, "session/subscribe", target), -32600, "already subscribed")
			},
		},
		{
			name: "unsubscribe_then_resubscribe",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				target := sessionTarget(conversation, conversation.RootSessionID)
				client.callResult(t, "session/subscribe", target, nil)
				unsubscribed := client.callResult(t, "session/unsubscribe", target, nil)
				closed := client.collectNotifications(t, isMethod("subscription/closed"))
				last := closed[len(closed)-1]
				if view := decodeNotification(t, last); !strings.Contains(view.Reason, "canceled") {
					t.Fatalf("close reason = %q", view.Reason)
				}
				// unsubscribe 等旧转发任务将通知入队后才返回；writer 按入队顺序发送，subscription/closed 先于退订响应到达。
				if last.sequence > unsubscribed.sequence {
					t.Fatalf("subscription/closed (#%d) arrived after the unsubscribe result (#%d)", last.sequence, unsubscribed.sequence)
				}
				// 重新订阅后保留新登记，同一目标再次订阅仍被拒绝。
				client.callResult(t, "session/subscribe", target, nil)
				requireErrorCode(t, client.call(t, "session/subscribe", target), -32600, "already subscribed")
				client.callResult(t, "session/unsubscribe", target, nil)
				client.callResult(t, "session/unsubscribe", target, nil)
			},
		},
		{
			name: "foreign_session_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				other := client.createConversation(t)
				requireErrorCode(t, client.call(t, "session/subscribe", sessionTarget(conversation, other.RootSessionID)), -32003, "not found")
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
			},
		},
		{
			// 对话订阅只推送完整 Session 运行信息和已保存的标题变化，启动、停止与 Turn 事件由内容订阅发送。
			name: "conversation_status_updated",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				var subscribed struct {
					Sessions []map[string]json.RawMessage `json:"sessions"`
				}
				client.callResult(t, "conversation/subscribe", map[string]any{"conversation_id": conversation.ID}, &subscribed)
				if len(subscribed.Sessions) != 1 || !hasKeys(subscribed.Sessions[0], "session", "state", "context", "usage") {
					t.Fatalf("sessions = %v", subscribed.Sessions)
				}
				submitText(t, client, conversation, "你好")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				notifications := client.collectNotifications(t, func(message clientMessage) bool {
					info := decodeNotification(t, message).Info
					return info["state"] == "idle" && info["last_turn_status"] == "completed"
				})
				titleCount := 0
				for _, message := range notifications {
					view := decodeNotification(t, message)
					if message.Method == "conversation/titleUpdated" {
						titleCount++
						if view.ConversationID != conversation.ID || view.SessionID != "" || view.Subscription != "conversation" || view.Title != "你好" {
							t.Fatalf("title notification = %s", message.Params)
						}
						continue
					}
					context, _ := view.Info["context"].(map[string]any)
					if message.Method != "session/statusUpdated" || view.Subscription != "conversation" || view.SessionID != conversation.RootSessionID {
						t.Fatalf("conversation subscription received %s %s", message.Method, message.Params)
					}
					if view.Info["state"] == nil || view.Info["usage"] == nil || context["source"] == nil {
						t.Fatalf("session/statusUpdated info = %v", view.Info)
					}
				}
				if titleCount != 1 {
					t.Fatalf("title notifications = %d, want 1", titleCount)
				}
				client.callResult(t, "conversation/unsubscribe", map[string]any{"conversation_id": conversation.ID}, nil)
			},
		},
	}
	// 2. 创建订阅并运行 Turn，检查订阅返回的内容、通知种类与目标、断线续传、退订和响应到达次序。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client, client.createConversation(t))
		})
	}
}

// ── 订阅测试夹具 ──

// subscribeSessionView 是 session/subscribe 的结果。
type subscribeSessionView struct {
	LastSavedOrdinal storage.Ordinal `json:"last_saved_ordinal"`
	StreamingItems   []struct {
		ItemIndex int        `json:"item_index"`
		Item      *defs.Item `json:"item"`
	} `json:"streaming_items"`
}

// notificationView 汇集各通知可能带的字段，测试按通知名读取需要的部分。
type notificationView struct {
	Title          string                `json:"title"`
	ConversationID defs.ConversationID   `json:"conversation_id"`
	SessionID      defs.SessionID        `json:"session_id"`
	Subscription   string                `json:"subscription"`
	TurnID         defs.TurnID           `json:"turn_id"`
	Status         defs.TurnStatus       `json:"status"`
	ItemIndex      int                   `json:"item_index"`
	Item           *defs.Item            `json:"item"`
	Delta          *agent.AgentItemDelta `json:"delta"`
	Items          []loggedItemView      `json:"items"`
	Reason         string                `json:"reason"`
	Info           map[string]any        `json:"info"`
	HookRun        *defs.HookRun         `json:"hook_run"`
}

// sessionTarget 创建定位对话内 Session 的请求字段。
func sessionTarget(conversation defs.Conversation, sessionID defs.SessionID) map[string]any {
	// 1. 填入对话 ID 和 Session ID。
	return map[string]any{"conversation_id": conversation.ID, "session_id": sessionID}
}

// submitText 通过协议向对话提交用户文本。
func submitText(t *testing.T, client *testClient, conversation defs.Conversation, text string) {
	t.Helper()
	// 1. 填入对话 ID 和文本 content，检查提交成功。
	client.callResult(t, "conversation/submitInput", map[string]any{
		"conversation_id": conversation.ID,
		"content":         textContent(text),
	}, nil)
}

// completeFirstRound 完成新对话首轮并等待消息数保存。
func completeFirstRound(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
	t.Helper()
	// 1. 提交用户文本并让模型回复，新对话随首条输入进入共享库和对话列表。
	submitText(t, client, conversation, "保存")
	h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
	// 2. 在 5 秒内轮询对话，消息数为 2 后返回。
	deadline := time.Now().Add(5 * time.Second)
	for {
		var read struct {
			Conversation defs.Conversation `json:"conversation"`
		}
		client.callResult(t, "conversation/read", map[string]any{"conversation_id": conversation.ID}, &read)
		if read.Conversation.MessageCount == 2 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("conversation = %+v, want message count 2 after the first round", read.Conversation)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// turnsPageView 是 session/turns/list 和 session/turns/get 的结果。
type turnsPageView struct {
	Turns      []defs.Turn                   `json:"turns"`
	NextCursor dao.RecordCursor[defs.TurnID] `json:"next_cursor"`
}

// getTurnIDs 按原顺序提取 Turn ID。
func getTurnIDs(turns []defs.Turn) []defs.TurnID {
	// 1. 逐项复制 TurnID 后返回切片。
	ids := make([]defs.TurnID, len(turns))
	for index, turn := range turns {
		ids[index] = turn.ID
	}
	return ids
}

// compactWhenIdle 等待根 Session 空闲后通过协议启动压缩。
func compactWhenIdle(t *testing.T, client *testClient, conversation defs.Conversation) defs.TurnID {
	t.Helper()
	// 1. 最多等待 5 秒，遇到 -32001 重试；成功解析非空 TurnID 并返回，其余错误结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		response := client.call(t, "conversation/compact", map[string]any{"conversation_id": conversation.ID})
		if response.Error == nil {
			var result struct {
				TurnID defs.TurnID `json:"turn_id"`
			}
			if err := json.Unmarshal(response.Result, &result); err != nil || result.TurnID == "" {
				t.Fatalf("conversation/compact result = %s, %v, want a turn_id", response.Result, err)
			}
			return result.TurnID
		}
		if response.Error.Code != -32001 || time.Now().After(deadline) {
			t.Fatalf("conversation/compact error = %+v", response.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// textContent 创建单条普通文本的 content 参数。
func textContent(text string) []map[string]any {
	// 1. 返回 text 类型及其正文。
	return []map[string]any{{"kind": "text", "text": map[string]any{"text": text}}}
}

// collectNotifications 收集通知直到指定条件成立。
func (c *testClient) collectNotifications(t *testing.T, match func(clientMessage) bool) []clientMessage {
	t.Helper()
	// 1. 最多读取 5 秒，保留全部通知并在匹配时返回，提前断开或超时则结束测试。
	var collected []clientMessage
	timeout := time.After(5 * time.Second)
	for {
		select {
		case message, open := <-c.notifications:
			if !open {
				t.Fatalf("connection closed after %d notifications", len(collected))
			}
			collected = append(collected, message)
			if match(message) {
				return collected
			}
		case <-timeout:
			t.Fatalf("notification did not arrive after %d notifications", len(collected))
		}
	}
}

// isMethod 创建匹配指定通知方法的条件。
func isMethod(method string) func(clientMessage) bool {
	// 1. 返回比较 Method 的匹配函数。
	return func(message clientMessage) bool { return message.Method == method }
}

// decodeNotification 解析测试需要的通知字段。
func decodeNotification(t *testing.T, message clientMessage) notificationView {
	t.Helper()
	// 1. 解码通知参数，失败则结束测试并返回字段视图。
	var view notificationView
	if err := json.Unmarshal(message.Params, &view); err != nil {
		t.Fatal(err)
	}
	return view
}

// hasKeys JSON 对象是否包含全部指定字段？
func hasKeys(object map[string]json.RawMessage, keys ...string) bool {
	// 1. 逐项查找字段，缺少任一项返回 false。
	for _, key := range keys {
		if _, found := object[key]; !found {
			return false
		}
	}
	return true
}

// containsAll 字符串列表是否包含全部目标值？
func containsAll(values []string, wants ...string) bool {
	// 1. 逐项查找目标值，缺少任一项返回 false。
	for _, want := range wants {
		if !slices.Contains(values, want) {
			return false
		}
	}
	return true
}

// itemsPageView 是 session/items/list 的结果；Items 保留每条 Item 的原始 JSON，用来核对一页的字节数。
type itemsPageView struct {
	Items      []json.RawMessage `json:"items"`
	NextCursor storage.Ordinal   `json:"next_cursor"`
}

// listItemsPage 读取根 Session 的一页日志并提取序号。
func (c *testClient) listItemsPage(t *testing.T, conversation defs.Conversation, cursor storage.Ordinal) (itemsPageView, []storage.Ordinal) {
	t.Helper()
	// 1. 从指定游标之后读取最多 100 条日志。
	var page itemsPageView
	c.callResult(t, "session/items/list", map[string]any{
		"conversation_id": conversation.ID,
		"session_id":      conversation.RootSessionID,
		"cursor":          cursor,
		"limit":           100,
	}, &page)
	// 2. 解析每条 Item 的日志序号，返回原始页面与序号列表。
	ordinals := make([]storage.Ordinal, len(page.Items))
	for index, raw := range page.Items {
		var logged loggedItemView
		if err := json.Unmarshal(raw, &logged); err != nil {
			t.Fatal(err)
		}
		ordinals[index] = logged.Ordinal
	}
	return page, ordinals
}

// getRawBytes 累计 JSON 片段的总字节数。
func getRawBytes(items []json.RawMessage) int {
	// 1. 累加各片段长度后返回。
	total := 0
	for _, raw := range items {
		total += len(raw)
	}
	return total
}

// itemText 返回测试消息首段正文。
func itemText(item *defs.Item) string {
	// 1. 读取第一个文本内容块。
	return item.Message.Content[0].Text.Text
}

// TestOpenVaalaHooks 检查 Hook 目录和运行开始、结束通知。
func TestOpenVaalaHooks(t *testing.T) {
	// 1. 准备 Prompt 与工具 Hook 定义及运行通知场景。
	newMatcher := func(pattern string) *hook.HookMatcher {
		matcher, err := hook.NewHookMatcher(pattern)
		if err != nil {
			t.Fatal(err)
		}
		return matcher
	}
	promptHook := &hook.HookDefinition{
		Key:          "go.yaml:UserPromptSubmit:0",
		Event:        defs.HookEventUserPromptSubmit,
		Matcher:      newMatcher(""),
		Command:      `printf '{"systemMessage":"已检查"}'`,
		Timeout:      10 * time.Second,
		SourcePath:   "/hooks/go.yaml",
		DisplayOrder: 1,
	}
	toolHook := &hook.HookDefinition{
		Key:          "go.yaml:PreToolUse:1",
		Event:        defs.HookEventPreToolUse,
		Matcher:      newMatcher("Bash|Read"),
		ScriptPath:   "/hooks/guard.sh",
		Args:         []string{"--strict"},
		Timeout:      90 * time.Second,
		SourcePath:   "/hooks/go.yaml",
		DisplayOrder: 2,
	}
	toolRunHook := &hook.HookDefinition{
		Key:          "go.yaml:PreToolUse:0",
		Event:        defs.HookEventPreToolUse,
		Matcher:      newMatcher("Bash"),
		Command:      `printf '{"systemMessage":"工具已检查"}'`,
		Timeout:      10 * time.Second,
		SourcePath:   "/hooks/go.yaml",
		DisplayOrder: 1,
	}
	tests := []struct {
		name  string
		hooks []*hook.HookDefinition
		run   func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation)
	}{
		{
			name:  "list_returns_configured_hooks",
			hooks: []*hook.HookDefinition{promptHook, toolHook},
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				response := client.callResult(t, "hook/list", nil, nil)
				var raw struct {
					Hooks []map[string]any `json:"hooks"`
				}
				if err := json.Unmarshal(response.Result, &raw); err != nil {
					t.Fatal(err)
				}
				wantKeys := []string{"key", "event", "handler", "timeout_seconds", "source_path", "display_order", "current_hash"}
				if len(raw.Hooks) != 2 {
					t.Fatalf("hook/list = %s, want 2 hooks", response.Result)
				}
				for index, fields := range raw.Hooks {
					for _, key := range wantKeys {
						if _, found := fields[key]; !found {
							t.Fatalf("hook %d is missing %q: %v", index, key, fields)
						}
					}
				}
				if _, found := raw.Hooks[0]["matcher"]; found {
					t.Fatalf("hook without matcher carries matcher: %v", raw.Hooks[0])
				}
				var result struct {
					Hooks []hook.HookInfo `json:"hooks"`
				}
				if err := json.Unmarshal(response.Result, &result); err != nil {
					t.Fatal(err)
				}
				if result.Hooks[0].CurrentHash == "" || result.Hooks[0].CurrentHash == result.Hooks[1].CurrentHash {
					t.Fatalf("current hashes = %q and %q, want two different non-empty hashes", result.Hooks[0].CurrentHash, result.Hooks[1].CurrentHash)
				}
				result.Hooks[0].CurrentHash, result.Hooks[1].CurrentHash = "", ""
				want := []hook.HookInfo{
					{
						Key:            "go.yaml:UserPromptSubmit:0",
						Event:          defs.HookEventUserPromptSubmit,
						Handler:        `printf '{"systemMessage":"已检查"}'`,
						TimeoutSeconds: 10,
						SourcePath:     "/hooks/go.yaml",
						DisplayOrder:   1,
					},
					{
						Key:            "go.yaml:PreToolUse:1",
						Event:          defs.HookEventPreToolUse,
						Matcher:        "Bash|Read",
						Handler:        "/hooks/guard.sh --strict",
						TimeoutSeconds: 90,
						SourcePath:     "/hooks/go.yaml",
						DisplayOrder:   2,
					},
				}
				if !reflect.DeepEqual(result.Hooks, want) {
					t.Fatalf("hooks = %+v, want %+v", result.Hooks, want)
				}
			},
		},
		{
			name: "list_without_hooks_is_empty_array",
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				response := client.callResult(t, "hook/list", nil, nil)
				if string(response.Result) != `{"hooks":[]}` {
					t.Fatalf("hook/list = %s, want {\"hooks\":[]}", response.Result)
				}
			},
		},
		{
			// UserPromptSubmit 的运行来自 Turn（SessionHookRunEvent）。
			name:  "prompt_run_notifies_started_then_completed",
			hooks: []*hook.HookDefinition{promptHook},
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "你好")
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				started, completed := collectHookRuns(t, client, conversation)
				requireHookRunPair(t, started, completed, promptHook, "已检查")
				if completed.CallID != "" {
					t.Fatalf("completed run call_id = %q, want none for a prompt hook", completed.CallID)
				}
			},
		},
		{
			// PreToolUse 的运行来自 Agent（SessionAgentEvent），带触发它的工具调用。
			name:  "tool_run_notifies_started_then_completed",
			hooks: []*hook.HookDefinition{toolRunHook},
			run: func(t *testing.T, h *serverHarness, client *testClient, conversation defs.Conversation) {
				client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
				submitText(t, client, conversation, "执行工具")
				h.model.receive(t).reply <- serverModelResponse{calls: []llmkit.ToolCall{{
					ID:        "call-hook",
					Name:      "bash",
					Arguments: `{"command":"echo hi"}`,
				}}}
				h.model.receive(t).reply <- serverModelResponse{chunks: []string{"好"}}
				started, completed := collectHookRuns(t, client, conversation)
				requireHookRunPair(t, started, completed, toolRunHook, "工具已检查")
				if completed.CallID != "call-hook" {
					t.Fatalf("completed run call_id = %q, want call-hook", completed.CallID)
				}
			},
		},
	}
	// 2. 配置各场景 Hook，检查目录字段及同一运行 ID 的开始、完成通知和工具 CallID。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := startTestServer(t)
			definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
			definitions.Hooks = tt.hooks
			if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
				t.Fatal(err)
			}
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client, client.createConversation(t))
		})
	}
}

// collectHookRuns 读取本轮唯一一组 Hook 开始和完成通知。
func collectHookRuns(t *testing.T, client *testClient, conversation defs.Conversation) (started, completed *defs.HookRun) {
	t.Helper()
	// 1. 收集到 turn/finished，检查 Hook 通知属于根 Session 和本轮 Turn。
	var turnID defs.TurnID
	var hookMethods []string
	var runs []*defs.HookRun
	for _, message := range client.collectNotifications(t, isMethod("turn/finished")) {
		view := decodeNotification(t, message)
		switch message.Method {
		case "turn/started":
			turnID = view.TurnID
		case "hook/started", "hook/completed":
			if view.ConversationID != conversation.ID || view.SessionID != conversation.RootSessionID || view.Subscription != "session" || view.TurnID != turnID {
				t.Fatalf("%s target = %s/%s/%s turn %s, want session %s/%s turn %s", message.Method, view.ConversationID, view.SessionID, view.Subscription, view.TurnID,
					conversation.ID, conversation.RootSessionID, turnID)
			}
			hookMethods = append(hookMethods, message.Method)
			runs = append(runs, view.HookRun)
		}
	}
	// 2. 检查顺序恰好是 hook/started、hook/completed，返回两份记录。
	if !reflect.DeepEqual(hookMethods, []string{"hook/started", "hook/completed"}) {
		t.Fatalf("hook notifications = %v, want hook/started then hook/completed", hookMethods)
	}
	return runs[0], runs[1]
}

// requireHookRunPair 检查 Hook 两次通知来自同一次运行。
func requireHookRunPair(t *testing.T, started, completed *defs.HookRun, definition *hook.HookDefinition, systemMessage string) {
	t.Helper()
	// 1. 检查 ID 相同，状态由 running 变为 completed。
	if started.ID == "" || started.ID != completed.ID || started.Status != defs.HookRunRunning || completed.Status != defs.HookRunCompleted {
		t.Fatalf("runs = %+v and %+v, want one run going from running to completed", started, completed)
	}
	// 2. 核对事件、Executor、来源、命令、顺序、输出和起止时间。
	if completed.Event != definition.Event || completed.ExecutorID != defs.LocalExecutorID || completed.SourcePath != definition.SourcePath ||
		completed.Handler != definition.Command || completed.DisplayOrder != definition.DisplayOrder || completed.SystemMessage != systemMessage ||
		completed.StartedAt == 0 || completed.CompletedAt < completed.StartedAt {
		t.Fatalf("completed run = %+v, want a completed %s run of %q with system message %q", completed, definition.Event, definition.Command, systemMessage)
	}
}

// TestOpenVaalaSetClientExecutor 检查客户端 MCP 登记、连接 ID 和连接失败状态。
func TestOpenVaalaSetClientExecutor(t *testing.T) {
	// 1. 列出客户端 MCP 登记、连接 ID 和连接失败状态的测试场景。
	tests := []struct {
		name string
		// isRecordOnly Runtime 是否只记录请求、不要求对话存在？否则请求也交给真实 Runtime。
		isRecordOnly bool
		run          func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime)
	}{
		{
			name:         "registers_servers_under_the_default_executor_id",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				response := client.call(t, "conversation/setClientExecutor", map[string]any{"conversation_id": "conv-1", "mcp_server_ids": []string{"a", "b"}})
				if response.Error != nil || string(response.Result) != "{}" {
					t.Fatalf("response = %s (error %+v), want {}", response.Result, response.Error)
				}
				request := rt.receive(t)
				var serverIDs []string
				for _, server := range request.Servers {
					if server.Transport == nil {
						t.Fatalf("server %q has no transport", server.ID)
					}
					serverIDs = append(serverIDs, server.ID)
				}
				if request.ConversationID != "conv-1" || request.ConnectionID == "" || request.ExecutorID != request.ConnectionID || !slices.Equal(serverIDs, []string{"a", "b"}) {
					t.Fatalf("request = %+v (servers %v), want conv-1 with executor ID defaulting to connection ID and servers [a b]", request, serverIDs)
				}
			},
		},
		{
			name:         "omitted_executor_id_removes_the_registered_executor",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				for _, params := range []map[string]any{
					{"conversation_id": "conv-1", "mcp_server_ids": []string{}},
					{"conversation_id": "conv-1"},
				} {
					client.callResult(t, "conversation/setClientExecutor", map[string]any{
						"conversation_id": "conv-1", "executor_id": "work-mac-acp",
						"description": "Work Mac", "mcp_server_ids": []string{"a"},
					}, nil)
					registration := rt.receive(t)
					if registration.ExecutorID != "work-mac-acp" || registration.Description != "Work Mac" {
						t.Fatalf("registration = %+v, want the supplied ID and description", registration)
					}
					client.callResult(t, "conversation/setClientExecutor", params, nil)
					removal := rt.receive(t)
					if removal.ExecutorID != registration.ExecutorID || removal.ConnectionID != registration.ConnectionID || len(removal.Servers) != 0 {
						t.Fatalf("removal = %+v, want to clear registration %+v", removal, registration)
					}
				}
				client.callResult(t, "conversation/setClientExecutor", map[string]any{"conversation_id": "conv-1"}, nil)
				select {
				case request := <-rt.requests:
					t.Fatalf("Runtime received %+v for an unregistered conversation", request)
				default:
				}
			},
		},
		{
			name:         "changing_or_removing_the_wrong_id_preserves_registration",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				method := "conversation/setClientExecutor"
				client.callResult(t, method, map[string]any{
					"conversation_id": "conv-1", "executor_id": "first", "mcp_server_ids": []string{"a"},
				}, nil)
				rt.receive(t)
				for _, serverIDs := range [][]string{{"a"}, {}} {
					response := client.call(t, method, map[string]any{
						"conversation_id": "conv-1", "executor_id": "second", "mcp_server_ids": serverIDs,
					})
					requireErrorCode(t, response, -32602, "first")
				}
				client.callResult(t, method, map[string]any{"conversation_id": "conv-1"}, nil)
				if removal := rt.receive(t); removal.ExecutorID != "first" || len(removal.Servers) != 0 {
					t.Fatalf("removal = %+v, want to clear first", removal)
				}
				client.callResult(t, method, map[string]any{
					"conversation_id": "conv-1", "executor_id": "second", "mcp_server_ids": []string{"a"},
				}, nil)
				if registration := rt.receive(t); registration.ExecutorID != "second" || len(registration.Servers) != 1 {
					t.Fatalf("registration = %+v, want second", registration)
				}
			},
		},
		{
			name: "rejected_executor_id_does_not_create_a_registration",
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				conv := client.createConversation(t)
				method := "conversation/setClientExecutor"
				for _, tt := range []struct{ id, wantMessage string }{
					{defs.LocalExecutorID, "conflicts with a static environment"},
					{defs.MemoryExecutorID, "is reserved"},
				} {
					response := client.call(t, method, map[string]any{
						"conversation_id": conv.ID, "executor_id": tt.id, "mcp_server_ids": []string{"fake"},
					})
					requireErrorCode(t, response, -32602, tt.wantMessage)
				}
				client.callResult(t, method, map[string]any{
					"conversation_id": conv.ID, "executor_id": "laptop", "mcp_server_ids": []string{"fake"},
				}, nil)
				client.waitClientMCPConnect(t, "fake")
			},
		},
		{
			name:         "connection_id_is_per_connection",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				other := h.dial(t)
				client.initialize(t)
				other.initialize(t)
				var connectionIDs []string
				for _, connection := range []*testClient{client, client, other} {
					connection.callResult(t, "conversation/setClientExecutor", map[string]any{"conversation_id": "conv-1", "mcp_server_ids": []string{"a"}}, nil)
					connectionIDs = append(connectionIDs, rt.receive(t).ConnectionID)
				}
				if connectionIDs[0] == "" || connectionIDs[0] != connectionIDs[1] || connectionIDs[0] == connectionIDs[2] {
					t.Fatalf("client ids = %v, want the same id on one connection and a different id on the other", connectionIDs)
				}
			},
		},
		{
			name:         "invalid_params",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				requireErrorCode(t, client.call(t, "conversation/setClientExecutor", map[string]any{"conversation_id": "conv-1", "mcp_server_ids": "a"}), -32602, "")
				select {
				case request := <-rt.requests:
					t.Fatalf("Runtime received %+v for invalid params", request)
				default:
				}
			},
		},
		{
			name:         "unregister_requires_conversation_id",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				response := client.call(t, "conversation/setClientExecutor", map[string]any{"mcp_server_ids": []string{}})
				requireErrorCode(t, response, -32602, "conversation_id is required")
			},
		},
		{
			name:         "unregister_unregistered_explicit_executor_is_idempotent",
			isRecordOnly: true,
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				client.callResult(t, "conversation/setClientExecutor", map[string]any{
					"conversation_id": "conv-1",
					"executor_id":     "work-mac-acp",
					"mcp_server_ids":  []string{},
				}, nil)
				request := rt.receive(t)
				if request.ExecutorID != "work-mac-acp" || len(request.Servers) != 0 {
					t.Fatalf("request = %+v, want removal for work-mac-acp", request)
				}
			},
		},
		{
			name: "conversation_not_open_is_a_runtime_error",
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				response := client.call(t, "conversation/setClientExecutor", map[string]any{"conversation_id": uuid.NewString(), "mcp_server_ids": []string{"fake"}})
				requireErrorCode(t, response, -32000, "conversation is not open")
			},
		},
		{
			name: "real_runtime_asks_the_client_to_connect",
			run: func(t *testing.T, h *serverHarness, client *testClient, rt *clientMCPRuntime) {
				client.initialize(t)
				conv := client.createConversation(t)
				client.callResult(t, "conversation/setClientExecutor", map[string]any{"conversation_id": conv.ID, "executor_id": "laptop", "mcp_server_ids": []string{"fake"}}, nil)
				connect := client.waitClientMCPConnect(t, "fake")
				// 客户端连不上：clientMCP/closed 带原因，连接状态是 failed 并记下原因。
				client.sendRaw(t, `{"method":"clientMCP/closed","params":{"stream_id":"`+connect.StreamID+`","error":"cannot start the server"}}`)
				server := client.waitClientMCPServer(t, conv.ID, "laptop", func(server conversation.MCPServerInfo) bool { return server.State == mcpclient.ConnectionStateFailed })
				if server.ServerID != "fake" || !strings.Contains(server.Error, "cannot start the server") {
					t.Fatalf("client MCP server = %+v, want fake failed with the client's reason", server)
				}
				client.callResult(t, "conversation/setClientExecutor", map[string]any{"conversation_id": conv.ID, "mcp_server_ids": []string{}}, nil)
				var servers listedMCPServers
				client.callResult(t, "mcpServer/list", map[string]any{"conversation_id": conv.ID}, &servers)
				for _, server := range servers.Servers {
					if server.ExecutorID == "laptop" {
						t.Fatalf("mcpServer/list = %+v, want no client entries after clearing the registration", servers.Servers)
					}
				}
			},
		},
	}
	// 2. 通过真实连接检查登记、注销、参数错误和客户端 MCP 连接失败状态。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &clientMCPRuntime{
				isRecordOnly: tt.isRecordOnly,
				requests:     make(chan *runtime.SetClientExecutorRequest, 16),
			}
			h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
				rt.Runtime = opt.Runtime
				opt.Runtime = rt
			})
			tt.run(t, h, h.dial(t), rt)
		})
	}
}

// clientMCPRuntime 是测试用的 Runtime：SetClientExecutor 把收到的请求按到达顺序记进 requests，其余方法直接使用真实 Runtime。
type clientMCPRuntime struct {
	runtime.Runtime
	// isRecordOnly 是否只记录请求、不要求对话存在？为 false 时请求也交给真实 Runtime。
	isRecordOnly bool
	// removeErr 是只记录时，移除登记（Servers 为空）的请求返回的错误。
	removeErr error
	requests  chan *runtime.SetClientExecutorRequest
}

// SetClientExecutor 记录客户端 MCP 请求，按测试配置决定是否交给真实 Runtime。
func (r *clientMCPRuntime) SetClientExecutor(ctx context.Context, request *runtime.SetClientExecutorRequest) error {
	// 1. 将请求写入记录通道。
	r.requests <- request
	// 2. 只记录模式下返回预设移除错误或成功，其余交给真实 Runtime。
	if r.isRecordOnly {
		if len(request.Servers) == 0 {
			return r.removeErr
		}
		return nil
	}
	return r.Runtime.SetClientExecutor(ctx, request)
}

// receive 按到达顺序读取下一条客户端 MCP 登记请求。
func (r *clientMCPRuntime) receive(t *testing.T) *runtime.SetClientExecutorRequest {
	t.Helper()
	// 1. 最多等待 5 秒，收到请求后返回，超时则结束测试。
	select {
	case request := <-r.requests:
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("SetClientExecutor did not reach the Runtime")
		return nil
	}
}

// clientMCPConnectParams 是 serve 发来的 clientMCP/connect 的参数。
type clientMCPConnectParams struct {
	StreamID string `json:"stream_id"`
	ServerID string `json:"server_id"`
}

// waitClientMCPConnect 等到客户端 MCP 连接通知并检查 server ID。
func (c *testClient) waitClientMCPConnect(t *testing.T, serverID string) clientMCPConnectParams {
	t.Helper()
	// 1. 读取到 clientMCP/connect，解析并检查 stream_id 非空且 server_id 匹配。
	notifications := c.collectNotifications(t, isMethod("clientMCP/connect"))
	var params clientMCPConnectParams
	if err := json.Unmarshal(notifications[len(notifications)-1].Params, &params); err != nil {
		t.Fatal(err)
	}
	if params.StreamID == "" || params.ServerID != serverID {
		t.Fatalf("clientMCP/connect params = %+v, want a stream_id for server %q", params, serverID)
	}
	return params
}

// listedMCPServers 是 mcpServer/list 的结果。
type listedMCPServers struct {
	Servers []conversation.MCPServerInfo `json:"servers"`
}

// waitClientMCPServer 等待客户端 MCP 连接条目满足指定条件。
func (c *testClient) waitClientMCPServer(t *testing.T, conversationID defs.ConversationID, executorID string, match func(conversation.MCPServerInfo) bool) conversation.MCPServerInfo {
	t.Helper()
	// 1. 在 5 秒内轮询 mcpServer/list，筛选 client Executor 的匹配条目并返回，超时则结束测试。
	deadline := time.Now().Add(5 * time.Second)
	for {
		var servers listedMCPServers
		c.callResult(t, "mcpServer/list", map[string]any{"conversation_id": conversationID}, &servers)
		for _, server := range servers.Servers {
			if server.ExecutorID == executorID && match(server) {
				return server
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("mcpServer/list = %+v, want a matching client entry", servers.Servers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestOpenVaalaRunningConversations 检查真实连接上的运行集合订阅和退订顺序。
func TestOpenVaalaRunningConversations(t *testing.T) {
	// 1. 分别检查完整集合推送、主动退订、重复订阅和无订阅连接。
	for _, scenario := range []string{"updates", "unsubscribe", "duplicate", "invalid_params", "not_subscribed"} {
		t.Run(scenario, func(t *testing.T) {
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			actor := h.dial(t)
			actor.initialize(t)
			conv := actor.createConversation(t)
			if scenario == "invalid_params" {
				requireErrorCode(t, client.call(t, "conversation/running/subscribe", []string{"wrong"}), -32602, "")
				return
			}
			var response clientMessage
			if scenario != "not_subscribed" {
				response = client.callResult(t, "conversation/running/subscribe", map[string]any{}, nil)
				if string(response.Result) != `{"conversation_ids":[]}` {
					t.Fatalf("initial = %s", response.Result)
				}
			}
			if scenario == "duplicate" {
				requireErrorCode(t, client.call(t, "conversation/running/subscribe", map[string]any{}), -32600, "already subscribed")
				return
			}
			// 2. 另一连接启动对话，本连接无需打开或订阅历史即可看到运行集合。
			submitText(t, actor, conv, "工作")
			request := h.model.receive(t)
			if scenario == "not_subscribed" {
				request.reply <- serverModelResponse{chunks: []string{"结束"}}
				select {
				case message := <-client.notifications:
					t.Fatalf("unsolicited notification = %+v", message)
				case <-time.After(100 * time.Millisecond):
				}
				return
			}
			messages := client.collectNotifications(t, func(message clientMessage) bool {
				var running runtime.RunningConversations
				return message.Method == "conversation/runningChanged" && json.Unmarshal(message.Params, &running) == nil && slices.Equal(running.ConversationIDs, []defs.ConversationID{conv.ID})
			})
			started := messages[len(messages)-1]
			var running runtime.RunningConversations
			if err := json.Unmarshal(started.Params, &running); err != nil || !slices.Equal(running.ConversationIDs, []defs.ConversationID{conv.ID}) || started.sequence <= response.sequence {
				t.Fatalf("running = %s (#%d), response #%d, %v", started.Params, started.sequence, response.sequence, err)
			}
			if scenario == "unsubscribe" {
				unsubscribed := client.callResult(t, "conversation/running/unsubscribe", map[string]any{}, nil)
				request.reply <- serverModelResponse{chunks: []string{"结束"}}
				deadline := time.After(100 * time.Millisecond)
				for checking := true; checking; {
					select {
					case message := <-client.notifications:
						if message.sequence > unsubscribed.sequence || message.Method == "conversation/runningClosed" {
							t.Fatalf("notification after unsubscribe = %+v", message)
						}
					case <-deadline:
						checking = false
					}
				}
				client.callResult(t, "conversation/running/subscribe", map[string]any{}, nil)
				return
			}
			// 3. Turn 结束后收到精确空集合，集合不带历史终态。
			request.reply <- serverModelResponse{chunks: []string{"结束"}}
			messages = client.collectNotifications(t, func(message clientMessage) bool {
				return message.Method == "conversation/runningChanged" && string(message.Params) == `{"conversation_ids":[]}`
			})
			for _, message := range messages {
				var params map[string]json.RawMessage
				if err := json.Unmarshal(message.Params, &params); err != nil || len(params) != 1 {
					t.Fatalf("unexpected fields = %s", message.Params)
				}
			}
		})
	}
}

// TestOpenVaalaRunningConversationsClosed 检查 Runtime 停止时运行集合订阅和终端列表订阅的关闭通知，以及再次订阅的错误。
func TestOpenVaalaRunningConversationsClosed(t *testing.T) {
	// 1. 分别对两种全局订阅，在订阅前和订阅后停止真实 Runtime。
	for _, tt := range []struct {
		name            string
		subscribeMethod string
		closedMethod    string
	}{
		{"running_conversations", "conversation/running/subscribe", "conversation/runningClosed"},
		{"terminals", "terminal/subscribe", "terminal/listClosed"},
	} {
		for _, subscribed := range []bool{false, true} {
			t.Run(tt.name+"/"+strconv.FormatBool(subscribed), func(t *testing.T) {
				store, model := openServerStore(t), newServerModel(t)
				rt, err := runtime.NewRuntime(newTestRuntimeOpt(store, model, t.TempDir()))
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					_ = rt.Run(ctx)
				}()
				t.Cleanup(func() {
					cancel()
					<-done
				})
				h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.Runtime = rt })
				client := h.dial(t)
				client.initialize(t)
				if subscribed {
					client.callResult(t, tt.subscribeMethod, map[string]any{}, nil)
				}
				// 2. 停止 Runtime，已有订阅收到只带原因的关闭通知。
				cancel()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("Runtime did not stop")
				}
				if subscribed {
					messages := client.collectNotifications(t, isMethod(tt.closedMethod))
					closed := messages[len(messages)-1]
					var params map[string]string
					if err := json.Unmarshal(closed.Params, &params); err != nil || len(params) != 1 || params["reason"] == "" {
						t.Fatalf("closed params = %s, %v", closed.Params, err)
					}
					select {
					case message := <-client.notifications:
						t.Fatalf("event after closed = %+v", message)
					case <-time.After(50 * time.Millisecond):
					}
				}
				// 3. 旧登记已移除，再次订阅返回 Runtime 错误，而非重复订阅。
				requireErrorCode(t, client.call(t, tt.subscribeMethod, map[string]any{}), -32000, "runtime has stopped")
			})
		}
	}
}

// TestOpenVaalaPendingInputs 检查独立连接通过订阅与原子撤回操作共享同一待处理列表。
func TestOpenVaalaPendingInputs(t *testing.T) {
	// 1. 分别检查取回完整内容和永久撤回。
	for _, returnContent := range []bool{true, false} {
		t.Run(strconv.FormatBool(returnContent), func(t *testing.T) {
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			conversation := client.createConversation(t)
			client.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), nil)
			submitText(t, client, conversation, "first")
			h.model.receive(t)
			started := client.collectNotifications(t, isMethod("turn/started"))
			turnID := decodeNotification(t, started[len(started)-1]).TurnID
			content := []*defs.Content{
				{Kind: defs.ContentText, Text: &defs.TextContent{Text: "  " + strings.Repeat("字", 205)}},
				{Kind: defs.ContentText, Text: &defs.TextContent{Text: "context-only", IsContext: true}},
				{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,a", Alt: "one"}},
				{Kind: defs.ContentText, Text: &defs.TextContent{Text: " trailing"}},
				{Kind: defs.ContentImage, Image: &defs.ImageContent{DataURL: "data:image/png;base64,b", Alt: "two"}},
			}
			var submitted runtimeprotocol.SubmitInputResult
			client.callResult(t, "conversation/submitInput", &runtimeprotocol.SubmitInputParams{ConversationID: conversation.ID, Content: content}, &submitted)
			client.collectNotifications(t, func(message clientMessage) bool {
				if message.Method != "session/pendingInputsUpdated" {
					return false
				}
				var params runtimeprotocol.SessionPendingInputsUpdatedParams
				if err := json.Unmarshal(message.Params, &params); err != nil {
					t.Fatal(err)
				}
				return len(params.PendingInputs.Inputs) == 1
			})
			// 2. 新连接直接订阅读到轻量列表，不依赖原连接的提交记录。
			late := h.dial(t)
			late.initialize(t)
			var snapshot runtimeprotocol.SubscribeSessionResult
			response := late.callResult(t, "session/subscribe", sessionTarget(conversation, conversation.RootSessionID), &snapshot)
			if len(snapshot.PendingInputs.Inputs) != 1 || snapshot.PendingInputs.SteerTurnID != turnID {
				t.Fatalf("snapshot = %+v", snapshot.PendingInputs)
			}
			pending := snapshot.PendingInputs.Inputs[0]
			if pending.ItemID != submitted.ItemID || pending.ImageCount != 2 || len([]rune(pending.Preview)) != 200 || !strings.HasSuffix(pending.Preview, "…") {
				t.Fatalf("pending = %+v", pending)
			}
			if strings.Contains(string(response.Result), "data:image") || strings.Contains(string(response.Result), "context-only") {
				t.Fatal("snapshot contains attachments")
			}
			// 3. 新连接取回或撤回；原连接收到删除列表，已移除输入再操作返回业务错误。
			var withdrawn runtimeprotocol.WithdrawInputResult
			withdrawResponse := late.callResult(t, "conversation/withdrawInput", &runtimeprotocol.WithdrawInputParams{ConversationID: conversation.ID, ItemID: submitted.ItemID, ReturnContent: returnContent}, &withdrawn)
			if returnContent {
				if !reflect.DeepEqual(withdrawn.Content, content) {
					t.Fatalf("content = %+v", withdrawn.Content)
				}
			} else if string(withdrawResponse.Result) != "{}" {
				t.Fatalf("withdraw response = %s", withdrawResponse.Result)
			}
			deleted := client.collectNotifications(t, isMethod("session/pendingInputsUpdated"))
			var deletion runtimeprotocol.SessionPendingInputsUpdatedParams
			if err := json.Unmarshal(deleted[len(deleted)-1].Params, &deletion); err != nil {
				t.Fatal(err)
			}
			if deletion.PendingInputs.Inputs == nil || len(deletion.PendingInputs.Inputs) != 0 || deletion.PendingInputs.SteerTurnID != turnID {
				t.Fatalf("deletion = %+v", deletion)
			}
			for _, method := range []string{"conversation/steerInput", "conversation/interruptTurnWithInput", "conversation/withdrawInput"} {
				requireErrorCode(t, late.call(t, method, map[string]any{"conversation_id": conversation.ID, "item_id": submitted.ItemID, "turn_id": turnID}), -32000, "input is no longer pending")
				requireErrorCode(t, late.call(t, method, map[string]any{}), -32602, "required")
			}
		})
	}
}

// TestOpenVaalaTerminal 检查终端的打开、接入、输入输出、尺寸、重置和退出，以及连接断开后 shell 继续运行。
func TestOpenVaalaTerminal(t *testing.T) {
	// 1. 列出终端各场景：每个场景在一条已初始化的连接和 serve 默认目录上运行。
	tests := []struct {
		name string
		run  func(t *testing.T, h *serverHarness, client *testClient)
	}{
		{
			name: "input_reaches_shell_and_close_sends_exited",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"rows": 24, "cols": 80})
				if terminal.ExecutorID != defs.LocalExecutorID || terminal.Directory != h.defaultDirectory {
					t.Fatalf("terminal = %+v, want local executor in %s", terminal, h.defaultDirectory)
				}
				client.writeTerminal(t, terminal.TerminalID, "echo hi-$((20+22))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "hi-42")
				client.callResult(t, "terminal/close", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				if exited := client.waitTerminalExited(t, terminal.TerminalID); exited.Error != "" {
					t.Fatalf("exited = %+v, want no error", exited)
				}
			},
		},
		{
			name: "relative_directory_is_resolved",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				directory := filepath.Join(h.defaultDirectory, "sub")
				if err := os.Mkdir(directory, 0o700); err != nil {
					t.Fatal(err)
				}
				terminal := openTerminal(t, client, map[string]any{"directory": "sub"})
				if terminal.Directory != directory {
					t.Fatalf("directory = %q, want %q", terminal.Directory, directory)
				}
				client.writeTerminal(t, terminal.TerminalID, "echo cwd=$(pwd -P)\n")
				resolved, err := filepath.EvalSymlinks(directory)
				if err != nil {
					t.Fatal(err)
				}
				client.waitTerminalOutput(t, terminal.TerminalID, "cwd="+regexp.QuoteMeta(resolved))
			},
		},
		{
			name: "resize_notification_changes_terminal_size",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"rows": 24, "cols": 80})
				client.sendNotification(t, "terminal/resize", map[string]any{"terminal_id": terminal.TerminalID, "rows": 30, "cols": 100})
				client.writeTerminal(t, terminal.TerminalID, "echo size=$(stty size)\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "size=30 100")
			},
		},
		{
			name: "client_environment_reaches_shell",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"environment": []string{"PATH=" + os.Getenv("PATH"), "OVTERM_TEST=abc"}})
				client.writeTerminal(t, terminal.TerminalID, "echo $OVTERM_TEST-ok $TERM $COLORTERM\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "abc-ok xterm-256color truecolor")
			},
		},
		{
			name: "unusable_shell_falls_back_and_home_is_set",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"environment": []string{"PATH=" + os.Getenv("PATH"), "SHELL=/nonexistent/shell"}})
				client.writeTerminal(t, terminal.TerminalID, "printf 'ok-%s home=%s\\n' 42 $HOME\n")
				client.waitTerminalOutput(t, terminal.TerminalID, `ok-42 home=/\S+`)
			},
		},
		{
			name: "shell_exit_sends_exited_with_code",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "exit 3\n")
				if exited := client.waitTerminalExited(t, terminal.TerminalID); exited.ExitCode != 3 || exited.Error != "" {
					t.Fatalf("exited = %+v, want code 3", exited)
				}
				// 终端结束后移除：再关闭成功，再输入被丢弃。
				client.callResult(t, "terminal/close", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo late\n")
			},
		},
		{
			// shell 开了作业控制，sleep 在自己的进程组里仍持有 PTY：terminal/close 也要在约 1 秒内成功，不等到 5 秒的上限。
			name: "close_with_background_job",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				startBackgroundJob(t, client, terminal.TerminalID)
				startedAt := time.Now()
				client.callResult(t, "terminal/close", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				client.waitTerminalExited(t, terminal.TerminalID)
				if elapsed := time.Since(startedAt); elapsed > 3*time.Second {
					t.Fatalf("close with a background job took %v, want well under the 5s close limit", elapsed)
				}
			},
		},
		{
			// shell 自己退出时后台作业仍持有 PTY：terminal/exited 也在约 1 秒内到达。
			name: "exit_with_background_job",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				startBackgroundJob(t, client, terminal.TerminalID)
				startedAt := time.Now()
				client.writeTerminal(t, terminal.TerminalID, "exit\n")
				client.waitTerminalExited(t, terminal.TerminalID)
				if elapsed := time.Since(startedAt); elapsed > 3*time.Second {
					t.Fatalf("exit with a background job took %v, want the terminal to end within about 1s", elapsed)
				}
			},
		},
		{
			name: "close_unknown_terminal_succeeds",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				client.callResult(t, "terminal/close", map[string]any{"terminal_id": "gone"}, nil)
			},
		},
		{
			name: "virtual_executor_is_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "terminal/open", map[string]any{"executor_id": "a"}), -32000, "does not support interactive commands")
			},
		},
		{
			name: "unknown_executor_is_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "terminal/open", map[string]any{"executor_id": "gone"}), -32602, `unknown executor "gone"`)
			},
		},
		{
			name: "missing_directory_is_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "terminal/open", map[string]any{"directory": "missing"}), -32602, "not a directory")
			},
		},
		{
			// 连接断开只取消接入：shell 继续运行，断线期间的输出由新连接从 0 补齐。
			name: "disconnect_keeps_shell",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo pid=$$; while [ ! -e released ]; do sleep 0.05; done; echo woke-$((6*7))\n")
				match := client.waitTerminalOutput(t, terminal.TerminalID, `pid=(\d+)`)
				pid, err := strconv.Atoi(match[1])
				if err != nil {
					t.Fatal(err)
				}
				_ = client.conn.CloseNow()
				// 放行 shell，并等输出已经产生在 serve 里，再让新连接接入。
				if err := os.WriteFile(filepath.Join(h.defaultDirectory, "released"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				held, err := h.runtime.GetTerminal(t.Context(), terminal.TerminalID)
				if err != nil {
					t.Fatal(err)
				}
				for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
					output, err := held.ReadOutput(t.Context(), 0, 0)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(output.Text, "woke-42") {
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("shell output = %q, want woke-42 after the connection closed", output.Text)
					}
				}
				if err := syscall.Kill(pid, 0); err != nil {
					t.Fatalf("shell %d is not running after the connection closed: %v", pid, err)
				}
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				other.waitTerminalOutput(t, terminal.TerminalID, "woke-42")
				other.writeTerminal(t, terminal.TerminalID, "echo still-$((6*7))\n")
				other.waitTerminalOutput(t, terminal.TerminalID, "still-42")
			},
		},
		{
			name: "attach_unknown_terminal",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "terminal/attach", map[string]any{"terminal_id": "gone", "cursor": 0}), -32004, "terminal not found")
			},
		},
		{
			name: "attach_beyond_latest_output_is_rejected",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				requireErrorCode(t, client.call(t, "terminal/attach", map[string]any{"terminal_id": terminal.TerminalID, "cursor": 1 << 40}), -32000, "is after the latest output")
			},
		},
		{
			name: "attach_to_finished_terminal",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo done-$((6*7)); exit 7\n")
				if exited := client.waitTerminalExited(t, terminal.TerminalID); exited.ExitCode != 7 {
					t.Fatalf("exited = %+v, want code 7", exited)
				}
				attachTerminal(t, client, terminal.TerminalID, 0)
				data, outputs, exited := client.collectTerminalUntilExited(t, terminal.TerminalID)
				if !bytes.Contains(data, []byte("done-42\r\n")) || outputs[len(outputs)-1].HasMore || exited.ExitCode != 7 || exited.Error != "" {
					t.Fatalf("replay = %q, outputs = %+v, exited = %+v, want done-42 with no more output and exit code 7", data, outputs, exited)
				}
			},
		},
		{
			// 光标已经是最新位置时，第一批输出仍然发出：data 为空、has_more 为 false，之后的新输出 has_more 也是 false。
			name: "attach_first_output_may_be_empty",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo ready-$((6*7)); read\n")
				_, outputs := client.collectTerminalStream(t, terminal.TerminalID, func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(data, []byte("ready-42\r\n"))
				})
				cursor := outputs[len(outputs)-1].NextCursor
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, cursor)
				_, firstOutputs := other.collectTerminalStream(t, terminal.TerminalID, func([]byte, runtimeprotocol.TerminalOutputParams) bool { return true })
				if first := firstOutputs[0]; len(first.Data) != 0 || first.HasMore || first.NextCursor != cursor || first.Truncated {
					t.Fatalf("first output = %+v, want empty data at cursor %d with no more output", first, cursor)
				}
				client.writeTerminal(t, terminal.TerminalID, "\n")
				_, later := other.collectTerminalStream(t, terminal.TerminalID, func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool { return len(data) > 0 })
				if last := later[len(later)-1]; last.HasMore {
					t.Fatalf("output after attach = %+v, want has_more false", last)
				}
			},
		},
		{
			// 输出超过一页（64 KiB）时分页回放：除最后一页外 has_more 都是 true，最后一页是 false。
			name: "attach_pages_report_has_more",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "seq 1 40000; echo done-$((6*7))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, `done-42\r\n`)
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				_, outputs := other.collectTerminalStream(t, terminal.TerminalID, func(_ []byte, last runtimeprotocol.TerminalOutputParams) bool { return !last.HasMore })
				if len(outputs) < 2 {
					t.Fatalf("replay pages = %d, want 40000 numbers to span more than one page", len(outputs))
				}
				for index, page := range outputs[:len(outputs)-1] {
					if !page.HasMore {
						t.Fatalf("page %d of %d has_more = false, want true before the last page", index, len(outputs))
					}
				}
				if outputs[len(outputs)-1].HasMore {
					t.Fatal("last page has_more = true, want false")
				}
			},
		},
		{
			name: "attach_returns_pty_size",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"rows": 24, "cols": 80})
				client.sendNotification(t, "terminal/resize", map[string]any{"terminal_id": terminal.TerminalID, "rows": 30, "cols": 100})
				client.writeTerminal(t, terminal.TerminalID, "echo size=$(stty size)\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "size=30 100")
				other := dialInitialized(t, h)
				attached := attachTerminal(t, other, terminal.TerminalID, 0)
				want := runtimeprotocol.TerminalAttachResult{ExecutorID: defs.LocalExecutorID, Directory: h.defaultDirectory, Rows: 30, Cols: 100}
				if attached != want {
					t.Fatalf("attach result = %+v, want %+v", attached, want)
				}
			},
		},
		{
			// yes 一直在输出：回放不会因为输出源源不断而结束不了，接入的连接也能用 Ctrl+C 停住它。
			name: "attach_while_output_keeps_flowing",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "yes\n")
				client.collectTerminalStream(t, terminal.TerminalID, func(data []byte, last runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(last.Data, []byte("y\r\ny\r\ny\r\n"))
				})
				_ = client.conn.CloseNow()
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				other.collectTerminalStream(t, terminal.TerminalID, func(_ []byte, last runtimeprotocol.TerminalOutputParams) bool { return !last.HasMore })
				other.writeTerminal(t, terminal.TerminalID, "\x03")
				other.writeTerminal(t, terminal.TerminalID, "echo stopped-$((6*7))\n")
				marker := []byte("stopped-42\r\n")
				other.collectTerminalStream(t, terminal.TerminalID, func(data []byte, last runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(data[max(0, len(data)-len(last.Data)-len(marker)):], marker)
				})
				if after := other.drainTerminalOutput(t, terminal.TerminalID, 300*time.Millisecond); bytes.Contains(after, []byte("y\r\ny\r\n")) {
					t.Fatalf("output after Ctrl+C = %q, want yes stopped", after[:min(len(after), 64)])
				}
			},
		},
		{
			// 输出是二进制流：非 UTF-8 的随机字节经实时转发和从 0 回放都原样到达（stty -opost 关掉 PTY 的换行转换，才能和文件逐字节对照）。
			name: "binary_output_round_trips",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "head -c 4096 /dev/urandom > rand.bin; echo made-$((6*7))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "made-42")
				want, err := os.ReadFile(filepath.Join(h.defaultDirectory, "rand.bin"))
				if err != nil || len(want) != 4096 {
					t.Fatalf("rand.bin = %d bytes, %v, want 4096 bytes", len(want), err)
				}
				client.writeTerminal(t, terminal.TerminalID, "stty -opost; printf 'BEGIN-MARK''-7f3a'; cat rand.bin; printf 'END-MARK''-7f3a'; stty opost\n")
				endMarker := []byte("END-MARK-7f3a")
				hasEnd := func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool { return bytes.Contains(data, endMarker) }
				live, _ := client.collectTerminalStream(t, terminal.TerminalID, hasEnd)
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				replayed, _ := other.collectTerminalStream(t, terminal.TerminalID, hasEnd)
				for name, stream := range map[string][]byte{"live": live, "replayed": replayed} {
					begin := bytes.Index(stream, []byte("BEGIN-MARK-7f3a"))
					end := bytes.Index(stream, endMarker)
					if begin < 0 || end < begin || !bytes.Equal(stream[begin+len("BEGIN-MARK-7f3a"):end], want) {
						t.Fatalf("%s stream does not carry rand.bin unchanged (begin %d, end %d, %d bytes)", name, begin, end, len(stream))
					}
				}
			},
		},
		{
			name: "two_connections_receive_output",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				client.writeTerminal(t, terminal.TerminalID, "echo both-$((6*7))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "both-42")
				other.waitTerminalOutput(t, terminal.TerminalID, "both-42")
			},
		},
		{
			// 谁最后打字就用谁的窗口尺寸：输入前先把 PTY 改成这条连接最新的尺寸；打开者没发过 resize 时用打开时的尺寸。
			name: "typing_switches_size",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, map[string]any{"rows": 24, "cols": 80})
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				other.sendNotification(t, "terminal/resize", map[string]any{"terminal_id": terminal.TerminalID, "rows": 40, "cols": 120})
				other.writeTerminal(t, terminal.TerminalID, "echo size=$(stty size)\n")
				other.waitTerminalOutput(t, terminal.TerminalID, "size=40 120")
				client.writeTerminal(t, terminal.TerminalID, "echo size=$(stty size)\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "size=24 80")
			},
		},
		{
			// 前台程序不读输入，PTY 缓冲写满后写入卡住；这条连接的其他请求照常响应，也能关掉终端。
			name: "stuck_write_keeps_requests_flowing",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo sleeping-$((6*7)); sleep 60\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "sleeping-42")
				client.writeTerminal(t, terminal.TerminalID, strings.Repeat("x\n", 128<<10))
				client.callResult(t, "conversation/list", map[string]any{}, nil)
				client.callResult(t, "terminal/close", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				client.waitTerminalExited(t, terminal.TerminalID)
			},
		},
		{
			name: "close_from_other_connection",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				other.callResult(t, "terminal/close", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				for name, attached := range map[string]*testClient{"opener": client, "other": other} {
					if exited := attached.waitTerminalExited(t, terminal.TerminalID); exited.Error != "" {
						t.Fatalf("%s exited = %+v, want no error", name, exited)
					}
				}
			},
		},
		{
			// 重置后所有接入的连接都收到清屏序列；新连接从 0 接入只读到它和之后的输出。
			name: "reset_clears_for_all",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				other := dialInitialized(t, h)
				attachTerminal(t, other, terminal.TerminalID, 0)
				client.writeTerminal(t, terminal.TerminalID, "echo before-$((6*7))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "before-42")
				other.waitTerminalOutput(t, terminal.TerminalID, "before-42")
				client.callResult(t, "terminal/reset", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				hasClear := func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(data, []byte(terminalClearSequence))
				}
				client.collectTerminalStream(t, terminal.TerminalID, hasClear)
				other.collectTerminalStream(t, terminal.TerminalID, hasClear)
				fresh := dialInitialized(t, h)
				attachTerminal(t, fresh, terminal.TerminalID, 0)
				client.writeTerminal(t, terminal.TerminalID, "echo after-$((6*7))\n")
				data, _ := fresh.collectTerminalStream(t, terminal.TerminalID, func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(data, []byte("after-42\r\n"))
				})
				if !bytes.HasPrefix(data, []byte(terminalClearSequence)) || bytes.Contains(data, []byte("before-42")) {
					t.Fatalf("replay after reset = %q, want it to start with the clear sequence and drop earlier output", data)
				}
			},
		},
		{
			// 重置前的位置已经被丢弃，但这不算溢出截断：收到清屏序列，truncated 为 false。
			name: "reset_with_old_cursor",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo before-$((6*7))\n")
				client.waitTerminalOutput(t, terminal.TerminalID, "before-42")
				client.callResult(t, "terminal/reset", map[string]any{"terminal_id": terminal.TerminalID}, nil)
				behind := dialInitialized(t, h)
				attachTerminal(t, behind, terminal.TerminalID, 1)
				_, outputs := behind.collectTerminalStream(t, terminal.TerminalID, func([]byte, runtimeprotocol.TerminalOutputParams) bool { return true })
				if first := outputs[0]; !bytes.HasPrefix(first.Data, []byte(terminalClearSequence)) || first.Truncated || bytes.Contains(first.Data, []byte("before-42")) {
					t.Fatalf("first output = %+v, want the clear sequence with truncated false", first)
				}
			},
		},
		{
			name: "reset_unknown_terminal",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				requireErrorCode(t, client.call(t, "terminal/reset", map[string]any{"terminal_id": "gone"}), -32004, "terminal not found")
			},
		},
		{
			name: "subscribe_lists_terminals",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				response := client.callResult(t, "terminal/subscribe", map[string]any{}, nil)
				if string(response.Result) != `{"terminals":[]}` {
					t.Fatalf("initial list = %s, want an empty list", response.Result)
				}
				requireErrorCode(t, client.call(t, "terminal/subscribe", map[string]any{}), -32600, "already subscribed")
				conversation := client.createConversation(t)
				terminal := openTerminal(t, client, map[string]any{"conversation_id": conversation.ID})
				opened := client.waitTerminalList(t, func(list runtimeprotocol.TerminalListResult) bool { return len(list.Terminals) == 1 })
				if item := opened.Terminals[0]; item.TerminalID != terminal.TerminalID || item.ExecutorID != defs.LocalExecutorID || item.Directory != h.defaultDirectory || item.ConversationID != conversation.ID || item.StartedAt.IsZero() {
					t.Fatalf("listed terminal = %+v, want %s in %s for %s", item, terminal.TerminalID, h.defaultDirectory, conversation.ID)
				}
				other := dialInitialized(t, h)
				var secondList runtimeprotocol.TerminalListResult
				other.callResult(t, "terminal/subscribe", map[string]any{}, &secondList)
				if !reflect.DeepEqual(secondList, opened) {
					t.Fatalf("second subscription list = %+v, want %+v", secondList, opened)
				}
				client.writeTerminal(t, terminal.TerminalID, "exit\n")
				client.waitTerminalList(t, func(list runtimeprotocol.TerminalListResult) bool { return len(list.Terminals) == 0 })
				other.callResult(t, "terminal/unsubscribe", map[string]any{}, nil)
				other.callResult(t, "terminal/unsubscribe", map[string]any{}, nil)
			},
		},
		{
			name: "input_without_attachment_is_dropped",
			run: func(t *testing.T, h *serverHarness, client *testClient) {
				terminal := openTerminal(t, client, nil)
				other := dialInitialized(t, h)
				other.writeTerminal(t, terminal.TerminalID, "echo leaked-$((6*7))\n")
				other.sendNotification(t, "terminal/resize", map[string]any{"terminal_id": terminal.TerminalID, "rows": 50, "cols": 150})
				other.callResult(t, "conversation/list", map[string]any{}, nil)
				client.writeTerminal(t, terminal.TerminalID, "echo sentinel-$((6*7)); stty size\n")
				data, _ := client.collectTerminalStream(t, terminal.TerminalID, func(data []byte, _ runtimeprotocol.TerminalOutputParams) bool {
					return bytes.Contains(data, []byte("sentinel-42\r\n24 80\r\n"))
				})
				if bytes.Contains(data, []byte("leaked-42")) {
					t.Fatalf("output = %q, want no input from a connection that never attached", data)
				}
			},
		},
	}
	// 2. 逐项固定 shell 为 bash（serve 继承它，避免开发机登录 shell 的首次启动向导），启动 serve，初始化连接后运行场景。
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SHELL", "/bin/bash")
			h := startTestServer(t)
			client := h.dial(t)
			client.initialize(t)
			tt.run(t, h, client)
		})
	}
}

// openTerminal 通过 terminal/open 在 local Executor 上打开终端；params 补充或覆盖默认参数。
func openTerminal(t *testing.T, client *testClient, params map[string]any) runtimeprotocol.TerminalOpenResult {
	t.Helper()
	// 1. 发送请求并解析终端信息。
	var terminal runtimeprotocol.TerminalOpenResult
	client.callResult(t, "terminal/open", params, &terminal)
	if terminal.TerminalID == "" {
		t.Fatalf("terminal = %+v, want a terminal id", terminal)
	}
	return terminal
}

// startBackgroundJob 在终端的 bash 里显式开启作业控制并放一个 sleep 到后台，等它启动后返回；测试结束时结束这个 sleep。
func startBackgroundJob(t *testing.T, client *testClient, terminalID string) {
	t.Helper()
	// 1. set -m 让后台作业进入自己的进程组；回显进程号，测试结束时清理。
	client.writeTerminal(t, terminalID, "set -m; sleep 300 & echo bgpid=$!\n")
	match := client.waitTerminalOutput(t, terminalID, `bgpid=(\d+)`)
	pid, err := strconv.Atoi(match[1])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
}

// sendNotification 发送一条没有 id 的客户端通知。
func (c *testClient) sendNotification(t *testing.T, method string, params any) {
	t.Helper()
	// 1. 编码方法与参数，作为一帧发出，不等待回复。
	payload, err := json.Marshal(map[string]any{"method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	c.sendRaw(t, string(payload))
}

// writeTerminal 通过 terminal/input 通知把文本写进终端。
func (c *testClient) writeTerminal(t *testing.T, terminalID, text string) {
	t.Helper()
	// 1. 发送输入通知，字节在 JSON 里自动编码为 base64。
	c.sendNotification(t, "terminal/input", &runtimeprotocol.TerminalInputParams{TerminalID: terminalID, Data: []byte(text)})
}

// waitTerminalOutput 累计终端输出直到匹配正则 pattern，返回 FindStringSubmatch 的结果。
func (c *testClient) waitTerminalOutput(t *testing.T, terminalID, pattern string) []string {
	t.Helper()
	// 1. 逐条读取 terminal/output 通知并拼接，直到累计输出匹配目标正则。
	expression := regexp.MustCompile(pattern)
	var output strings.Builder
	var match []string
	c.collectNotifications(t, func(message clientMessage) bool {
		if message.Method != "terminal/output" {
			return false
		}
		var params runtimeprotocol.TerminalOutputParams
		if err := json.Unmarshal(message.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.TerminalID == terminalID {
			output.Write(params.Data)
		}
		match = expression.FindStringSubmatch(output.String())
		return match != nil
	})
	return match
}

// terminalClearSequence 是 serve 重置终端时写进输出流的清屏序列。
const terminalClearSequence = "\x1b[0m\x1b(B\x1b[H\x1b[2J\x1b[3J"

// dialInitialized 再连一条已初始化的连接，模拟同一 serve 上的另一个客户端。
func dialInitialized(t *testing.T, h *serverHarness) *testClient {
	t.Helper()
	// 1. 建立连接并完成协议初始化。
	client := h.dial(t)
	client.initialize(t)
	return client
}

// attachTerminal 通过 terminal/attach 把连接接入已有终端，从 cursor 起补发输出。
func attachTerminal(t *testing.T, client *testClient, terminalID string, cursor uint64) runtimeprotocol.TerminalAttachResult {
	t.Helper()
	// 1. 发送请求并解析终端的 Executor、目录和 PTY 当前尺寸。
	var attached runtimeprotocol.TerminalAttachResult
	client.callResult(t, "terminal/attach", map[string]any{"terminal_id": terminalID, "cursor": cursor}, &attached)
	return attached
}

// collectTerminalStream 累计指定终端的 terminal/output 数据，每收到一条就调用 done，返回 true 时结束；返回累计的字节和收到的全部输出通知。
func (c *testClient) collectTerminalStream(t *testing.T, terminalID string, done func(data []byte, last runtimeprotocol.TerminalOutputParams) bool) (data []byte, outputs []runtimeprotocol.TerminalOutputParams) {
	t.Helper()
	// 1. 跳过其他通知和其他终端的输出，把该终端的输出按到达顺序累计。
	c.collectNotifications(t, func(message clientMessage) bool {
		if message.Method != "terminal/output" {
			return false
		}
		var params runtimeprotocol.TerminalOutputParams
		if err := json.Unmarshal(message.Params, &params); err != nil {
			t.Fatal(err)
		}
		if params.TerminalID != terminalID {
			return false
		}
		data = append(data, params.Data...)
		outputs = append(outputs, params)
		return done(data, params)
	})
	return data, outputs
}

// collectTerminalUntilExited 累计指定终端的输出，直到收到它的 terminal/exited。
func (c *testClient) collectTerminalUntilExited(t *testing.T, terminalID string) (data []byte, outputs []runtimeprotocol.TerminalOutputParams, exited runtimeprotocol.TerminalExitedParams) {
	t.Helper()
	// 1. 读到该终端的 exited 为止，期间的输出按到达顺序累计。
	messages := c.collectNotifications(t, func(message clientMessage) bool {
		var params runtimeprotocol.TerminalExitedParams
		return message.Method == "terminal/exited" && json.Unmarshal(message.Params, &params) == nil && params.TerminalID == terminalID
	})
	for _, message := range messages {
		switch message.Method {
		case "terminal/output":
			var params runtimeprotocol.TerminalOutputParams
			if err := json.Unmarshal(message.Params, &params); err != nil {
				t.Fatal(err)
			}
			if params.TerminalID == terminalID {
				data = append(data, params.Data...)
				outputs = append(outputs, params)
			}
		case "terminal/exited":
			if err := json.Unmarshal(message.Params, &exited); err != nil {
				t.Fatal(err)
			}
		}
	}
	return data, outputs, exited
}

// drainTerminalOutput 收集指定终端在 window 时间内的输出。
func (c *testClient) drainTerminalOutput(t *testing.T, terminalID string, window time.Duration) []byte {
	t.Helper()
	// 1. 窗口内逐条读取通知，只累计该终端的输出。
	var data []byte
	deadline := time.After(window)
	for {
		select {
		case message, open := <-c.notifications:
			if !open {
				return data
			}
			var params runtimeprotocol.TerminalOutputParams
			if message.Method == "terminal/output" && json.Unmarshal(message.Params, &params) == nil && params.TerminalID == terminalID {
				data = append(data, params.Data...)
			}
		case <-deadline:
			return data
		}
	}
}

// waitTerminalList 等待 terminal/listChanged 的完整列表满足条件并返回它。
func (c *testClient) waitTerminalList(t *testing.T, match func(runtimeprotocol.TerminalListResult) bool) runtimeprotocol.TerminalListResult {
	t.Helper()
	// 1. 逐条解析 terminal/listChanged，直到列表满足条件。
	var list runtimeprotocol.TerminalListResult
	c.collectNotifications(t, func(message clientMessage) bool {
		if message.Method != "terminal/listChanged" {
			return false
		}
		list = runtimeprotocol.TerminalListResult{}
		if err := json.Unmarshal(message.Params, &list); err != nil {
			t.Fatal(err)
		}
		return match(list)
	})
	return list
}

// waitTerminalExited 等待终端的 terminal/exited 通知并返回它的参数。
func (c *testClient) waitTerminalExited(t *testing.T, terminalID string) runtimeprotocol.TerminalExitedParams {
	t.Helper()
	// 1. 跳过输出通知，读到该终端的 exited 为止。
	var exited runtimeprotocol.TerminalExitedParams
	c.collectNotifications(t, func(message clientMessage) bool {
		if message.Method != "terminal/exited" {
			return false
		}
		if err := json.Unmarshal(message.Params, &exited); err != nil {
			t.Fatal(err)
		}
		return exited.TerminalID == terminalID
	})
	return exited
}

func TestSessionUpdate(t *testing.T) {
	h := startTestServer(t)
	client := h.dial(t)
	client.initialize(t)
	c := client.createConversation(t)
	for _, task := range []string{"triage", "finished"} {
		client.callResult(t, "session/update", map[string]any{"conversation_id": c.ID, "session_id": c.RootSessionID, "task_name": task, "labels": map[string]string{"team": "qa"}, "background": true}, nil)
		var page runtimeprotocol.ListSessionsResult
		client.callResult(t, "session/list", map[string]any{"conversation_id": c.ID}, &page)
		if len(page.Sessions) != 1 || page.Sessions[0].TaskName != task || !page.Sessions[0].Background || page.Sessions[0].Labels["team"] != "qa" {
			t.Fatal(page)
		}
	}
}

// TestSessionTerminalExecutorSettings 检查会话令牌打开终端与执行命令共用 Executor 限制。
func TestSessionTerminalExecutorSettings(t *testing.T) {
	t.Setenv("SHELL", "/bin/bash")
	h := startTestServer(t)
	record := saveStoredConversation(t, h, defs.ExecutorSettings{ExecutorIDs: []string{"a"}})
	client := newSessionRPCClient(t, h, record)
	for _, tc := range []struct {
		name   string
		method string
		params map[string]any
	}{
		{"explicit terminal executor", "terminal/open", map[string]any{"executor_id": "local"}},
		{"default terminal executor", "terminal/open", map[string]any{}},
		{"exec", "executor/exec", map[string]any{"executor_id": "local", "command": "printf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := client.call(t, tc.method, tc.params)
			if res.Error == nil || res.Error.Message != `unavailable executor "local"` {
				t.Fatalf("response = %+v, want unavailable executor local", res)
			}
		})
	}
}

func TestExecutorExec(t *testing.T) {
	h := startTestServer(t)
	client := h.dial(t)
	client.initialize(t)
	c := createConversationWith(t, client, map[string]any{"environment": []string{"OPENVAALA_EXEC_FIXTURE=from-conversation"}})
	token := sessiontoken.Issue(testToken, c.ID, c.RootSessionID)
	conn, _, err := h.dialWith(t, "/api/v1/openvaala", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	scoped := newTestClient(t, conn)
	scoped.initialize(t)
	for _, tc := range []struct {
		name           string
		client         *testClient
		conversationID defs.ConversationID
		denied         bool
	}{
		{"operator default", client, "", false}, {"operator conversation", client, c.ID, false},
		{"session default", scoped, "", false}, {"session bound", scoped, c.ID, false}, {"cross conversation", scoped, defs.NewConversationID(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]any{"executor_id": "local", "command": "printf", "args": []string{"%s", "one two"}}
			if tc.conversationID != "" {
				params["conversation_id"] = tc.conversationID
			}
			res := tc.client.call(t, "executor/exec", params)
			if tc.denied {
				if res.Error == nil || res.Error.Message != "permission denied" {
					t.Fatalf("cross-conversation exec: %+v", res)
				}
				return
			}
			var result runtime.ExecutorExecResult
			if err := json.Unmarshal(res.Result, &result); res.Error != nil || err != nil || result.Stdout != "one two" || result.ExitCode != 0 {
				t.Fatalf("exec %+v, RPC error %v, decode %v", result, res.Error, err)
			}
		})
	}
	for _, tc := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"virtual workspace persists across calls", func(t *testing.T) {
			params := runtime.ExecutorExecRequest{ExecutorID: "a", Command: "bash", Args: []string{"-c", "printf virtual > marker.txt"}}
			var result runtime.ExecutorExecResult
			scoped.callResult(t, "executor/exec", params, &result)
			if result.ExitCode != 0 {
				t.Fatal(result)
			}
			params.Command, params.Args = "cat", []string{"marker.txt"}
			scoped.callResult(t, "executor/exec", params, &result)
			if result.ExitCode != 0 || result.Stdout != "virtual" {
				t.Fatal(result)
			}
		}},
		{"local conversation environment", func(t *testing.T) {
			var result runtime.ExecutorExecResult
			scoped.callResult(t, "executor/exec", runtime.ExecutorExecRequest{
				ExecutorID: "local", Command: "printenv", Args: []string{"OPENVAALA_EXEC_FIXTURE"},
			}, &result)
			if result.ExitCode != 0 || result.Stdout != "from-conversation\n" {
				t.Fatal(result)
			}
		}},
		{"relative working directory", func(t *testing.T) {
			directory := filepath.Join(h.defaultDirectory, "exec-subdir")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			var result runtime.ExecutorExecResult
			scoped.callResult(t, "executor/exec", runtime.ExecutorExecRequest{ExecutorID: "local", Cwd: "exec-subdir", Command: "pwd"}, &result)
			if result.ExitCode != 0 || strings.TrimSpace(result.Stdout) != directory {
				t.Fatal(result)
			}
		}},
	} {
		t.Run(tc.name, tc.run)
	}
}

// buildServerFakeACP 编译服务端协议测试使用的 stdio 后端。
func buildServerFakeACP(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fakeacp")
	if output, err := exec.Command("go", "build", "-o", path, "../../internal/e2e/fakeacp").CombinedOutput(); err != nil {
		t.Fatalf("build fakeacp: %v: %s", err, output)
	}
	return path
}

// startExternalSpawnTest 保持父会话的派活轮运行，让子会话经真实 RPC 和本地 Executor 启动。
func startExternalSpawnTest(t *testing.T, command defs.ACPCommand) (*serverHarness, *testClient, defs.Conversation) {
	t.Helper()
	h := startTestServer(t)
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	definitions.Agents = append(definitions.Agents, &agent.AgentDefinition{Name: "external", Type: defs.AgentTypeACP, ACP: &command})
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	operator := h.dial(t)
	operator.initialize(t)
	record := operator.createConversation(t)
	submitText(t, operator, record, "delegate")
	parent := h.model.receive(t)
	t.Cleanup(func() { parent.reply <- serverModelResponse{chunks: []string{"done"}} })
	return h, operator, record
}

func TestExternalSpawnRequiresReady(t *testing.T) {
	peer := buildServerFakeACP(t)
	for _, tc := range []struct {
		name    string
		command defs.ACPCommand
		want    string
	}{
		{"command not installed", defs.ACPCommand{Command: filepath.Join(t.TempDir(), "missing-agent")}, "external session cannot be restored"},
		{"session new rejected", defs.ACPCommand{Command: peer, Args: []string{"-fail-new"}}, "fixture rejected new session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, operator, record := startExternalSpawnTest(t, tc.command)
			response := operator.call(t, "session/spawn", map[string]any{
				"conversation_id": record.ID, "agent_name": "external", "task_name": "check", "message": "work", "notify_on_finish": false,
			})
			if response.Error == nil || !strings.Contains(response.Error.Message, tc.want) || len(response.Result) != 0 {
				t.Fatalf("spawn returned result %s, error %+v; want %q", response.Result, response.Error, tc.want)
			}
		})
	}
}

// TestSessionCollaborationRPC 检查没有活动轮的等待和发送权限错误。
func TestSessionCollaborationRPC(t *testing.T) {
	h := startTestServer(t)
	operator := h.dial(t)
	operator.initialize(t)
	record := defs.Conversation{ID: defs.NewConversationID(), RootSessionID: defs.NewSessionID()}
	child, sibling := defs.NewSessionID(), defs.NewSessionID()
	if err := h.store.mutation.SetConversation(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	for _, value := range []defs.Session{
		{ID: record.RootSessionID, ConversationID: record.ID, AgentName: "assistant"},
		{ID: child, ConversationID: record.ID, AgentName: "assistant", ParentSessionID: record.RootSessionID, ParentTurnID: "parent-turn"},
		{ID: sibling, ConversationID: record.ID, AgentName: "assistant", ParentSessionID: record.RootSessionID, ParentTurnID: "parent-turn"},
	} {
		if err := h.store.mutation.SetSession(t.Context(), value); err != nil {
			t.Fatal(err)
		}
	}
	token := sessiontoken.Issue(testToken, record.ID, child)
	conn, _, err := h.dialWith(t, "/api/v1/openvaala", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	scoped := newTestClient(t, conn)
	scoped.initialize(t)
	operator.callResult(t, "session/subscribe", sessionTarget(record, record.RootSessionID), nil)
	submitText(t, operator, record, "start root")
	h.model.receive(t).reply <- serverModelResponse{chunks: []string{"done"}}
	operator.collectNotifications(t, isMethod("turn/finished"))
	for _, tc := range []struct {
		name   string
		client *testClient
		method string
		params map[string]any
	}{
		{"wait on idle root", operator, "session/wait", map[string]any{}},
		{"interrupt sibling", scoped, "session/send", map[string]any{"session_id": sibling, "message": "work", "interrupt": true}},
		{"interrupt direct parent", scoped, "session/send", map[string]any{"session_id": record.RootSessionID, "message": "work", "interrupt": true}},
		{"operator changing sibling model as child", operator, "session/send", map[string]any{"source_session_id": child, "session_id": sibling, "message": "work", "model": "test/other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.params["conversation_id"] = record.ID
			response := tc.client.call(t, tc.method, tc.params)
			if tc.method == "session/wait" {
				var result conversation.WaitAgentResult
				if err := json.Unmarshal(response.Result, &result); response.Error != nil || err != nil || result.Reason != "no_active_turn" || len(result.From) != 0 {
					t.Fatalf("wait = %+v, RPC error %v, decode %v", result, response.Error, err)
				}
				return
			}
			if response.Error == nil || response.Error.Message != "permission denied" {
				t.Fatalf("send error = %+v", response.Error)
			}
		})
	}
}

// TestAgentListFiltersRPC 同一棵持久化会话树在显式过滤与普通分页两条入口上各自使用约定的默认条件。
func TestAgentListFiltersRPC(t *testing.T) {
	h := startTestServer(t)
	client := h.dial(t)
	client.initialize(t)
	t.Run("new root matches default filter", func(t *testing.T) {
		record := client.createConversation(t)
		var page runtimeprotocol.ListSessionsResult
		client.callResult(t, "session/list", runtimeprotocol.ListSessionsParams{ConversationID: record.ID, Filter: &conversation.ListAgentsParam{}}, &page)
		var unfiltered runtimeprotocol.ListSessionsResult
		client.callResult(t, "session/list", runtimeprotocol.ListSessionsParams{ConversationID: record.ID}, &unfiltered)
		if len(page.Sessions) != 1 || len(unfiltered.Sessions) != 1 || page.Sessions[0].ID != record.RootSessionID ||
			page.Sessions[0].UpdatedAt == 0 || page.Sessions[0].UpdatedAt != unfiltered.Sessions[0].UpdatedAt {
			t.Fatalf("filtered sessions = %+v, stored sessions = %+v", page.Sessions, unfiltered.Sessions)
		}
	})
	c := defs.Conversation{ID: defs.NewConversationID(), RootSessionID: defs.NewSessionID()}
	if err := h.store.mutation.SetConversation(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	for i := range 26 {
		r := defs.Session{ID: defs.NewSessionID(), ConversationID: c.ID, AgentName: "assistant", ParentSessionID: c.RootSessionID, ParentTurnID: "turn", Background: i == 1}
		if i == 0 {
			r.ID = c.RootSessionID
			r.ParentTurnID = ""
			r.ParentSessionID = ""
		}
		if err := h.store.mutation.SetSession(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			key := storage.RecordKey(string(c.ID) + "/" + string(r.ID))
			row, found, err := h.store.records.Get(t.Context(), dao.SessionNamespace, key)
			if err != nil || !found {
				t.Fatalf("seed record: %v %v", found, err)
			}
			row.UpdatedAt = time.Now().Add(-48 * time.Hour).UnixMilli()
			if err := h.store.records.Set(t.Context(), dao.SessionNamespace, row); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		filter *conversation.ListAgentsParam
		want   int
	}{
		{"web and tui", nil, 26}, {"explicit filter", &conversation.ListAgentsParam{}, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var page runtimeprotocol.ListSessionsResult
			client.callResult(t, "session/list", runtimeprotocol.ListSessionsParams{ConversationID: c.ID, Filter: tc.filter}, &page)
			if len(page.Sessions) != tc.want {
				t.Fatalf("returned %d sessions: %+v", len(page.Sessions), page)
			}
			if tc.filter != nil && (!page.Truncated || page.TotalMatched == nil || *page.TotalMatched != 24) {
				t.Fatal(page)
			}
			if tc.filter == nil && !slices.ContainsFunc(page.Sessions, func(r defs.Session) bool { return r.Background }) {
				t.Fatal("background session missing")
			}
		})
	}
}

// TestExternalSkillScope 检查操作者和会话令牌共用的 Skill 搜索与正文范围。
func TestExternalSkillScope(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	files := config.NewConfigFiles(&config.LoadConfigOpt{Home: home, Path: path})
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.Configuration = files })
	project := filepath.Join(h.defaultDirectory, ".agents", "skills")
	writeTestSkill(t, project, "approved")
	writeTestSkill(t, project, "private")
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	worker := definitions.Agents[0].Clone()
	worker.Name, worker.SkillNames = "worker", []string{"approved"}
	definitions.Agents = append(definitions.Agents, worker)
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	operator := h.dial(t)
	operator.initialize(t)
	record := operator.createConversation(t)
	childID := defs.NewSessionID()
	if err := h.runtime.CloseConversation(t.Context(), &runtime.CloseConversationRequest{ConversationID: record.ID}); err != nil {
		t.Fatal(err)
	}
	if err := h.store.mutation.SetConversation(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	for _, value := range []defs.Session{
		{ID: record.RootSessionID, ConversationID: record.ID, AgentName: "assistant"},
		{ID: childID, ConversationID: record.ID, AgentName: worker.Name, ParentSessionID: record.RootSessionID, ParentTurnID: "turn"},
	} {
		if err := h.store.mutation.SetSession(t.Context(), value); err != nil {
			t.Fatal(err)
		}
	}
	operator.callResult(t, "conversation/open", map[string]any{"conversation_id": record.ID}, nil)
	token := sessiontoken.Issue(testToken, record.ID, childID)
	conn, _, err := h.dialWith(t, "/api/v1/openvaala", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	scoped := newTestClient(t, conn)
	scoped.initialize(t)
	for _, tc := range []struct {
		name   string
		client *testClient
		params map[string]any
		want   []string
	}{
		{"builtin only", operator, map[string]any{}, []string{"openvaala"}},
		{"named agent", operator, map[string]any{"agent_name": "worker"}, []string{"approved", "openvaala"}},
		{"draft", operator, map[string]any{"agent_name": "assistant"}, []string{"approved", filepath.Base(h.defaultDirectory), "openvaala", "private"}},
		{"conversation", operator, map[string]any{"conversation_id": record.ID}, []string{"approved", filepath.Base(h.defaultDirectory), "openvaala", "private"}},
		{"scoped", scoped, map[string]any{"agent_name": "assistant"}, []string{"approved", "openvaala"}},
		{"query", scoped, map[string]any{"query": "APPROVED"}, []string{"approved"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var list []struct{ Name string }
			tc.client.callResult(t, "skill/list", tc.params, &list)
			names := make([]string, 0, len(list))
			for _, info := range list {
				names = append(names, info.Name)
			}
			slices.Sort(names)
			slices.Sort(tc.want)
			if !slices.Equal(names, tc.want) {
				t.Fatalf("skills = %v, want %v", names, tc.want)
			}
		})
	}
	var content struct{ Content string }
	scoped.callResult(t, "skill/get", map[string]any{"name": "openvaala"}, &content)
	if !strings.Contains(content.Content, "从外部 Agent 协作") {
		t.Fatalf("built-in content = %q", content.Content)
	}
	if response := scoped.call(t, "skill/get", map[string]any{"name": "private"}); response.Error == nil {
		t.Fatal("session token read an unlisted skill")
	}
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_skills", map[string]any{}, "openvaala"},
		{"search_skills", map[string]any{"query": "approved"}, "approved"},
		{"get_skill", map[string]any{"name": "approved"}, "approved"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			result := callSessionMCPTool(t, h, token, tc.tool, tc.args)
			if result.IsError || len(result.Content) != 1 {
				t.Fatalf("result = %+v", result)
			}
			data, err := json.Marshal(result.Content[0])
			if err != nil || !bytes.Contains(data, []byte(tc.want)) || bytes.Contains(data, []byte("private")) {
				t.Fatalf("skill result = %s, %v", data, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		client *testClient
		params runtimeprotocol.SetSkillDisabledParams
		code   int
		text   string
	}{
		{"blank name", operator, runtimeprotocol.SetSkillDisabledParams{Name: " \t", Disabled: true}, -32602, "name is required"},
		{"root token", newSessionRPCClient(t, h, record), runtimeprotocol.SetSkillDisabledParams{Name: "openvaala", Disabled: true}, -32000, "permission denied"},
		{"child token", scoped, runtimeprotocol.SetSkillDisabledParams{Name: "openvaala", Disabled: true}, -32000, "permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireErrorCode(t, tc.client.call(t, "skill/setDisabled", tc.params), tc.code, tc.text)
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rejected request touched configuration: %v", err)
			}
		})
	}
	definitions.DisabledSkillNames = []string{"openvaala", "approved"}
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		client       *testClient
		params       runtimeprotocol.ListSkillsParams
		wantDisabled bool
	}{
		{"builtin management", operator, runtimeprotocol.ListSkillsParams{IncludeDisabled: true}, true},
		{"draft management", operator, runtimeprotocol.ListSkillsParams{AgentName: "worker", IncludeDisabled: true}, true},
		{"conversation management", operator, runtimeprotocol.ListSkillsParams{ConversationID: record.ID, IncludeDisabled: true}, true},
		{"operator search", operator, runtimeprotocol.ListSkillsParams{AgentName: "worker"}, false},
		{"scoped list ignores management flag", scoped, runtimeprotocol.ListSkillsParams{IncludeDisabled: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.params.Query = "openvaala"
			var list []skill.SkillInfo
			tc.client.callResult(t, "skill/list", tc.params, &list)
			if tc.wantDisabled && (len(list) != 1 || list[0].Name != "openvaala" || !list[0].Disabled) || !tc.wantDisabled && len(list) != 0 {
				t.Fatalf("skill/list = %+v, want disabled item: %v", list, tc.wantDisabled)
			}
			requireErrorCode(t, tc.client.call(t, "skill/get", runtimeprotocol.GetSkillParams{
				Name: "openvaala", ConversationID: tc.params.ConversationID, AgentName: tc.params.AgentName,
			}), -32000, `skill "openvaala" is not available`)
		})
	}
}

func TestSkillSetDisabledRPC(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	files := config.NewConfigFiles(&config.LoadConfigOpt{Home: home, Path: path})
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.Configuration = files })
	client := h.dial(t)
	client.initialize(t)
	for _, tc := range []struct {
		name     string
		disabled bool
	}{
		{"disable", true}, {"disable again", true}, {"enable", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result runtime.SetDefinitionsResult
			client.callResult(t, "skill/setDisabled", runtimeprotocol.SetSkillDisabledParams{Name: "openvaala", Disabled: tc.disabled}, &result)
			if result.PendingConversationIDs == nil || len(result.PendingConversationIDs) != 0 {
				t.Fatalf("pending conversations = %#v, want empty array", result.PendingConversationIDs)
			}
			var list []skill.SkillInfo
			client.callResult(t, "skill/list", runtimeprotocol.ListSkillsParams{IncludeDisabled: true}, &list)
			if len(list) != 1 || list[0].Name != "openvaala" || list[0].Disabled != tc.disabled {
				t.Fatalf("skill/list = %+v, want openvaala with disabled=%v", list, tc.disabled)
			}
			if tc.disabled {
				requireErrorCode(t, client.call(t, "skill/get", runtimeprotocol.GetSkillParams{Name: "openvaala"}), -32000, `skill "openvaala" is not available`)
			} else {
				var result runtimeprotocol.GetSkillResult
				client.callResult(t, "skill/get", runtimeprotocol.GetSkillParams{Name: "openvaala"}, &result)
				if result.Content == "" {
					t.Fatal("enabled skill body is empty")
				}
			}
		})
	}
}

// TestSkillSetDisabledRejectsConflictingEnvdToken 验证 Skill 设置也校验新加载的机器令牌。
func TestSkillSetDisabledRejectsConflictingEnvdToken(t *testing.T) {
	home := t.TempDir()
	files := config.NewConfigFiles(&config.LoadConfigOpt{Home: home, Path: filepath.Join(home, "config.yaml")})
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) {
		opt.Configuration = files
		dir := filepath.Join(home, "executors")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("id: machine\nkind: envd\ndescription: Test machine\nenvd:\n  token: %q\n", opt.TokenSecret.GetToken())
		if err := os.WriteFile(filepath.Join(dir, "machine.yaml"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	})
	client := h.dial(t)
	client.initialize(t)
	t.Run("set_skill", func(t *testing.T) {
		requireErrorCode(t, client.call(t, "skill/setDisabled", runtimeprotocol.SetSkillDisabledParams{Name: "openvaala", Disabled: true}), -32000, "envd token conflicts with the serve token")
	})
	t.Run("get_connect_commands", func(t *testing.T) {
		response := client.call(t, "executor/getConnectCommands", runtimeprotocol.GetExecutorConnectCommandsParams{ExecutorID: "machine", ServerURL: "https://serve.example"})
		if response.Error == nil {
			t.Fatal("connection commands accepted a machine token matching the serve token")
		}
		requireErrorCode(t, response, -32000, "envd token conflicts with the serve token")
	})
}

// TestConcurrentSkillSetDisabledRPC 检查两个连接保存的禁用状态都会写入文件并应用到运行目录。
func TestConcurrentSkillSetDisabledRPC(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte("skills:\n  directory: skills\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestSkill(t, filepath.Join(home, "skills"), "review")
	loadOpt := &config.LoadConfigOpt{Home: home, Path: path}
	files := config.NewConfigFiles(loadOpt)
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.Configuration = files })
	definitions, err := files.Reload(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	client := h.dial(t)
	client.initialize(t)
	params := runtimeprotocol.ListSkillsParams{AgentName: "default"}
	var list []skill.SkillInfo
	client.callResult(t, "skill/list", params, &list)
	if len(list) != 2 || list[0].Name != "openvaala" || list[1].Name != "review" {
		t.Fatalf("skill/list before toggles = %+v, want both skills enabled", list)
	}
	wantDisabled := []string{"openvaala", "review"}
	t.Run("concurrent disable", func(t *testing.T) {
		for _, name := range wantDisabled {
			connection := h.dial(t)
			connection.initialize(t)
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				connection.callResult(t, "skill/setDisabled", runtimeprotocol.SetSkillDisabledParams{Name: name, Disabled: true}, nil)
			})
		}
	})
	loaded, err := config.LoadConfig(loadOpt)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded.Skills.Disabled, wantDisabled) {
		t.Fatalf("saved disabled skills = %v, want %v", loaded.Skills.Disabled, wantDisabled)
	}
	client.callResult(t, "skill/list", params, &list)
	if len(list) != 0 {
		t.Fatalf("enabled directory after toggles = %+v, want none", list)
	}
	params.IncludeDisabled = true
	client.callResult(t, "skill/list", params, &list)
	if len(list) != 2 || list[0].Name != "openvaala" || list[1].Name != "review" || !list[0].Disabled || !list[1].Disabled {
		t.Fatalf("management directory after toggles = %+v, want both skills disabled", list)
	}
}

// TestNativeSkillCompletion 检查补全列出的内置 Skill 能用两种斜杠写法发给模型。
func TestNativeSkillCompletion(t *testing.T) {
	h := startTestServer(t)
	writeTestSkill(t, filepath.Join(h.defaultDirectory, ".agents", "skills"), "approved")
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	definitions.Agents[0].SkillNames = []string{"approved"}
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	client := h.dial(t)
	client.initialize(t)
	for _, input := range []string{"/openvaala", "/skill:openvaala"} {
		t.Run(input, func(t *testing.T) {
			record := client.createConversation(t)
			params := map[string]any{"conversation_id": record.ID}
			var list []skill.SkillInfo
			client.callResult(t, "skill/list", params, &list)
			if len(list) != 2 || list[0].Name != "approved" || list[1].Name != "openvaala" {
				t.Fatalf("skills = %+v, want [approved openvaala]", list)
			}
			submitText(t, client, record, input)
			request := h.model.receive(t)
			request.reply <- serverModelResponse{chunks: []string{"好"}}
			body, err := json.Marshal(request.body["messages"])
			if err != nil || !bytes.Contains(body, []byte("从外部 Agent 协作")) {
				t.Fatalf("model did not receive the openvaala skill body: %v", err)
			}
		})
	}
}

// TestOperatorSkillPrecedence 检查草稿和对话查询保留已有 Skill 的顺序和同名优先级。
func TestOperatorSkillPrecedence(t *testing.T) {
	h := startTestServer(t)
	projectDir := filepath.Join(h.defaultDirectory, ".agents", "skills")
	privateDir := filepath.Join(os.Getenv("HOME"), ".agents", "skills")
	writeTestSkill(t, projectDir, "alpha")
	writeTestSkill(t, projectDir, "zulu")
	writeTestSkill(t, projectDir, "openvaala")
	writeTestSkill(t, privateDir, "openvaala")
	projectSkill := filepath.Join(projectDir, "openvaala", "SKILL.md")
	privateSkill := filepath.Join(privateDir, "openvaala", "SKILL.md")
	const projectBody = "---\nname: openvaala\ndescription: Project skill\n---\nProject instructions\n"
	const privateBody = "---\nname: openvaala\ndescription: Private skill\n---\nPrivate instructions\n"
	for path, body := range map[string]string{projectSkill: projectBody, privateSkill: privateBody} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	definitions := newTestRuntimeOpt(h.store, h.model, h.defaultDirectory).Definitions
	definitions.Agents[0].SkillNames = []string{"zulu", "openvaala", "alpha"}
	if _, err := h.runtime.SetDefinitions(t.Context(), definitions); err != nil {
		t.Fatal(err)
	}
	operator := h.dial(t)
	operator.initialize(t)
	record := operator.createConversation(t)
	for _, tc := range []struct {
		name   string
		params map[string]any
	}{
		{"draft", map[string]any{"agent_name": "assistant", "executor_settings": defs.ExecutorSettings{}}},
		{"conversation", map[string]any{"conversation_id": record.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var list []skill.SkillInfo
			operator.callResult(t, "skill/list", tc.params, &list)
			params := maps.Clone(tc.params)
			params["name"] = "openvaala"
			var result runtimeprotocol.GetSkillResult
			operator.callResult(t, "skill/get", params, &result)
			if len(list) != 3 || list[0].Name != "alpha" || list[1].Path != projectSkill || list[2].Name != "zulu" || result.Content != projectBody {
				t.Fatalf("skills = %+v, project body = %t", list, result.Content == projectBody)
			}
		})
	}
}

// TestSessionSkillsColdOpen 检查两个 Skill RPC 都能独立打开已保存的对话。
func TestSessionSkillsColdOpen(t *testing.T) {
	h := startTestServer(t)
	for _, tc := range []struct {
		method string
		params map[string]any
	}{
		{"skill/list", map[string]any{"query": "openvaala"}},
		{"skill/get", map[string]any{"name": "openvaala"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			record := saveStoredConversation(t, h, defs.ExecutorSettings{})
			client := newSessionRPCClient(t, h, record)
			var result json.RawMessage
			client.callResult(t, tc.method, tc.params, &result)
			if !bytes.Contains(result, []byte("openvaala")) {
				t.Fatalf("result = %s, want openvaala", result)
			}
		})
	}
}

// newSessionRPCClient 使用指定对话的根会话令牌连接并完成协议初始化。
func newSessionRPCClient(t *testing.T, h *serverHarness, record defs.Conversation) *testClient {
	t.Helper()
	token := sessiontoken.Issue(testToken, record.ID, record.RootSessionID)
	conn, _, err := h.dialWith(t, "/api/v1/openvaala", http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatal(err)
	}
	client := newTestClient(t, conn)
	client.initialize(t)
	return client
}

func TestAgentConfigurationMethods(t *testing.T) {
	files := config.NewConfigFiles(&config.LoadConfigOpt{Home: t.TempDir()})
	h := startTestServer(t, func(opt *runtimeserver.RuntimeServerOpt) { opt.Configuration = files })
	client := h.dial(t)
	client.initialize(t)
	name := runtimeprotocol.AgentNameParams{Name: "codex"}
	for _, tc := range []struct {
		description string
	}{
		{"created"},
		{"replaced"},
	} {
		t.Run(tc.description, func(t *testing.T) {
			definition := defs.AgentConfig{Name: name.Name, Type: defs.AgentTypeACP, Description: tc.description, ACP: &defs.ACPCommand{Command: "codex-acp", Env: map[string]string{"SECRET": "test"},
				ParamOverwrite:          map[string]map[string]any{"session/load": {"cwd": "/test"}},
				EphemeralParamOverwrite: map[string]map[string]any{"session/new": {"_meta": map[string]any{"save": false}}}}}
			client.callResult(t, "agent/set", &runtimeprotocol.SetAgentParams{Definition: definition}, nil)
			var got defs.AgentConfig
			client.callResult(t, "agent/get", name, &got)
			if !reflect.DeepEqual(got, definition) {
				t.Fatalf("agent/get = %+v, want %+v", got, definition)
			}
			var list runtimeprotocol.ListAgentsResult
			response := client.callResult(t, "agent/list", nil, &list)
			if strings.Contains(string(response.Result), "SECRET") || !slices.ContainsFunc(list.Agents, func(info runtime.AgentInfo) bool {
				return info.Name == name.Name && info.Description == tc.description && info.Icon == "codex"
			}) {
				t.Fatalf("agent/list = %s", response.Result)
			}
			var models runtime.ModelList
			client.callResult(t, "model/list", nil, &models)
			if !slices.ContainsFunc(models.Models, func(model *defs.ModelDefinition) bool {
				return model.Ref.ProviderID == name.Name && model.Icon == "codex"
			}) {
				t.Fatalf("model/list = %+v", models)
			}
		})
	}
	requireErrorCode(t, client.call(t, "agent/set", map[string]any{"definition": map[string]any{
		"name": name.Name, "type": "acp", "acp": map[string]string{"command": "codex-acp"}, "max_steps": 0,
	}}), -32000, "acp agent must not configure max_steps")
	requireErrorCode(t, client.call(t, "agent/delete", runtimeprotocol.AgentNameParams{Name: "default"}), -32000, "agent default cannot be deleted")
	client.callResult(t, "agent/delete", name, nil)
	requireErrorCode(t, client.call(t, "agent/get", name), -32000, "not configured")
}

func TestWorldSettingsRPC(t *testing.T) {
	for _, tt := range []struct {
		scenario                               string
		enableRemote, brokenIdentity, wantLink bool
		restrictedRelay                        bool
	}{
		{scenario: "operator"},
		{scenario: "session token"},
		{scenario: "bad target"},
		{scenario: "invalid invite"},
		{scenario: "invalid join settings"},
		{scenario: "rename"},
		{scenario: "new relay", enableRemote: true, wantLink: true},
		{scenario: "disable remote access"},
		{scenario: "broken identity", enableRemote: true, brokenIdentity: true},
		{scenario: "restricted control plane without a node", enableRemote: true, restrictedRelay: true},
	} {
		scenario := tt.scenario
		t.Run(scenario, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config.yaml")
			original := fmt.Sprintf("world:\n  remote_access: {enabled: %t}\n  relays: [https://old.example]\n  node:\n    enabled: true\n    name: one\n    domain: team\n    server_url: https://team\n  server:\n    domain: team\n    public_url: https://control.example\n", scenario == "disable remote access")
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			files := config.NewConfigFiles(&config.LoadConfigOpt{Home: home, Path: path})
			if scenario == "rename" {
				dir := filepath.Join(config.GetDataDirectory(home), "worldserver")
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "world.db"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			identityPath := filepath.Join(home, "identity", "identity.json")
			if tt.brokenIdentity {
				if err := os.Mkdir(filepath.Dir(identityPath), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(identityPath, []byte(`{"node_id":"invalid"}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			restart := make(chan runtimeserver.ServeRestartRequest, 1)
			h := startTestServer(t, func(o *runtimeserver.RuntimeServerOpt) {
				o.Configuration = files
				o.WorldIdentityPath = identityPath
				o.WorldRunning.ServerEnabled = true
				o.RestartRequests = restart
			})
			client := h.dial(t)
			client.initialize(t)
			if scenario == "session token" {
				scoped := newSessionRPCClient(t, h, client.createConversation(t))
				for _, m := range []string{"config/getWorld", "config/setWorld"} {
					r := scoped.call(t, m, map[string]any{})
					if r.Error == nil || r.Error.Message != "world settings require operator token" {
						t.Fatal(m, r.Error)
					}
				}
				return
			}
			var result runtimeprotocol.GetWorldResult
			client.callResult(t, "config/getWorld", map[string]any{}, &result)
			if !result.Settings.Node.Enabled || result.Running.NodeEnabled || !result.Running.ServerEnabled {
				t.Fatal(result)
			}
			if scenario == "bad target" || scenario == "invalid invite" || scenario == "invalid join settings" {
				params := map[string]any{"settings": result.Settings}
				want := "unknown agent absent in world settings"
				if scenario != "bad target" {
					control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if scenario == "invalid join settings" {
							t.Error("registration requested with invalid settings")
						}
						http.Error(w, "invalid invite code", http.StatusForbidden)
					}))
					defer control.Close()
					params["join"] = runtimeprotocol.WorldJoinParams{InviteCode: control.URL + "#invalid"}
					want = "world request: 403 Forbidden invalid invite code"
					if scenario == "invalid join settings" {
						invalid := result.Settings
						invalid.Relays = []string{"file:///bad"}
						params["settings"] = invalid
						want = `invalid world.relays URL "file:///bad"`
					}
				} else {
					invalid := result.Settings
					invalid.Node.DefaultTarget = "absent"
					params["settings"] = invalid
				}
				r := client.call(t, "config/setWorld", params)
				if r.Error == nil || r.Error.Message != want {
					t.Fatal(r.Error)
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != original {
					t.Fatal(string(data), err)
				}
				select {
				case <-restart:
					t.Fatal("restarted after error")
				default:
				}
			}
			result.Settings.Server.Domain = "team2"
			result.Settings.RemoteAccess.Enabled = tt.enableRemote
			result.Settings.Relays = []string{"https://new.example"}
			if tt.restrictedRelay {
				result.Settings.Node.Enabled = false
				result.Settings.Server.Enabled = true
				result.Settings.RelayMode = "domain"
				result.Settings.Relays = []string{"https://control.example"}
			}
			var response runtimeprotocol.SetWorldResult
			client.callResult(t, "config/setWorld", map[string]any{"settings": result.Settings}, &response)
			if tt.wantLink {
				target, err := worldpeer.ParseRemoteAccessURL(response.RemoteAccessURL)
				if err != nil || !slices.Equal(target.Entries.Relays, []string{"wss://team", "wss://new.example"}) || target.Token == "" {
					t.Fatalf("remote access target = %+v, error = %v", target, err)
				}
			} else if response.RemoteAccessURL != "" {
				t.Fatal("expected no remote access URL")
			}
			if !response.Restarting {
				t.Fatal(response)
			}
			select {
			case r := <-restart:
				if r.ArchiveWorldServer != (scenario == "rename") {
					t.Fatal(r)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("missing restart")
			}
			got, err := files.GetWorldSettings()
			if err != nil || got.Node.Enabled != (scenario != "rename" && !tt.restrictedRelay) || got.RemoteAccess.Enabled != tt.enableRemote || !slices.Equal(got.Relays, result.Settings.Relays) {
				t.Fatal(got, err)
			}
		})
	}
}

// TestProjectMethods 通过 Runtime WebSocket 检查项目方法和对话的项目筛选。
func TestProjectMethods(t *testing.T) {
	h := startTestServer(t)
	client := h.dial(t)
	client.initialize(t)
	ctx := t.Context()
	location := runtimeprotocol.ProjectParams{ExecutorID: "remote", Directory: "/projects/main"}
	empty := runtimeprotocol.ProjectParams{ExecutorID: "local", Directory: "/projects/empty"}
	for _, project := range []runtimeprotocol.ProjectParams{location, empty} {
		if _, err := h.store.mutation.GetOrCreateProject(ctx, defs.WorkLocation(project)); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		id                    defs.ConversationID
		executorID, directory string
	}{
		{id: "a-remote", executorID: location.ExecutorID, directory: location.Directory},
		{id: "b-local", executorID: "local", directory: location.Directory},
		{id: "c-remote", executorID: location.ExecutorID, directory: location.Directory},
		{id: "d-unassigned", executorID: "local"},
	} {
		record := defs.Conversation{
			ID:            row.id,
			RootSessionID: defs.NewSessionID(),
			ExecutorSettings: defs.ExecutorSettings{
				DefaultExecutorID:    row.executorID,
				WorkspaceDirectories: map[string]string{row.executorID: row.directory},
			},
		}
		if err := h.store.mutation.SetSession(ctx, defs.Session{
			ID:             record.RootSessionID,
			ConversationID: row.id,
			AgentName:      "assistant",
		}); err != nil {
			t.Fatal(err)
		}
		if err := h.store.mutation.SetConversation(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		name string
		run  func(*testing.T)
	}{
		{name: "list", run: func(t *testing.T) {
			var result runtimeprotocol.ListProjectsResult
			client.callResult(t, "project/list", &runtimeprotocol.ListProjectsParams{}, &result)
			if len(result.Projects) != 3 || result.Projects[0].Name != "main" || result.Projects[0].LatestUpdatedAt == 0 || result.Projects[1].Name != "empty" || result.Projects[2].Directory != "" {
				t.Fatalf("project/list = %+v", result)
			}
		}},
		{name: "rename", run: func(t *testing.T) {
			params := &runtimeprotocol.SetProjectNameParams{ProjectParams: location}
			response := client.call(t, "project/setName", params)
			if response.Error == nil || response.Error.Code != runtimeprotocol.ErrorCodeInvalidParams {
				t.Fatalf("project/setName with empty name = %+v", response.Error)
			}
			params.Name = "Renamed"
			client.callResult(t, "project/setName", params, nil)
			var result runtimeprotocol.ListProjectsResult
			client.callResult(t, "project/list", &runtimeprotocol.ListProjectsParams{}, &result)
			if !slices.ContainsFunc(result.Projects, func(project runtimeprotocol.Project) bool {
				return project.Directory == location.Directory && project.Name == params.Name
			}) {
				t.Fatalf("project/list after rename = %+v", result)
			}
		}},
		{name: "list_conversations", run: func(t *testing.T) {
			params := &runtimeprotocol.ListConversationsParams{Project: &location, Limit: 1}
			for _, want := range []defs.ConversationID{"a-remote", "c-remote"} {
				var result runtimeprotocol.ListConversationsResult
				client.callResult(t, "conversation/list", params, &result)
				if len(result.Conversations) != 1 || result.Conversations[0].Conversation.ID != want {
					t.Fatalf("conversation/list = %+v, want %s", result, want)
				}
				params.Cursor = result.NextCursor
			}
			var result runtimeprotocol.ListConversationsResult
			client.callResult(t, "conversation/list", &runtimeprotocol.ListConversationsParams{Project: &runtimeprotocol.ProjectParams{}}, &result)
			if len(result.Conversations) != 1 || result.Conversations[0].Conversation.ID != "d-unassigned" {
				t.Fatalf("conversation/list unassigned = %+v", result)
			}
		}},
		{name: "delete", run: func(t *testing.T) {
			response := client.call(t, "project/delete", &location)
			if response.Error == nil || response.Error.Message != dao.ErrProjectHasConversations.Error() {
				t.Fatalf("project/delete with conversations = %+v", response.Error)
			}
			client.callResult(t, "project/delete", &empty, nil)
			var result runtimeprotocol.ListProjectsResult
			client.callResult(t, "project/list", &runtimeprotocol.ListProjectsParams{}, &result)
			if len(result.Projects) != 2 || slices.ContainsFunc(result.Projects, func(project runtimeprotocol.Project) bool { return project.Directory == empty.Directory }) {
				t.Fatalf("project/list after delete = %+v", result)
			}
		}},
		{name: "create", run: func(t *testing.T) {
			directory := t.TempDir()
			params := runtimeprotocol.ProjectParams{ExecutorID: defs.LocalExecutorID, Directory: directory + "/."}
			var created, repeated runtimeprotocol.Project
			client.callResult(t, "project/create", &params, &created)
			params.Directory = directory
			client.callResult(t, "project/create", &params, &repeated)
			if created != repeated || created.Directory != directory || created.ExecutorID != defs.LocalExecutorID ||
				created.Name != filepath.Base(directory) || created.CreatedAt == 0 || created.HasConversations {
				t.Fatalf("project/create = %+v, repeated = %+v, want project for %s without a conversation", created, repeated, directory)
			}
			params.Directory = filepath.Join(directory, "missing")
			if result := client.call(t, "project/create", &params); result.Error == nil || result.Error.Code != runtimeprotocol.ErrorCodeInvalidParams {
				t.Fatalf("project/create missing directory = %+v, want invalid params", result)
			}
		}},
	} {
		t.Run(tt.name, tt.run)
	}
}
