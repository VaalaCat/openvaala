package conversation

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// ForkConversationRequest 是 ForkConversation 的参数。BeforeTurnID 和 LastTurnID 最多填一个；
// 都不填时复制到最后一条已保存的 Item，包括还在运行的轮次已保存的部分。
type ForkConversationRequest struct {
	// Source 是来源对话记录（已保存，可以已归档）。
	Source defs.Conversation
	// SourceQuery 读来源对话；ConversationOpt 的 Query、Mutation 读写分叉出的对话。
	SourceQuery dao.Query
	// SourceSession 是调用方已定位的来源会话。
	SourceSession defs.Session
	// ForkedConversationID 是分叉出的新对话 ID；为空时生成。
	ForkedConversationID defs.ConversationID
	// BeforeTurnID 非空时复制到这一轮之前，不含这一轮；回退重来时用。
	BeforeTurnID defs.TurnID
	// LastTurnID 非空时复制到这一轮，含这一轮；这一轮还在运行时只复制已保存的部分。
	LastTurnID defs.TurnID
	// AgentName 是新根 Session 的 Agent；空值时沿用来源 Agent。
	AgentName string
	// Model 是新根 Session 的模型；零值时使用目标 Agent 的默认模型。
	Model defs.ModelSelection
	// ExecutorSettings 原样存进新对话。
	ExecutorSettings defs.ExecutorSettings
}

// forkPageSize 是分叉时每次读 Turn 记录、读 Item 和写 Item 的条数。
const forkPageSize = 256

// ForkConversation 复制来源 Session 选中轮次的历史和 Turn 记录，保存成新的分叉对话，返回新对话记录。
func ForkConversation(ctx context.Context, request *ForkConversationRequest, opt *ConversationOpt) (defs.Conversation, error) {
	// 1. 校验定义，选择新根 Session 的 Agent 和模型。
	if err := validateConversationDependencies(opt); err != nil {
		return defs.Conversation{}, err
	}
	if err := validateConversationDefinitions(opt.Definitions); err != nil {
		return defs.Conversation{}, err
	}
	agentDefinitions, models, err := validateConversationConfig(ctx, opt.Definitions, nil, nil)
	if err != nil {
		return defs.Conversation{}, err
	}
	source := request.Source
	sourceSession := request.SourceSession
	agentName := cmp.Or(request.AgentName, sourceSession.AgentName)
	definition, found := agentDefinitions[agentName]
	if !found {
		return defs.Conversation{}, fmt.Errorf("unknown agent %q", agentName)
	}
	if definition.Type.IsExternal() {
		return defs.Conversation{}, fmt.Errorf("root agent %q is not native", agentName)
	}
	selection, err := getRequestedModelSelection(models, request.Model, definition)
	if err != nil {
		return defs.Conversation{}, err
	}

	// 2. 按截取点读取来源会话的轮次和历史。
	keptTurns, items, err := loadForkHistory(ctx, request.SourceQuery, sourceSession, request.BeforeTurnID, request.LastTurnID)
	if err != nil {
		return defs.Conversation{}, err
	}

	// 3. 最近的摘要覆盖到的 Item 前面还有历史时，只从这个 Item 开始复制，并在最前面写一条 SessionFork，指向来源里没复制的那段。
	start := 0
	var copied []*defs.Item
	if boundary := getSummaryBoundaryIndex(items); boundary >= 0 && items[boundary].Ordinal > 1 {
		start = boundary
		copied = append(copied, &defs.Item{
			ID:   defs.NewItemID(),
			Kind: defs.ItemSessionFork,
			SessionFork: &defs.SessionFork{
				SourceSessionID:      sourceSession.ID,
				SourceConversationID: source.ID,
				SourceEndOrdinal:     int64(items[boundary].Ordinal),
			},
		})
	}
	for _, logged := range items[start:] {
		copied = append(copied, logged.Item)
	}
	// 4. 统计保留轮次里的全部消息数，没复制、由 SessionFork 指向来源的那段也算。
	messageCount := 0
	for _, logged := range items {
		if defs.IsConversationMessage(logged.Item) {
			messageCount++
		}
	}

	// 5. 依次保存新根 Session、Item、Turn，最后保存对话记录；中途失败时返回错误，已写入的数据留着。
	record := defs.Conversation{
		ID:               cmp.Or(request.ForkedConversationID, defs.NewConversationID()),
		RootSessionID:    defs.NewSessionID(),
		ExecutorSettings: request.ExecutorSettings,
		Title:            source.Title,
		MessageCount:     messageCount,
		ForkedFromID:     source.ID,
	}
	root := defs.Session{
		ID:             record.RootSessionID,
		ConversationID: record.ID,
		AgentName:      agentName,
		Model:          selection,
	}
	if err := opt.Mutation.SetSession(ctx, root); err != nil {
		return defs.Conversation{}, fmt.Errorf("fork Conversation %s into %s: save root Session %s: %w", source.ID, record.ID, root.ID, err)
	}
	for batch := range slices.Chunk(copied, forkPageSize) {
		if _, err := opt.Mutation.AppendItems(ctx, record.ID, root.ID, batch...); err != nil {
			return defs.Conversation{}, fmt.Errorf("fork Conversation %s into %s: copy Items: %w", source.ID, record.ID, err)
		}
	}
	// 分叉只保留已保存的历史；未完成轮的副本在截取位置结束。
	for _, turn := range keptTurns {
		turn.ConversationID, turn.SessionID = record.ID, root.ID
		if turn.Status == defs.TurnStatusRunning {
			turn.Status = defs.TurnStatusInterrupted
			turn.Error = "unfinished turn was not continued in the fork"
			for _, row := range items {
				if row.Item.TurnID == turn.ID {
					if turn.ItemsRange.FirstOrdinal == 0 {
						turn.ItemsRange.FirstOrdinal = uint64(row.Ordinal)
					}
					turn.ItemsRange.LastOrdinal = uint64(row.Ordinal)
				}
			}
		}
		if err := opt.Mutation.SetTurn(ctx, turn); err != nil {
			return defs.Conversation{}, fmt.Errorf("fork Conversation %s into %s: copy Turn %s: %w", source.ID, record.ID, turn.ID, err)
		}
	}
	if err := opt.Mutation.SetConversation(ctx, record); err != nil {
		return defs.Conversation{}, fmt.Errorf("fork Conversation %s into %s: save record: %w", source.ID, record.ID, err)
	}
	return record, nil
}

