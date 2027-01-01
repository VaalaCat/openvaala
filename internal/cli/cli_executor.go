package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/runtime"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/spf13/cobra"
)

func newExecutorCommand() *cobra.Command {
	command := &cobra.Command{Use: "executor", Short: "List execution environments"}
	addRuntimeCommandFlags(command.PersistentFlags())
	var refreshTools bool
	list := &cobra.Command{
		Use: "ls", Args: cobra.NoArgs,
		RunE: BuildCLIHandler(func(ctx context.Context, app *AppArgs) error {
			return runRuntimeCommand(ctx, app, func(ctx context.Context, client runtimeclient.Client, conn runtimeConnection, _ string) error {
				result, err := client.ListConversationExecutors(ctx, &runtimeprotocol.ListExecutorsParams{
					ConversationID: conn.ConversationID, RefreshTools: refreshTools,
				})
				if err != nil {
					return err
				}
				for _, info := range result.Executors {
					label := info.ID
					if info.ID == result.DefaultExecutorID {
						label += " (default)"
					}
					fmt.Fprintln(app.Stdout, label, info.Kind, info.WorkspaceDirectory, info.Description)
				}
				return nil
			})
		}),
	}
	list.Flags().String("conversation", "", "conversation ID")
	list.Flags().BoolVar(&refreshTools, "refresh-tools", false, "accepted for parity with list_executors (no active model turn)")
	command.AddCommand(list, newExecutorToolCommand())
	return command
}

func newExecutorToolCommand() *cobra.Command {
	command := &cobra.Command{
		Use: "tool <name> [arguments-json]", Args: cobra.RangeArgs(1, 2),
		RunE: buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
			params := runtimeprotocol.CallExecutorToolParams{Name: args[0]}
			if len(args) == 2 {
				if !json.Valid([]byte(args[1])) {
					return errors.New(`tool arguments must be valid JSON, e.g. openvaala executor tool read_file '{"path":"README.md"}'`)
				}
				params.Arguments = json.RawMessage(args[1])
			}
			return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, conn runtimeConnection, _ string) error {
				params.CollaborationSource = collaborationSource(conn)
				result, err := client.CallExecutorTool(ctx, &params)
				if err != nil {
					return err
				}
				if result.Error != nil {
					text := result.Error.Message
					if result.Error.Code != "" {
						text = "[" + result.Error.Code + "] " + text
					}
					if trimmed := bytes.TrimSpace(result.Content); len(trimmed) != 0 && string(trimmed) != "null" {
						text += "\nPartial result: " + string(trimmed)
					}
					return errors.New(text)
				}
				if len(result.Images) > 0 {
					return json.NewEncoder(app.Stdout).Encode(result)
				}
				_, err = fmt.Fprintln(app.Stdout, string(result.Content))
				return err
			})
		}),
	}
	command.Flags().String("conversation", "", "conversation ID")
	return command
}

func newExecCommand() *cobra.Command {
	var executorID, cwd string
	command := &cobra.Command{
		Use: "exec --executor <id> -- <command> [args...]", Short: "Run a command on an executor",
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 0 || len(args) == 0 {
				return errors.New("exec requires a command after --")
			}
			return nil
		},
		RunE: buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
			return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, conn runtimeConnection, _ string) error {
				result, err := client.Exec(ctx, &runtime.ExecutorExecRequest{
					ConversationID: conn.ConversationID, ExecutorID: executorID, Cwd: cwd,
					Command: args[0], Args: args[1:],
				})
				if err != nil {
					return err
				}
				_, stdoutErr := io.WriteString(app.Stdout, result.Stdout)
				_, stderrErr := io.WriteString(app.Stderr, result.Stderr)
				if result.ExitCode != 0 {
					return fmt.Errorf("command exited with status %d", result.ExitCode)
				}
				return errors.Join(stdoutErr, stderrErr)
			})
		}),
	}
	flags := command.Flags()
	addRuntimeCommandFlags(flags)
	flags.StringVar(&executorID, "executor", "", "executor ID")
	flags.StringVar(&cwd, "cwd", "", "working directory")
	flags.String("conversation", "", "conversation ID")
	_ = command.MarkFlagRequired("executor")
	return command
}

// newCopyCommand 注册两个 Executor 间的文件复制命令。
func newCopyCommand() *cobra.Command {
	var overwrite bool
	var cwd string
	command := &cobra.Command{
		Use: "cp <executor:path> <executor:path>", Short: "Copy one file between executors", Args: cobra.ExactArgs(2),
		RunE: buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
			// 1. 拆分机器名和路径，保留盘符和末尾分隔符。
			source, sourcePath, sourceErr := splitExecutorCopyPath(args[0])
			target, targetPath, targetErr := splitExecutorCopyPath(args[1])
			if err := errors.Join(sourceErr, targetErr); err != nil {
				return err
			}
			return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, conn runtimeConnection, _ string) error {
				// 2. 在命令自己的连接上执行复制，终端显示进度，退出时关闭连接。
				stderr, isFile := app.Stderr.(*os.File)
				params := &runtime.ExecutorCopyFileRequest{
					ConversationID: conn.ConversationID, SourceExecutor: source, SourcePath: sourcePath,
					TargetExecutor: target, TargetPath: targetPath, Cwd: cwd, Overwrite: overwrite,
					ReportProgress: isFile && isTerminal(stderr),
				}
				var stopProgress context.CancelFunc
				var progressDone chan struct{}
				if params.ReportProgress {
					var progressCtx context.Context
					progressCtx, stopProgress = context.WithCancel(ctx)
					progressDone = make(chan struct{})
					go func() {
						defer close(progressDone)
						for {
							select {
							case <-progressCtx.Done():
								return
							case event, ok := <-client.Events():
								if !ok {
									return
								}
								if progress, ok := event.(*runtimeclient.ExecutorCopyFileProgress); ok {
									fmt.Fprintf(app.Stderr, "\r%d / %d bytes", progress.Bytes, progress.Total)
								}
							}
						}
					}()
				}
				result, err := client.CopyExecutorFile(ctx, params)
				if stopProgress != nil {
					stopProgress()
					<-progressDone
					fmt.Fprint(app.Stderr, "\r\033[2K")
				}
				if err != nil {
					return err
				}
				overwriteStatus := ""
				if result.Overwritten {
					overwriteStatus = ", overwritten"
				}
				_, err = fmt.Fprintf(app.Stdout, "%s → %s:%s (%d bytes%s)\n", args[0], target, result.TargetPath, result.Bytes, overwriteStatus)
				return err
			})
		}),
	}
	flags := command.Flags()
	addRuntimeCommandFlags(flags)
	flags.BoolVar(&overwrite, "overwrite", false, "replace an existing target file")
	flags.StringVar(&cwd, "cwd", "", "working directory for relative paths on each executor")
	flags.String("conversation", "", "conversation ID")
	return command
}

func splitExecutorCopyPath(value string) (executorID, path string, err error) {
	executorID, path, found := strings.Cut(value, ":")
	if !found || executorID == "" || path == "" {
		return "", "", fmt.Errorf("%q must be executor:path; use openvaala executor ls to list executors", value)
	}
	return executorID, path, nil
}
