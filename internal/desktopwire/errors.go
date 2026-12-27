package desktopwire

import (
	"encoding/json"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

const ProcessErrorPrefix = "openvaala-envd-error: "

// ProcessVersionPrefix 标记启动方写出的版本和路径，两者用制表符分隔。
const ProcessVersionPrefix = "openvaala-envd-version: "

// DesktopHostVersionReporter 接收一次内置桌面采集的版本信息。
type DesktopHostVersionReporter interface {
	// ReportDesktopHostVersion 交付版本和支持原地升级的路径；未知时为空。
	ReportDesktopHostVersion(envdVersion, envdPath string)
}

// ── Desktop 接入错误 ──

// DesktopError 是桌面打不开或中途断开的原因，面板按 Code 选择文案和按钮。
type DesktopError struct {
	Code    DesktopErrorCode `json:"code"`
	Message string           `json:"message"`
	// InstallCommand 是在那台机器上补装软件的命令，不需要安装时为空。
	InstallCommand string `json:"install_command,omitempty"`
}

// Error 返回 Message。
func (e *DesktopError) Error() string { return e.Message }

// SanitizeInstallCommand 只保留本项目提供的安装命令。
func (e *DesktopError) SanitizeInstallCommand() {
	switch e.Code {
	case DesktopErrorEnvdMissing:
		e.InstallCommand = defs.GetEnvdInstallCommand(defs.GetBuildVersion())
	case DesktopErrorEnvironmentMissing:
		if !defs.IsDesktopEnvironmentInstallCommand(e.InstallCommand) {
			e.InstallCommand = ""
		}
	default:
		e.InstallCommand = ""
	}
}

// EnvdCommandError 是宿主程序输出到 stderr 的单行桌面错误。
type EnvdCommandError struct{ *DesktopError }

// Error 返回供服务端解析的错误行。
func (e EnvdCommandError) Error() string {
	// 1. 将桌面错误编码为一行 JSON。
	data, _ := json.Marshal(e.DesktopError)
	return ProcessErrorPrefix + string(data)
}

// Unwrap 返回命令报告的桌面错误。
func (e EnvdCommandError) Unwrap() error { return e.DesktopError }

// DesktopErrorCode 标识面板接入失败的原因。
type DesktopErrorCode string

const (
	// DesktopErrorNotSupported 这个 Executor 或系统不支持打开桌面。
	DesktopErrorNotSupported DesktopErrorCode = "not_supported"
	// DesktopErrorEnvdMissing 那台机器上没有 openvaala-envd。
	DesktopErrorEnvdMissing DesktopErrorCode = "envd_missing"
	// DesktopErrorEnvironmentMissing 没有已登录的桌面，也没装 Xvfb 和 XFCE。
	DesktopErrorEnvironmentMissing DesktopErrorCode = "environment_missing"
	// DesktopErrorVersionMismatch 客户端和 envd 的 GDS1 版本不同。
	DesktopErrorVersionMismatch DesktopErrorCode = "version_mismatch"
	// DesktopErrorPermissionRequired 系统没有授权录屏或操作。
	DesktopErrorPermissionRequired DesktopErrorCode = "permission_required"
	// DesktopErrorPasswordRejected VNC 密码不对。
	DesktopErrorPasswordRejected DesktopErrorCode = "password_rejected"
	// DesktopErrorConnectFailed 连不上 VNC server 或 SSH 机器。
	DesktopErrorConnectFailed DesktopErrorCode = "connect_failed"
	// DesktopErrorConnectionLost 已经打开的桌面断开了，包括客户端发来的数据超过队列上限。
	DesktopErrorConnectionLost DesktopErrorCode = "connection_lost"
)