// selectForkTurns 选择分叉要复制的 Turn。
func selectForkTurns(turns []defs.Turn, beforeTurnID, lastTurnID defs.TurnID) ([]defs.Turn, error) {
	// 1. 在按开始顺序排列的 Turn 中，按 beforeTurnID、lastTurnID 定位截取点，都不给时取全部；指定的轮次找不到时返回错误。
	var end int
	switch {
	case beforeTurnID != "":
		end = slices.IndexFunc(turns, func(turn defs.Turn) bool { return turn.ID == beforeTurnID })
		if end < 0 {
			return nil, ErrForkTurnNotFound
		}
	case lastTurnID != "":
		index := slices.IndexFunc(turns, func(turn defs.Turn) bool { return turn.ID == lastTurnID })
		if index < 0 {
			return nil, ErrForkTurnNotFound
		}
		end = index + 1
	default:
		end = len(turns)
	}
	return turns[:end], nil
}

// loadForkHistory 从来源会话自己的历史库选出截止轮及其日志，供原生复制和外部文本摘要共用。
func loadForkHistory(ctx context.Context, query dao.Query, record defs.Session, before, last defs.TurnID) ([]defs.Turn, []dao.LoggedItem, error) {
	// 1. 检查请求是否同时给出两个截取点。
	if before != "" && last != "" {
		return nil, nil, ErrForkBoundaryConflict
	}
	// 2. 按开始顺序分页读出来源的全部 Turn，按请求选出保留的轮次。
	var turns []defs.Turn
	turnRequest := dao.ListTurnsRequest{
		SessionID: record.ID,
		Order:     storage.Order{Direction: storage.DirectionAsc},
		Limit:     forkPageSize,
	}
	for {
		page, err := query.ListTurns(ctx, turnRequest)
		if err != nil {
			return nil, nil, fmt.Errorf("read Turns of Conversation %s: %w", record.ConversationID, err)
		}
		turns = append(turns, page.Items...)
		if page.Next == (dao.RecordCursor[defs.TurnID]{}) {
			break
		}
		turnRequest.Cursor = page.Next
	}
	keptTurns, err := selectForkTurns(turns, before, last)
	if err != nil {
		return nil, nil, err
	}

	// 3. 保留子会话从祖先继承的前缀，遇到截止范围之外的来源轮次时停止。
	excluded := make(map[defs.TurnID]bool)
	for _, turn := range turns[len(keptTurns):] {
		excluded[turn.ID] = true
	}
	var items []dao.LoggedItem
	itemRequest := dao.ListItemsRequest{
		ConversationID: record.ConversationID,
		SessionID:      record.ID,
		Order:          storage.DirectionAsc,
		Limit:          forkPageSize,
	}
	for {
		page, err := query.ListItems(ctx, itemRequest)
		if err != nil {
			return nil, nil, fmt.Errorf("read history of Conversation %s: %w", record.ConversationID, err)
		}
		end := slices.IndexFunc(page.Items, func(logged dao.LoggedItem) bool { return excluded[logged.Item.TurnID] })
		if end >= 0 {
			items = append(items, page.Items[:end]...)
			break
		}
		items = append(items, page.Items...)
		if page.Next == 0 {
			break
		}
		itemRequest.Cursor = page.Next
	}

	// 4. 截取点之前没有 Turn 且没有分叉标记之外的 Item 时返回 ErrNothingToFork。
	if len(keptTurns) == 0 && !slices.ContainsFunc(items, func(logged dao.LoggedItem) bool {
		return logged.Item.Kind != defs.ItemSessionFork
	}) {
		return nil, nil, ErrNothingToFork
	}

	// 5. 校验 Item 序号从 1 起连续，且每个保留轮次的 Item 都读全了。
	for index, logged := range items {
		if logged.Ordinal != storage.Ordinal(index+1) {
			return nil, nil, fmt.Errorf("fork Conversation %s: source history is incomplete at ordinal %d", record.ConversationID, index+1)
		}
	}
	for _, turn := range keptTurns {
		if turn.ItemsRange.LastOrdinal > uint64(len(items)) {
			return nil, nil, fmt.Errorf("fork Conversation %s: source history is incomplete for Turn %s", record.ConversationID, turn.ID)
		}
	}

	return keptTurns, items, nil
}

// GetForkHistorySummary 读取来源会话的选中轮次并返回历史正文。
func GetForkHistorySummary(ctx context.Context, query dao.Query, record defs.Session, before, last defs.TurnID) (string, error) {
	// 1. 读出截止轮次的 Item。
	_, rows, err := loadForkHistory(ctx, query, record, before, last)
	if err != nil {
		return "", err
	}
	items := make([]*defs.Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, row.Item)
	}
	// 2. 按模型上下文规则选择原生历史，再渲染正文。
	if record.External == nil {
		items, err = defs.SelectContextHistoryItems(items)
		if err != nil {
			return "", err
		}
	}
	return renderChatHistorySummary(items), nil
}
