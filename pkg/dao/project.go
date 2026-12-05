package dao

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

const (
	projectNamespace                    = "project"
	projectKeyField                     = "project_key"
	projectLogPath   storage.StreamPath = "catalog"
)

var (
	// ErrProjectNotFound 表示位置没有可改名的项目。
	ErrProjectNotFound = errors.New("project not found")
	// ErrProjectHasConversations 表示项目还有未归档对话。
	ErrProjectHasConversations = errors.New("project still has conversations")
	// ErrProjectNameRequired 表示项目名字不能为空。
	ErrProjectNameRequired = errors.New("project name is required")
)

// projectDAOImpl 读写项目日志、索引和项目下的对话位置索引。
type projectDAOImpl struct {
	records storage.RecordStorage
	logs    storage.LogStorage
	// projectWrites 串行执行项目的查找、追加日志和更新索引。
	projectWrites sync.Mutex
}

// GetOrCreateProject 读出项目，不存在时按目录末段取名并保存。
func (d *projectDAOImpl) GetOrCreateProject(ctx context.Context, location defs.WorkLocation) (Project, error) {
	// 1. 对同一份项目日志和索引串行执行查找和创建。
	d.projectWrites.Lock()
	defer d.projectWrites.Unlock()
	record, _, err := d.getOrCreateProject(ctx, location)
	return record.getProject(), err
}

// getOrCreateProject 返回项目及本次是否补建，由项目写入或独占 reindex 调用。
func (d *projectDAOImpl) getOrCreateProject(ctx context.Context, location defs.WorkLocation) (projectRecord, bool, error) {
	// 1. 跳过未归属；已存在的项目返回原记录。
	key := getProjectKey(location)
	if key == "" {
		return projectRecord{}, false, nil
	}
	stored, found, err := d.records.Get(ctx, projectNamespace, key)
	if err != nil {
		return projectRecord{}, false, fmt.Errorf("get project %q: %w", key, err)
	}
	if found {
		project, err := decodePayload[projectRecord](stored.Payload)
		return project, false, err
	}
	// 2. 目录末段作为初始名字，创建时间取第一条日志的追加时间。
	project := projectRecord{
		WorkLocation: location,
		Name:         path.Base(location.Directory),
	}
	if err := d.saveProjectMetadata(ctx, projectMetadataEntry{Project: &project}); err != nil {
		return projectRecord{}, false, err
	}
	return project, true, nil
}

// SetProjectName 给已有项目改名，保留位置和创建时间。
func (d *projectDAOImpl) SetProjectName(ctx context.Context, location defs.WorkLocation, name string) error {
	// 1. 检查新名字，按位置读项目。
	if strings.TrimSpace(name) == "" {
		return ErrProjectNameRequired
	}
	d.projectWrites.Lock()
	defer d.projectWrites.Unlock()
	key := getProjectKey(location)
	if key == "" {
		return ErrProjectNotFound
	}
	record, found, err := d.records.Get(ctx, projectNamespace, key)
	if err != nil {
		return fmt.Errorf("get project %q: %w", key, err)
	}
	if !found {
		return ErrProjectNotFound
	}
	project, err := decodePayload[projectRecord](record.Payload)
	if err != nil {
		return err
	}
	// 2. 仅在名字变化时保存。
	if project.Name == name {
		return nil
	}
	project.Name = name
	return d.saveProjectMetadata(ctx, projectMetadataEntry{Project: &project})
}

// DeleteProject 删除没有未归档对话的项目；不存在时不写日志。
func (d *projectDAOImpl) DeleteProject(ctx context.Context, location defs.WorkLocation) error {
	// 1. 查项目；未归属不是项目。
	key := getProjectKey(location)
	if key == "" {
		return ErrProjectNotFound
	}
	d.projectWrites.Lock()
	defer d.projectWrites.Unlock()
	_, found, err := d.records.Get(ctx, projectNamespace, key)
	if err != nil {
		return fmt.Errorf("get project %q: %w", key, err)
	}
	if !found {
		return nil
	}
	// 2. 按全部来源查未归档对话。
	_, occupied, err := d.getLatestProjectConversation(ctx, key, storage.RecordFilter{})
	if err != nil {
		return err
	}
	if occupied {
		return ErrProjectHasConversations
	}
	// 3. 追加删除日志，再删索引。
	return d.saveProjectMetadata(ctx, projectMetadataEntry{Deleted: &location})
}

