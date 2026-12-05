package dao

import "github.com/VaalaCat/openvaala/pkg/defs"

// ── 项目记录与查询结果 ──

// Project 是项目列表中的一条；目录为空表示未归属。
type Project struct {
	ExecutorID      string `json:"executor_id"`
	Directory       string `json:"directory"`
	Name            string `json:"name"`
	LatestUpdatedAt int64  `json:"latest_updated_at"`
	CreatedAt       int64  `json:"created_at"`
	// HasConversations 表示任何来源仍有未归档对话。
	HasConversations bool `json:"has_conversations"`
}

// projectRecord 是项目日志与索引保存的内容。
type projectRecord struct {
	defs.WorkLocation
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
}

// ── 项目日志 ──

// projectMetadataEntry 保存项目的新记录或删除的位置。
type projectMetadataEntry struct {
	Project *projectRecord     `json:"project,omitempty"`
	Deleted *defs.WorkLocation `json:"deleted,omitempty"`
}
