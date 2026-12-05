package appserver

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

// listProjects 排序并分页返回本机 Executor 的项目。
func (c *appServerConnection) listProjects(ctx context.Context, params codexProjectListParams) (codexProjectListResult, error) {
	// 1. 解析排序参数；位置顺序使用创建顺序，活跃时间默认倒序。
	var result codexProjectListResult
	var sortByRecency bool
	defaultDirection := storage.DirectionAsc
	if params.SortKey == nil && params.SortDirection != nil {
		return result, &codexError{errorCodeInvalidParams, "sortDirection requires sortKey"}
	}
	if params.SortKey != nil {
		switch *params.SortKey {
		case "position":
		case "recencyAt":
			sortByRecency = true
			defaultDirection = storage.DirectionDesc
		default:
			return result, &codexError{errorCodeInvalidParams, "invalid sortKey: " + *params.SortKey}
		}
	}
	direction, err := getSortDirection(params.SortDirection, defaultDirection)
	if err != nil {
		return result, err
	}
	// 2. 读取本机项目；按活跃时间排序时，无活跃对话的项目一直放在末尾。
	projects, err := c.client.ListProjects(ctx, "local")
	if err != nil {
		return result, err
	}
	projects = slices.DeleteFunc(projects, func(project runtimeprotocol.Project) bool {
		return project.ExecutorID != defs.LocalExecutorID || project.Directory == ""
	})
	slices.SortFunc(projects, func(a, b runtimeprotocol.Project) int {
		order := cmp.Compare(a.CreatedAt, b.CreatedAt)
		if sortByRecency {
			if (a.LatestUpdatedAt == 0) != (b.LatestUpdatedAt == 0) {
				if a.LatestUpdatedAt == 0 {
					return 1
				}
				return -1
			}
			order = cmp.Or(cmp.Compare(a.LatestUpdatedAt, b.LatestUpdatedAt), order)
		}
		order = cmp.Or(order, cmp.Compare(a.Directory, b.Directory))
		if direction == storage.DirectionDesc {
			return -order
		}
		return order
	})
	// 3. 从上一页最后一个项目之后继续，只有仍有项目时才返回游标。
	if params.Cursor != nil {
		index := slices.IndexFunc(projects, func(project runtimeprotocol.Project) bool {
			return getCodexProjectID(defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}) == *params.Cursor
		})
		if index < 0 {
			return result, &codexError{errorCodeInvalidParams, "invalid cursor: " + *params.Cursor}
		}
		projects = projects[index+1:]
	}
	limit := min(len(projects), getHistoryPageLimit(params.Limit))
	result.Data = make([]codexProject, 0, limit)
	for _, project := range projects[:limit] {
		result.Data = append(result.Data, c.newCodexProject(project))
	}
	if limit < len(projects) {
		result.NextCursor = &result.Data[limit-1].ID
	}
	return result, nil
}

// createProject 将创建或导入的单根 Codex 项目登记为 OpenVaala 工作目录。
func (c *appServerConnection) createProject(ctx context.Context, params codexProjectCreateParams) (codexProjectResult, error) {
	// 1. 把唯一的客户端目录换算成 serve 本机路径。
	if len(params.Roots) != 1 || params.Roots[0].Path == "" {
		return codexProjectResult{}, &codexError{errorCodeInvalidParams, "OpenVaala projects require exactly one root directory"}
	}
	directory, ok := c.getServerPath(params.Roots[0].Path)
	if !ok {
		return codexProjectResult{}, &codexError{errorCodeInvalidParams, "project root directory is not mapped: " + params.Roots[0].Path}
	}
	// 2. 在本机 Executor 创建或读取项目，旧 serve 缺少方法时提示升级。
	project, err := c.client.CreateProject(ctx, defs.WorkLocation{ExecutorID: defs.LocalExecutorID, Directory: directory})
	if err != nil {
		var responseErr *runtimeclient.ResponseError
		if errors.As(err, &responseErr) && responseErr.Code == runtimeprotocol.ErrorCodeMethodNotFound {
			return codexProjectResult{}, &codexError{errorCodeInternal, "The OpenVaala serve does not support project/create yet; upgrade OpenVaala and restart serve."}
		}
		return codexProjectResult{}, err
	}
	// 3. 保存请求中的名称并返回项目。
	if params.Name != "" && params.Name != project.Name {
		location := defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}
		if err := c.client.SetProjectName(ctx, location, params.Name); err != nil {
			return codexProjectResult{}, err
		}
		project.Name = params.Name
	}
	return codexProjectResult{Project: c.newCodexProject(project)}, nil
}

// getProject 从本机项目列表定位指定的 Codex 项目。
func (c *appServerConnection) getProject(ctx context.Context, projectID string) (runtimeprotocol.Project, error) {
	// 1. 按工作位置生成的 ID 匹配项目；不存在时按 Codex 的格式返回错误。
	projects, err := c.client.ListProjects(ctx, "local")
	if err != nil {
		return runtimeprotocol.Project{}, err
	}
	for _, project := range projects {
		if project.ExecutorID == defs.LocalExecutorID && project.Directory != "" &&
			getCodexProjectID(defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}) == projectID {
			return project, nil
		}
	}
	return runtimeprotocol.Project{}, &codexError{errorCodeInvalidParams, "project not found: " + projectID}
}

// updateProject 校验根目录并修改项目名称。
func (c *appServerConnection) updateProject(ctx context.Context, params codexProjectUpdateParams) (codexProjectResult, error) {
	// 1. 定位项目，检查请求没有变更根目录。
	project, err := c.getProject(ctx, params.ProjectID)
	if err != nil {
		return codexProjectResult{}, err
	}
	if params.Roots != nil {
		if len(params.Roots) != 1 {
			return codexProjectResult{}, &codexError{errorCodeInvalidParams, "OpenVaala does not support changing project roots"}
		}
		if directory, ok := c.getServerPath(params.Roots[0].Path); !ok || directory != project.Directory {
			return codexProjectResult{}, &codexError{errorCodeInvalidParams, "OpenVaala does not support changing project roots"}
		}
	}
	// 2. 保存新名称并返回项目。
	if params.Name != nil && *params.Name != project.Name {
		location := defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}
		if err := c.client.SetProjectName(ctx, location, *params.Name); err != nil {
			return codexProjectResult{}, err
		}
		project.Name = *params.Name
	}
	return codexProjectResult{Project: c.newCodexProject(project)}, nil
}

// newCodexProject 将 OpenVaala 项目转换为 Codex 项目。
func (c *appServerConnection) newCodexProject(project runtimeprotocol.Project) codexProject {
	// 1. 用服务端工作位置生成 ID，根目录换算成客户端路径，时间转成 Unix 秒。
	location := defs.WorkLocation{ExecutorID: project.ExecutorID, Directory: project.Directory}
	updatedAt := cmp.Or(project.LatestUpdatedAt, project.CreatedAt) / 1000
	return codexProject{
		ID:        getCodexProjectID(location),
		Name:      project.Name,
		Roots:     []codexProjectRoot{{Path: c.pathMappings.GetClientPath(project.Directory, c.isWindowsClient)}},
		Metadata:  map[string]string{},
		CreatedAt: project.CreatedAt / 1000,
		UpdatedAt: updatedAt,
		RecencyAt: updatedAt,
	}
}
