package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"

	"github.com/VaalaCat/openvaala/pkg/defs"
	"github.com/VaalaCat/openvaala/pkg/executor"
	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
	"github.com/mark3labs/go-bash/command"
)

const codeModeArgumentsError = "工具参数必须是 JSON 对象"

// codeModeExecution 保存外层命令的工具路由和它要交给 Agent 的运行记录。
type codeModeExecution struct {
	toolExecutor executor.ToolExecutor
	outerCall    *defs.Item

	collectedMu        sync.Mutex
	collectionClosed   bool
	hookRuns           []*defs.HookRun
	agentsInstructions []*defs.AgentsInstruction
}

type codeModeToolMatch struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// newCodeModeExecution 为一条外层命令保存工具执行器和调用信息。
func newCodeModeExecution(toolExecutor executor.ToolExecutor, outerCall *defs.Item) *codeModeExecution {
	// 1. 绑定外层调用和脚本使用的本轮工具表。
	return &codeModeExecution{
		toolExecutor: toolExecutor,
		outerCall:    outerCall,
	}
}

// getCommands 提供当前外层命令的 tools 和 js-exec。
func (c *codeModeExecution) getCommands() []command.Command {
	// 1. 把两条命令绑定到同一份执行记录。
	return []command.Command{command.Define("tools", c.runTools), command.Define("js-exec", c.runJS)}
}

// getCollected 交出已收集的 hook 记录和目录规则，不再收集后续结果。
func (c *codeModeExecution) getCollected() ([]*defs.HookRun, []*defs.AgentsInstruction) {
	// 1. 结束前台采集并交出记录。
	c.collectedMu.Lock()
	defer c.collectedMu.Unlock()
	c.collectionClosed = true
	hookRuns, instructions := c.hookRuns, c.agentsInstructions
	c.hookRuns, c.agentsInstructions = nil, nil
	return hookRuns, instructions
}

