package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/VaalaCat/openvaala/internal/runtimeclient"
	"github.com/VaalaCat/openvaala/pkg/runtimeprotocol"
	"github.com/spf13/cobra"
)

// newSkillCommand 注册 Skill 的查询和管理命令。
func newSkillCommand() *cobra.Command {
	// 1. 为所有子命令注册 Runtime 连接参数。
	command := &cobra.Command{Use: "skill", Short: "List, search, read, enable and disable skills"}
	addRuntimeCommandFlags(command.PersistentFlags())
	command.AddCommand(
		newSkillListCommand(false), newSkillListCommand(true), newSkillGetCommand(),
		newSkillToggleCommand("enable", false), newSkillToggleCommand("disable", true),
	)
	return command
}

// newSkillListCommand 创建 Skill 列表或搜索命令。
func newSkillListCommand(search bool) *cobra.Command {
	// 1. 为搜索命令添加关键词参数。
	command := &cobra.Command{Use: "list", Args: cobra.NoArgs}
	if search {
		command.Use, command.Args = "search <query>", cobra.ExactArgs(1)
	}
	command.RunE = buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
		// 2. 列表包含禁用项，搜索只查询启用项。
		agent, _ := cmd.Flags().GetString("agent")
		var query string
		if search {
			query = args[0]
		}
		return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, _ runtimeConnection, _ string) error {
			infos, err := client.GetSkills(ctx, &runtimeclient.GetSkillsRequest{
				AgentName:       agent,
				Query:           query,
				IncludeDisabled: !search,
			})
			if err != nil {
				return err
			}
			// 3. 输出 Skill 名称和描述，标出禁用项。
			for _, info := range infos {
				name := info.Name
				if info.Disabled {
					name += " [disabled]"
				}
				fmt.Fprintln(app.Stdout, name, info.Description)
			}
			return nil
		})
	})
	return command
}

// newSkillToggleCommand 创建按名称启用或禁用 Skill 的命令。
func newSkillToggleCommand(action string, isDisabled bool) *cobra.Command {
	// 1. 接收 Skill 名称，向选中的 Runtime 发送全局设置请求。
	return &cobra.Command{
		Use:  action + " <name>",
		Args: cobra.ExactArgs(1),
		RunE: buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
			return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, _ runtimeConnection, _ string) error {
				_, err := client.SetSkillDisabled(ctx, args[0], isDisabled)
				return err
			})
		}),
	}
}

func newSkillGetCommand() *cobra.Command {
	return &cobra.Command{
		Use: "get <name> [file]", Args: cobra.RangeArgs(1, 2),
		RunE: buildCLIHandlerWithArguments(func(cmd *cobra.Command, app *AppArgs, args []string) error {
			agent, _ := cmd.Flags().GetString("agent")
			return runRuntimeCommand(cmd.Context(), app, func(ctx context.Context, client runtimeclient.Client, _ runtimeConnection, _ string) error {
				params := runtimeprotocol.GetSkillParams{Name: args[0], AgentName: agent}
				if len(args) == 2 {
					params.File = args[1]
				}
				result, err := client.GetSkill(ctx, &params)
				if err != nil {
					var responseErr *runtimeclient.ResponseError
					if errors.As(err, &responseErr) && responseErr.Message == fmt.Sprintf("skill %q is not available", params.Name) {
						return fmt.Errorf(`%w; run "openvaala skill list" to list available skills`, err)
					}
					return err
				}
				_, err = io.WriteString(app.Stdout, result.Content)
				return err
			})
		}),
	}
}
