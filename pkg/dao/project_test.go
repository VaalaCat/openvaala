package dao_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/VaalaCat/openvaala/pkg/dao"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/storage"
)

func TestProjectLifecycle(t *testing.T) {
	for _, tt := range []struct {
		name             string
		withConversation bool
		archivedAt       int64
		source           defs.ConversationSource
		wantDeleteErr    error
	}{
		{name: "empty"},
		{name: "active", withConversation: true, wantDeleteErr: dao.ErrProjectHasConversations},
		{name: "archived", withConversation: true, archivedAt: 1},
		{name: "other source", withConversation: true, source: defs.ConversationSourceWorld, wantDeleteErr: dao.ErrProjectHasConversations},
	} {
		t.Run(tt.name, func(t *testing.T) {
			q, m, _ := openDAO(t)
			ctx := t.Context()
			location := defs.WorkLocation{
				ExecutorID: "remote",
				Directory:  "/work/project/",
			}
			project, err := m.GetOrCreateProject(ctx, location)
			if err != nil || project.Name != "project" || project.CreatedAt <= 0 {
				t.Fatalf("GetOrCreateProject() = %+v, %v", project, err)
			}
			projects, err := q.ListProjects(ctx, "all")
			if err != nil || len(projects) != 1 || projects[0].Name != "project" || projects[0].CreatedAt <= 0 {
				t.Fatalf("ListProjects() = %+v, %v", projects, err)
			}
			createdAt := projects[0].CreatedAt
			if err := m.SetProjectName(ctx, location, ""); !errors.Is(err, dao.ErrProjectNameRequired) {
				t.Fatalf("SetProjectName(empty) = %v", err)
			}
			if err := m.SetProjectName(ctx, location, "Renamed"); err != nil {
				t.Fatal(err)
			}
			if project, err := m.GetOrCreateProject(ctx, location); err != nil || project.Name != "Renamed" || project.CreatedAt != createdAt {
				t.Fatalf("GetOrCreateProject(existing) = %+v, %v", project, err)
			}
			if project, err := m.GetOrCreateProject(ctx, defs.WorkLocation{ExecutorID: "remote"}); err != nil || project != (dao.Project{}) {
				t.Fatalf("GetOrCreateProject(unassigned) = %+v, %v", project, err)
			}
			id := defs.NewConversationID()
			if tt.withConversation {
				if err := m.SetConversation(ctx, defs.Conversation{
					ID:            id,
					RootSessionID: defs.NewSessionID(),
					ArchivedAt:    tt.archivedAt,
					Source:        tt.source,
					ExecutorSettings: defs.ExecutorSettings{
						DefaultExecutorID:    location.ExecutorID,
						WorkspaceDirectories: map[string]string{location.ExecutorID: location.Directory},
					},
				}); err != nil {
					t.Fatal(err)
				}
			}
			projects, err = q.ListProjects(ctx, "local")
			if err != nil || len(projects) != 1 || projects[0].HasConversations != (tt.wantDeleteErr != nil) ||
				(projects[0].LatestUpdatedAt != 0) != (tt.wantDeleteErr != nil && tt.source != defs.ConversationSourceWorld) {
				t.Fatalf("ListProjects(local) before delete = %+v, %v", projects, err)
			}
			if err := m.DeleteProject(ctx, location); !errors.Is(err, tt.wantDeleteErr) {
				t.Fatalf("DeleteProject() = %v, want %v", err, tt.wantDeleteErr)
			}
			projects, err = q.ListProjects(ctx, "all")
			if err != nil || tt.wantDeleteErr != nil && (len(projects) != 1 || projects[0].Name != "Renamed" || projects[0].CreatedAt != createdAt) || tt.wantDeleteErr == nil && len(projects) != 0 {
				t.Fatalf("ListProjects() after delete = %+v, %v", projects, err)
			}
			if tt.archivedAt != 0 {
				if record, found, err := q.GetConversation(ctx, id); err != nil || !found || record.ArchivedAt != tt.archivedAt {
					t.Fatalf("archived conversation after deleting project = %+v, %v, %v", record, found, err)
				}
			}
		})
	}
}

// TestListProjectsSourceAndOrder 检查来源只影响活跃时间，归档不算活跃、未归属固定在最后。
func TestListProjectsSourceAndOrder(t *testing.T) {
	query, mutation, records := openDAO(t)
	for _, row := range []struct {
		directory string
		created   int64
	}{
		{directory: "/older", created: 10},
		{directory: "/newer", created: 20},
		{directory: "/local", created: 30},
		{directory: "/world", created: 40},
	} {
		// 用固定创建时间写入索引，时间接近时也不会依赖机器调度。
		key := storage.RecordKey(`["local","` + row.directory + `"]`)
		payload := fmt.Appendf(nil, `{"executor_id":"local","directory":%q,"name":%q,"created_at":%d}`, row.directory, row.directory, row.created)
		if err := records.Set(t.Context(), "project", storage.Record{
			Key:       key,
			UpdatedAt: row.created,
			Payload:   payload,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range []struct {
		id        defs.ConversationID
		directory string
		source    defs.ConversationSource
		time      int64
		archived  bool
	}{
		{id: "local-old", directory: "/local", time: 90},
		{id: "local-new", directory: "/local", time: 100},
		{id: "world", directory: "/world", source: "world", time: 200},
		{id: "archived", directory: "/newer", source: "world", time: 300, archived: true},
		{id: "unassigned", source: "world", time: 400},
	} {
		conversation := defs.Conversation{
			ID:               row.id,
			RootSessionID:    defs.NewSessionID(),
			Source:           row.source,
			ExecutorSettings: defs.ExecutorSettings{WorkspaceDirectories: map[string]string{"local": row.directory}},
		}
		namespace := dao.ConversationNamespace
		if row.archived {
			conversation.ArchivedAt = 1
			namespace = dao.ArchivedConversationNamespace
		}
		if err := mutation.SetConversation(t.Context(), conversation); err != nil {
			t.Fatal(err)
		}
		payload := getStoredPayload(t, records, namespace, storage.RecordKey(row.id))
		if err := records.Set(t.Context(), namespace, storage.Record{
			Key:       storage.RecordKey(row.id),
			UpdatedAt: row.time,
			Payload:   payload,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		source          string
		wantDirectories []string
		wantTimes       []int64
	}{
		{source: "local", wantDirectories: []string{"/local", "/world", "/newer", "/older", ""}, wantTimes: []int64{100, 0, 0, 0, 0}},
		{source: "world", wantDirectories: []string{"/world", "/local", "/newer", "/older", ""}, wantTimes: []int64{200, 0, 0, 0, 400}},
		{source: "all", wantDirectories: []string{"/world", "/local", "/newer", "/older", ""}, wantTimes: []int64{200, 100, 0, 0, 400}},
	} {
		t.Run(tt.source, func(t *testing.T) {
			projects, err := query.ListProjects(t.Context(), tt.source)
			var directories []string
			var times []int64
			for _, project := range projects {
				directories = append(directories, project.Directory)
				times = append(times, project.LatestUpdatedAt)
			}
			if err != nil || !slices.Equal(directories, tt.wantDirectories) || !slices.Equal(times, tt.wantTimes) {
				t.Fatalf("ListProjects(%q) = %+v, %v", tt.source, projects, err)
			}
		})
	}
}