// ListProjects 列出全部项目，按筛选后的未归档对话更新时间排序，未归属固定放在最后。
func (d *projectDAOImpl) ListProjects(ctx context.Context, source string) ([]Project, error) {
	// 1. 逐页读取项目；来源只用于活跃时间，能否删除看全部来源。
	filter, err := getConversationSourceFilter(source)
	if err != nil {
		return nil, err
	}
	projects := []Project{}
	request := storage.ListRecordsRequest{
		Namespace: projectNamespace,
		Limit:     scanPageSize,
	}
	for {
		page, err := d.records.List(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		for _, stored := range page.Items {
			record, err := decodePayload[projectRecord](stored.Payload)
			if err != nil {
				return nil, fmt.Errorf("decode project %q: %w", stored.Key, err)
			}
			project := record.getProject()
			project.LatestUpdatedAt, project.HasConversations, err = d.getProjectActivity(ctx, stored.Key, filter)
			if err != nil {
				return nil, err
			}
			projects = append(projects, project)
		}
		if page.Next == (storage.RecordCursor{}) {
			break
		}
		request.Cursor = page.Next
	}
	// 2. 活跃时间倒序；没有活跃时间的项目按创建时间倒序，同分时沿用索引键顺序。
	slices.SortStableFunc(projects, func(a, b Project) int {
		if a.LatestUpdatedAt == 0 && b.LatestUpdatedAt == 0 {
			return cmp.Compare(b.CreatedAt, a.CreatedAt)
		}
		return cmp.Compare(b.LatestUpdatedAt, a.LatestUpdatedAt)
	})
	// 3. 任一来源有未归档的未归属对话就加一组；来源只决定它的活跃时间。
	latest, occupied, err := d.getProjectActivity(ctx, "", filter)
	if err != nil {
		return nil, err
	}
	if occupied {
		projects = append(projects, Project{LatestUpdatedAt: latest, HasConversations: true})
	}
	return projects, nil
}

// getProjectActivity 同时返回按来源筛选的活跃时间和全部来源的占用情况。
func (d *projectDAOImpl) getProjectActivity(ctx context.Context, key storage.RecordKey, filter storage.RecordFilter) (int64, bool, error) {
	// 1. 筛选结果已占用时，不重复查询全部来源。
	latest, occupied, err := d.getLatestProjectConversation(ctx, key, filter)
	if err != nil || occupied || len(filter.Conditions) == 0 {
		return latest, occupied, err
	}
	// 2. 当前来源没有对话时，查其他来源是否占用。
	_, occupied, err = d.getLatestProjectConversation(ctx, key, storage.RecordFilter{})
	return latest, occupied, err
}

// getLatestProjectConversation 查询位置内最新一条匹配的未归档对话。
func (d *projectDAOImpl) getLatestProjectConversation(ctx context.Context, key storage.RecordKey, filter storage.RecordFilter) (int64, bool, error) {
	// 1. 组合位置和来源条件，按更新时间倒序取一条。
	filter.Conditions = append(filter.Conditions, getProjectKeyCondition(key))
	page, err := d.records.List(ctx, storage.ListRecordsRequest{
		Namespace: ConversationNamespace,
		Filter:    filter,
		Order: storage.Order{
			By:        storage.OrderByUpdatedAt,
			Direction: storage.DirectionDesc,
		},
		Limit: 1,
	})
	if err != nil {
		return 0, false, fmt.Errorf("get project %q latest conversation: %w", key, err)
	}
	if len(page.Items) == 0 {
		return 0, false, nil
	}
	return page.Items[0].UpdatedAt, true, nil
}

// saveProjectMetadata 先追加项目日志，再应用到项目索引。
func (d *projectDAOImpl) saveProjectMetadata(ctx context.Context, entry projectMetadataEntry) error {
	// 1. 保存完整的新记录或删除位置，索引失败时日志留给 reindex。
	payload, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode project metadata: %w", err)
	}
	lines, err := d.logs.Append(ctx, projectLogPath, MetadataStreamID, payload)
	if err != nil {
		return fmt.Errorf("append project metadata: %w", err)
	}
	if err := d.indexProjectMetadata(ctx, entry, lines[0].UpdatedAt); err != nil {
		return fmt.Errorf("project metadata saved; index not updated: %w", err)
	}
	return nil
}

// indexProjectMetadata 把一条项目日志应用到索引。
func (d *projectDAOImpl) indexProjectMetadata(ctx context.Context, entry projectMetadataEntry, updatedAt int64) error {
	// 1. 删除和保存只允许给出一个，且项目目录不能为空。
	switch {
	case entry.Deleted != nil && entry.Project == nil && entry.Deleted.Directory != "":
		return d.records.Delete(ctx, projectNamespace, getProjectKey(*entry.Deleted))
	case entry.Project != nil && entry.Deleted == nil && entry.Project.Directory != "" && entry.Project.Name != "":
		project := entry.Project
		if project.CreatedAt == 0 {
			project.CreatedAt = updatedAt
		}
		payload, err := json.Marshal(project)
		if err != nil {
			return err
		}
		return d.records.Set(ctx, projectNamespace, storage.Record{
			Key:       getProjectKey(project.WorkLocation),
			UpdatedAt: updatedAt,
			Payload:   payload,
		})
	default:
		return errors.New("invalid project metadata")
	}
}

// rebuildProjectIndex 清空索引后按追加顺序重放项目日志。
func (d *projectDAOImpl) rebuildProjectIndex(ctx context.Context) error {
	// 1. 清空项目索引，准备逐页读日志。
	if err := d.records.DeleteRange(ctx, projectNamespace, "", ""); err != nil {
		return fmt.Errorf("clear project index: %w", err)
	}
	request := storage.ListLogEntriesRequest{
		Path:     projectLogPath,
		StreamID: MetadataStreamID,
		Limit:    scanPageSize,
	}
	// 2. 依次应用新建、改名和删除；损坏时报告序号并停止。
	for {
		page, err := d.logs.List(ctx, request)
		if err != nil {
			return fmt.Errorf("list project metadata: %w", err)
		}
		for _, line := range page.Items {
			entry, err := decodePayload[projectMetadataEntry](line.Payload)
			if err == nil {
				err = d.indexProjectMetadata(ctx, entry, line.UpdatedAt)
			}
			if err != nil {
				return fmt.Errorf("project metadata ordinal %d: %w", line.Ordinal, err)
			}
		}
		if page.Next == 0 {
			return nil
		}
		request.Cursor = page.Next
	}
}
