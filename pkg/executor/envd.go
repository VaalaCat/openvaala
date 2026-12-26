package executor

import (
	"context"
	"errors"

	"github.com/VaalaCat/openvaala/internal/envdlink"
	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/workspace"
)

type envdExecutorImpl struct {
	definition  *defs.ExecutorDefinition
	machine     *defs.EnvdMachineInfo
	connections envdlink.EnvdConnections
}

// NewEnvdExecutor 使用 Runtime 的连接集合创建 Executor。
func NewEnvdExecutor(definition *defs.ExecutorDefinition, machine *defs.EnvdMachineInfo, connections envdlink.EnvdConnections) Executor {
	return &envdExecutorImpl{definition: definition, machine: machine, connections: connections}
}

// GetDefinition 返回配置和目前生效的权限。
func (e *envdExecutorImpl) GetDefinition() *defs.ExecutorDefinition {
	definition := *e.definition
	if e.connections != nil {
		if connection, ok := e.connections.GetConnection(definition.ID); ok {
			definition.Capabilities, definition.WorkspaceDirectory = connection.GetCapabilities()
		} else {
			definition.Capabilities = nil
		}
	}
	return &definition
}
func (e *envdExecutorImpl) NewWorkspace(_ context.Context, request *NewWorkspaceRequest) (workspace.Workspace, error) {
	if e.machine == nil || e.connections == nil {
		return nil, errors.New("envd machine has not connected")
	}
	connection, ok := e.connections.GetConnection(e.definition.ID)
	if !ok {
		return nil, errors.New(envdlink.RemovedMessage)
	}
	opt := workspace.NewEnvdWorkspaceOpt(request.RootDirectory, connection)
	opt.Machine = *e.machine
	opt.BrowserSessionName = request.BrowserSessionName
	return workspace.NewEnvdWorkspace(opt)
}

// GetEnvdExecutorStatus 返回反向机器的状态；其他执行器返回空。
func GetEnvdExecutorStatus(executor Executor) (defs.EnvdStatus, <-chan struct{}) {
	e, ok := executor.(*envdExecutorImpl)
	if !ok {
		return "", nil
	}
	if e.connections != nil {
		if connection, ok := e.connections.GetConnection(e.definition.ID); ok {
			return connection.GetStatus()
		}
	}
	return defs.EnvdNeverConnected, nil
}