// callTool 执行一次内部调用，记录 hook 和目录规则，返回脚本可用的正文。
func (c *codeModeExecution) callTool(ctx context.Context, name, arguments string) (json.RawMessage, error) {
	// 1. 校验 JSON 对象并沿用外层调用的轮次和模型请求。
	arguments = strings.TrimSpace(arguments)
	if !strings.HasPrefix(arguments, "{") || !json.Valid([]byte(arguments)) {
		return nil, errors.New(codeModeArgumentsError)
	}
	itemID := defs.NewItemID()
	finished := c.toolExecutor.CallCodeModeTool(ctx, &defs.Item{
		ID:          itemID,
		TurnID:      c.outerCall.TurnID,
		ModelCallID: c.outerCall.ModelCallID,
		Kind:        defs.ItemToolCall,
		ToolCall: &defs.ToolCall{
			CallID:    string(itemID),
			Name:      name,
			Arguments: arguments,
			Status:    defs.ToolCallReady,
		},
	})
	// 2. 收集前台调用的 hook 记录和目录规则。
	c.collectedMu.Lock()
	if !c.collectionClosed {
		c.hookRuns = append(c.hookRuns, finished.HookRuns...)
		c.agentsInstructions = append(c.agentsInstructions, finished.AgentsInstructions...)
	}
	c.collectedMu.Unlock()

	// 3. 返回工具错误或正文，解析以字符串封装的 JSON 对象和数组。
	if toolError := finished.Result.Error; toolError != nil {
		return nil, fmt.Errorf("[%s] %s", toolError.Code, toolError.Message)
	}
	content := finished.Result.Content
	var text string
	if len(content) == 0 {
		content = json.RawMessage("null")
	} else if content[0] == '"' && json.Unmarshal(content, &text) == nil &&
		(strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[")) && json.Valid([]byte(text)) {
		content = json.RawMessage(text)
	}
	return content, nil
}

// searchTools 返回名称、描述和参数定义的 JSON。
func (c *codeModeExecution) searchTools(query string, limit int) []byte {
	// 1. 将可用工具转成脚本使用的字段。
	definitions := c.toolExecutor.SearchCodeModeTools(query, limit)
	matches := make([]codeModeToolMatch, 0, len(definitions))
	for _, definition := range definitions {
		matches = append(matches, codeModeToolMatch{
			Name:        definition.Name,
			Description: definition.Description,
			InputSchema: definition.InputSchema,
		})
	}
	output, _ := json.Marshal(matches)
	return output
}

// runTools 在 Bash 中查找工具或执行一次工具调用。
func (c *codeModeExecution) runTools(ctx context.Context, args []string, shell *command.Context) command.Result {
	// 1. 处理用法和查找命令。
	if len(args) == 1 || args[1] == "--help" {
		fmt.Fprintln(shell.Stdout, "tools search 关键词；tools <工具名> '<JSON>'；参数用 - 时从 stdin 读取")
		return command.Result{}
	}
	name := args[1]
	if name == "search" {
		fmt.Fprintln(shell.Stdout, string(c.searchTools(strings.Join(args[2:], " "), 10)))
		return command.Result{}
	}
	// 2. 读取参数并调用工具，正文输出到 stdout，错误输出到 stderr。
	arguments := "{}"
	if len(args) > 2 {
		arguments = args[2]
		if arguments == "-" {
			input, err := io.ReadAll(shell.Stdin)
			if err != nil {
				fmt.Fprintln(shell.Stderr, err)
				return command.Result{ExitCode: 1}
			}
			arguments = string(input)
		}
	}
	content, err := c.callTool(ctx, name, arguments)
	if err != nil {
		fmt.Fprintln(shell.Stderr, err)
		return command.Result{ExitCode: 1}
	}
	text := string(content)
	if content[0] == '"' {
		_ = json.Unmarshal(content, &text)
	}
	fmt.Fprintln(shell.Stdout, text)
	return command.Result{}
}

// runJS 运行一个 JS 脚本，在同一个 goroutine 中驱动 VM 和工具 Promise。
func (c *codeModeExecution) runJS(ctx context.Context, args []string, shell *command.Context) command.Result {
	// 1. 读取脚本，创建 VM 和脚本工具调用的生命周期。
	var code string
	if len(args) > 1 {
		code = args[1]
	} else {
		input, err := io.ReadAll(shell.Stdin)
		if err != nil {
			fmt.Fprintln(shell.Stderr, err)
			return command.Result{ExitCode: 1}
		}
		code = string(input)
	}
	vm := goja.New()
	vm.SetParserOptions(parser.WithDisableSourceMaps)
	scriptCtx, cancel := context.WithCancel(ctx)
	interrupted := make(chan struct{})
	stopInterrupt := context.AfterFunc(scriptCtx, func() {
		vm.Interrupt(context.Cause(scriptCtx))
		close(interrupted)
	})
	var tasks sync.WaitGroup
	defer func() {
		if !stopInterrupt() {
			<-interrupted
		}
		cancel()
		tasks.Wait()
	}()

	// 2. 提供 console 和 tools。工具请求在 goroutine 里运行，完成回调只在 VM 所在线程处理。
	jsonObject := vm.Get("JSON").ToObject(vm)
	parseJSON, _ := goja.AssertFunction(jsonObject.Get("parse"))
	stringifyJSON, _ := goja.AssertFunction(jsonObject.Get("stringify"))
	errorConstructor := vm.Get("Error")
	formatError, err := vm.RunString(`(String => error => String(error != null && error.stack || error))(String)`)
	if err != nil {
		fmt.Fprintln(shell.Stderr, err)
		return command.Result{ExitCode: 1}
	}
	describeError, _ := goja.AssertFunction(formatError)
	console := vm.NewObject()
	_ = console.Set("log", func(call goja.FunctionCall) goja.Value {
		if err := printJSValues(shell.Stdout, stringifyJSON, call.Arguments); err != nil {
			panic(err)
		}
		return goja.Undefined()
	})
	_ = console.Set("error", func(call goja.FunctionCall) goja.Value {
		if err := printJSValues(shell.Stderr, stringifyJSON, call.Arguments); err != nil {
			panic(err)
		}
		return goja.Undefined()
	})
	_ = vm.Set("console", console)
	slots := make(chan struct{}, 10)
	completed := make(chan func() error)
	pending := 0
	_ = vm.Set("tools", vm.NewProxy(vm.NewObject(), &goja.ProxyTrapConfig{
		Get: func(_ *goja.Object, name string, _ goja.Value) goja.Value {
			return vm.ToValue(func(call goja.FunctionCall) goja.Value {
				if name == "search" {
					limit := 10
					if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) {
						limit = int(call.Argument(1).ToInteger())
					}
					value, err := parseJSON(goja.Undefined(), vm.ToValue(string(c.searchTools(call.Argument(0).String(), limit))))
					if err != nil {
						panic(err)
					}
					return value
				}
				arguments := "{}"
				if argument := call.Argument(0); !goja.IsUndefined(argument) {
					value, err := stringifyJSON(goja.Undefined(), argument)
					if err != nil {
						panic(err)
					}
					arguments = value.String()
				}
				promise, resolve, reject := vm.NewPromise()
				callError, err := vm.New(errorConstructor)
				if err != nil {
					panic(err)
				}
				pending++
				tasks.Go(func() {
					select {
					case slots <- struct{}{}:
					case <-scriptCtx.Done():
						return
					}
					defer func() { <-slots }()
					if scriptCtx.Err() != nil {
						return
					}
					content, err := c.callTool(scriptCtx, name, arguments)
					select {
					case completed <- func() error {
						if err != nil {
							_ = callError.DefineDataProperty("message", vm.ToValue(err.Error()), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
							return reject(callError)
						}
						value, err := parseJSON(goja.Undefined(), vm.ToValue(string(content)))
						if err != nil {
							return err
						}
						return resolve(value)
					}:
					case <-scriptCtx.Done():
					}
				})
				return vm.ToValue(promise)
			})
		},
	}))

	// 3. 驱动脚本直到它返回、报错、被取消或没有可等待的调用。
	value, err := vm.RunScript("js-exec", "(async function(){"+code+"\n})()")
	if err == nil && value.ExportType() != reflect.TypeFor[*goja.Promise]() {
		err = errors.New("脚本必须是一个 async 函数的正文")
	}
	if err == nil {
		promise := value.Export().(*goja.Promise)
		for err == nil && promise.State() == goja.PromiseStatePending {
			if pending == 0 {
				err = errors.New("脚本等待的 Promise 无法完成，没有正在执行的工具")
				break
			}
			select {
			case complete := <-completed:
				pending--
				err = complete()
			case <-scriptCtx.Done():
				err = context.Cause(scriptCtx)
			}
		}
		if err == nil && promise.State() == goja.PromiseStateRejected {
			var text goja.Value
			text, err = describeError(goja.Undefined(), promise.Result())
			if err == nil {
				err = errors.New(text.String())
			}
		}
		if err == nil && scriptCtx.Err() == nil {
			err = printJSValues(shell.Stdout, stringifyJSON, []goja.Value{promise.Result()})
		}
	}
	if cause := context.Cause(scriptCtx); cause != nil {
		err = cause
	}
	if err != nil {
		fmt.Fprintln(shell.Stderr, strings.TrimRight(err.Error(), "\n"))
		return command.Result{ExitCode: 1}
	}
	if pending > 0 {
		fmt.Fprintf(shell.Stderr, "有 %d 个工具调用没有等待完成，已取消，请加 await\n", pending)
	}
	return command.Result{}
}

// printJSValues 按原文或 JSON 写出有值的 JS 输出。
func printJSValues(output io.Writer, stringify goja.Callable, values []goja.Value) error {
	// 1. 字符串直接使用，其他值转成 JSON；跳过 undefined。
	var parts []string
	for _, value := range values {
		if !goja.IsString(value) {
			var err error
			value, err = stringify(goja.Undefined(), value)
			if err != nil {
				return err
			}
		}
		if !goja.IsUndefined(value) {
			parts = append(parts, value.String())
		}
	}
	if len(parts) > 0 {
		fmt.Fprintln(output, strings.Join(parts, " "))
	}
	return nil
}
