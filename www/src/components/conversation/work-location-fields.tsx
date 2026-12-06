import { useIsMobile } from "@/hooks/use-mobile"
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@/components/ui/tooltip"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { useId, useRef, useState, type ReactNode } from "react"
import { useQuery } from "@tanstack/react-query"
import {
  CheckIcon,
  ChevronDownIcon,
  FolderIcon,
  ServerIcon,
  XIcon,
} from "lucide-react"
import { useTranslation } from "react-i18next"
import { RequestError } from "@/components/base/request-error"
import { Skeleton } from "@/components/ui/skeleton"
import { useServerConnection } from "@/components/server-connection-provider"
import { Button } from "@/components/ui/button"
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxGroup,
  ComboboxInput,
  ComboboxItem,
  ComboboxLabel,
  ComboboxList,
  ComboboxSeparator,
  ComboboxTrigger,
} from "@/components/ui/combobox"
import {
  Drawer,
  DrawerClose,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
  DrawerTrigger,
} from "@/components/ui/drawer"
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field"
import { Input } from "@/components/ui/input"
import {
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from "@/components/ui/input-group"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { useIsDesktop } from "@/hooks/use-is-desktop"
import type { WorkLocation } from "@/hooks/use-work-location"
import type { ExecutorDetails } from "@/lib/api/protocol.gen"
import { recentConversationsOptions } from "@/lib/query/conversation"
import {
  getDirectorySearch,
  workspaceDirectoriesOptions,
} from "@/lib/query/executor"
import {
  getRpcErrorDetail,
  getRpcErrorMessage,
  shouldShowLoadError,
} from "@/lib/rpc-error"
import { cn } from "@/lib/utils"
import { getRecentDirectories, recentDirectoryLimit } from "@/lib/work-location"

// 目录下拉里最近用过的一项，值是绝对路径
interface RecentDirectoryChoice {
  kind: "recent"
  directory: string
}

// 目录下拉里当前层的一个子目录，值是目录名
interface SubdirectoryChoice {
  kind: "subdirectory"
  name: string
}

type DirectoryChoice = RecentDirectoryChoice | SubdirectoryChoice

// 新对话和对话设置共用 Executor 选择、可手填的目录和目录候选。
export function WorkLocationFields({
  executors,
  location,
  leadingField,
  inDrawer = false,
  summaryServerName,
}: {
  executors: ExecutorDetails[]
  location: WorkLocation
  leadingField?: ReactNode
  inDrawer?: boolean
  summaryServerName?: string
}) {
  const { t } = useTranslation()
  const directoryErrorID = useId()
  const directoryErrorDetail = getRpcErrorDetail(location.directoryError)
  const directoryErrorText = !location.directoryError
    ? undefined
    : directoryErrorDetail
      ? t("workLocation.directoryInvalid", { detail: directoryErrorDetail })
      : getRpcErrorMessage(location.directoryError, t)

  // 1. 手机抽屉纵向排列字段；原横排布局保持不变。
  const executorPicker = executors.length > 0 && (
    <ExecutorPicker
      executors={executors}
      location={location}
      inDrawer={inDrawer}
    />
  )
  const fields = (
    <FieldGroup
      className={cn(
        inDrawer
          ? "min-h-0 gap-4 overflow-y-auto p-3 pt-0"
          : "flex-row items-start gap-2",
        !inDrawer && !leadingField && "flex-wrap"
      )}
    >
      {leadingField}
      {inDrawer && executorPicker ? (
        <Field className="gap-1">
          <FieldLabel className="text-ui">
            {t("workLocation.executor")}
          </FieldLabel>
          {executorPicker}
        </Field>
      ) : (
        executorPicker
      )}
      {location.executor && (
        <DirectoryField
          key={location.executor.id}
          location={location}
          compact={!!leadingField || inDrawer}
          showLabel={inDrawer}
          errorText={directoryErrorText}
        />
      )}
    </FieldGroup>
  )
  if (!inDrawer) return fields

  // 2. 收起时显示工作位置与目录校验结果。
  const executorID = location.executorID
  const prefix =
    executorID && summaryServerName
      ? `${executorID}@${summaryServerName}`
      : executorID || summaryServerName
  const directory =
    location.directory.trim() || location.executor?.workspace_directory
  return (
    <Drawer>
      <DrawerTrigger
        render={
          <Button
            type="button"
            variant="outline"
            className="h-8 w-full justify-between rounded-none text-ui selection-value"
            aria-label={t("workLocation.title")}
            aria-invalid={!!directoryErrorText}
            aria-describedby={directoryErrorText ? directoryErrorID : undefined}
          />
        }
      >
        <FolderIcon
          data-icon="inline-start"
          className="color-muted"
          aria-hidden
        />
        <span className="flex min-w-0 flex-1 items-center text-left">
          {prefix && (
            <span className="shrink-0">
              {directory ? `${prefix}:` : prefix}
            </span>
          )}
          {directory && (
            <OverflowTooltip
              render={
                <span
                  dir="rtl"
                  className="min-w-0 truncate text-left color-subtle"
                />
              }
            >
              <bdi dir="ltr">{directory}</bdi>
            </OverflowTooltip>
          )}
          {!prefix && !directory && (
            <span className="truncate">{t("workLocation.title")}</span>
          )}
        </span>
        <ChevronDownIcon
          data-icon="inline-end"
          className="color-muted"
          aria-hidden
        />
      </DrawerTrigger>
      {directoryErrorText && (
        <FieldError
          id={directoryErrorID}
          className="mt-1 text-caption wrap-anywhere"
        >
          {directoryErrorText}
        </FieldError>
      )}
      <DrawerContent className="text-body">
        <DrawerHeader className="flex-row items-center justify-between gap-2 p-3">
          <DrawerTitle className="text-section">
            {t("workLocation.title")}
          </DrawerTitle>
          <DrawerClose
            render={
              <Button
                type="button"
                variant="ghost"
                size="icon"
                aria-label={t("workLocation.close")}
              />
            }
          >
            <XIcon />
          </DrawerClose>
        </DrawerHeader>
        {fields}
      </DrawerContent>
    </Drawer>
  )
}

// Executor 选项共用名称、说明和目录展示。
export function ExecutorOptionDetails({
  executor,
  directory = executor.workspace_directory,
}: {
  executor: ExecutorDetails
  directory?: string
}) {
  // 1. 名称和目录单行省略，说明最多显示两行。
  return (
    <span className="flex min-w-0 flex-1 flex-col gap-1 text-left text-table">
      <OverflowTooltip render={<span className="truncate" />}>
        {executor.id}
      </OverflowTooltip>
      {executor.description && (
        <span className="line-clamp-2 text-caption wrap-anywhere whitespace-normal color-muted">
          {executor.description}
        </span>
      )}
      {directory && (
        <OverflowTooltip
          render={<span className="truncate text-table color-muted" />}
        >
          {directory}
        </OverflowTooltip>
      )}
    </span>
  )
}

// 使用搜索 Combobox 或独立的 Executor 抽屉选择运行位置。
function ExecutorPicker({
  executors,
  location,
  inDrawer,
}: {
  executors: ExecutorDetails[]
  location: WorkLocation
  inDrawer: boolean
}) {
  // 1. 搜索和弹层开关留在选择器内，选择结果由工作位置持有。
  const { t } = useTranslation()
  const isMobile = useIsMobile()
  const isDesktop = useIsDesktop()
  const anchor = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const [search, setSearch] = useState("")
  // memory 只能当可用的 Executor，不能当默认 Executor
  const choices = executors.filter((executor) => executor.kind !== "memory")
  const filtered = choices.filter((executor) =>
    [executor.id, executor.description, executor.workspace_directory]
      .join(" ")
      .toLowerCase()
      .includes(search.trim().toLowerCase())
  )
  const triggerContent = (
    <>
      <ServerIcon className="color-muted" />
      <OverflowTooltip render={<span className="min-w-0 truncate" />}>
        {location.executorID}
      </OverflowTooltip>
    </>
  )

  // 2. Drawer 直接提供搜索和选项。
  if (!isDesktop && !inDrawer)
    return (
      <Drawer
        open={open}
        onOpenChange={(next) => {
          setOpen(next)
          if (!next) setSearch("")
        }}
      >
        <DrawerTrigger
          render={
            <Button
              type="button"
              variant="outline"
              className="max-w-48 min-w-0 text-ui selection-value"
              aria-label={t("workLocation.executor")}
            />
          }
        >
          {triggerContent}
        </DrawerTrigger>
        <DrawerContent className="text-body">
          <div className="flex shrink-0 items-center justify-between gap-2 p-3">
            <DrawerTitle className="text-section">
              {t("workLocation.executor")}
            </DrawerTitle>
            <Tooltip disabled={isMobile}>
              <TooltipTrigger
                render={
                  <DrawerClose
                    render={
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon"
                        aria-label={t("workLocation.closeExecutors")}
                      />
                    }
                  />
                }
              >
                <XIcon />
              </TooltipTrigger>
              <TooltipContent className="text-caption">
                {t("workLocation.closeExecutors")}
              </TooltipContent>
            </Tooltip>
          </div>
          <div className="flex min-h-0 flex-col gap-2 px-3 pb-3">
            <Input
              type="search"
              className="shrink-0 text-ui"
              aria-label={t("workLocation.searchExecutors")}
              placeholder={t("workLocation.searchExecutors")}
              value={search}
              onChange={(event) => setSearch(event.target.value)}
            />
            <div className="max-h-[50svh] min-h-0 overflow-y-auto p-1">
              {filtered.map((executor) => (
                <Button
                  key={executor.id}
                  type="button"
                  variant="ghost"
                  className="h-auto min-h-8 w-full min-w-0 justify-start px-2 py-2 text-table selection-value"
                  aria-pressed={executor.id === location.executorID}
                  onClick={() => {
                    location.chooseExecutor(executor.id)
                    setOpen(false)
                    setSearch("")
                  }}
                >
                  <ExecutorOptionDetails executor={executor} />
                  <CheckIcon
                    aria-hidden
                    className={cn(
                      executor.id !== location.executorID && "invisible"
                    )}
                  />
                </Button>
              ))}
              {filtered.length === 0 && (
                <p className="p-2 text-caption color-muted">
                  {t("common.selection.empty")}
                </p>
              )}
            </div>
          </div>
        </DrawerContent>
      </Drawer>
    )

  // 3. Combobox 弹层独立于短触发器宽度，按名称、说明和目录筛选。
  return (
    <Combobox<ExecutorDetails>
      items={choices}
      value={location.executor ?? null}
      itemToStringLabel={(executor) => executor.id}
      isItemEqualToValue={(executor, value) => executor.id === value.id}
      filter={(executor, query) =>
        [executor.id, executor.description, executor.workspace_directory]
          .join(" ")
          .toLowerCase()
          .includes(query.trim().toLowerCase())
      }
      onValueChange={(executor) => {
        if (executor) location.chooseExecutor(executor.id)
      }}
    >
      <ComboboxTrigger
        ref={anchor}
        aria-label={t("workLocation.executor")}
        render={
          <Button
            type="button"
            variant="outline"
            className={cn(
              "min-w-0 text-ui",
              inDrawer
                ? "w-full justify-start pr-2 [&>svg:last-child]:ml-auto"
                : "max-w-48"
            )}
          />
        }
      >
        {triggerContent}
      </ComboboxTrigger>
      <ComboboxContent anchor={anchor} className="w-96 min-w-0 text-body">
        <ComboboxInput
          render={<InputGroupInput className="text-ui" />}
          showTrigger={false}
          aria-label={t("workLocation.searchExecutors")}
          placeholder={t("workLocation.searchExecutors")}
          className="text-ui"
        />
        <ComboboxEmpty className="text-ui">
          {t("common.selection.empty")}
        </ComboboxEmpty>
        <ComboboxList className="p-1">
          {(executor: ExecutorDetails) => (
            <ComboboxItem
              key={executor.id}
              value={executor}
              className="text-table"
            >
              <ExecutorOptionDetails executor={executor} />
            </ComboboxItem>
          )}
        </ComboboxList>
      </ComboboxContent>
    </Combobox>
  )
}

// 目录可直接输入；候选仅在打开后读取，同层末段名称在前端过滤；上方「最近用过」列出这个 Executor 最近对话的目录。
function DirectoryField({
  location,
  compact,
  showLabel,
  errorText,
}: {
  location: WorkLocation
  compact: boolean
  showLabel: boolean
  errorText?: string
}) {
  // 1. 以已保存目录为起点查询一个层级，不保留第二份目录缓存。
  const { t } = useTranslation()
  const connection = useServerConnection()
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const { directory, keyword } = getDirectorySearch(location.directory)
  const directories = useQuery({
    ...workspaceDirectoriesOptions(connection, {
      executor_id: location.executorID!,
      directory,
      base_directory: location.baseDirectory,
    }),
    enabled: (query) =>
      open &&
      (query.state.status !== "error" ||
        !shouldShowLoadError(query.state.error)),
  })
  const subdirectoryChoices = (directories.data?.directories ?? [])
    .filter((name) => name.startsWith(keyword))
    .map((name): SubdirectoryChoice => ({ kind: "subdirectory", name }))
  // 2. 最近对话读不到时不显示「最近用过」；用户打过字后才按输入前缀过滤，预填值和点选的值显示全部。
  const recentConversations = useQuery(recentConversationsOptions(connection))
  const recentChoices = getRecentDirectories(
    (recentConversations.data?.conversations ?? []).map(
      (entry) => entry.conversation
    ),
    location.executorID!,
    recentDirectoryLimit
  )
    .filter(
      (recentDirectory) =>
        !location.isDirectoryTyped ||
        recentDirectory.startsWith(location.directory.trim())
    )
    .map((recentDirectory): RecentDirectoryChoice => ({
      kind: "recent",
      directory: recentDirectory,
    }))

  // 3. 点最近用过的目录直接填入并关闭，点子目录进入下一层；候选失败仍保留输入和局部重试。
  return (
    <Field
      className={cn("flex-1 gap-1", compact ? "min-w-0" : "min-w-48")}
      data-invalid={!!errorText}
    >
      <FieldLabel
        htmlFor={id}
        className={cn("text-ui", !showLabel && "sr-only")}
      >
        {t("workLocation.directory")}
      </FieldLabel>
      <Combobox<DirectoryChoice>
        items={[...recentChoices, ...subdirectoryChoices]}
        filter={null}
        value={null}
        inputValue={location.directory}
        open={open}
        onOpenChange={(next, details) => {
          if (details.reason === "item-press") {
            details.cancel()
            return
          }
          setOpen(next)
        }}
        onInputValueChange={(value, details) => {
          if (details.reason === "input-change") location.setDirectory(value)
          else details.cancel()
        }}
        onValueChange={(choice) => {
          if (!choice) return
          if (choice.kind === "recent") {
            location.chooseDirectory(choice.directory)
            setOpen(false)
            return
          }
          if (directories.data)
            location.setDirectory(
              directories.data.directory.replace(/\/$/, "") +
                "/" +
                choice.name +
                "/"
            )
        }}
      >
        <ComboboxInput
          render={<InputGroupInput className="text-table" />}
          id={id}
          ref={input}
          showTrigger={false}
          aria-label={t("workLocation.directory")}
          aria-invalid={!!errorText}
          placeholder={
            location.executor?.workspace_directory ||
            t("workLocation.directoryPlaceholder")
          }
          className="w-full"
          autoComplete="off"
          spellCheck={false}
        >
          <InputGroupAddon>
            <FolderIcon />
          </InputGroupAddon>
          <InputGroupAddon align="inline-end">
            <Tooltip>
              <TooltipTrigger
                render={
                  <InputGroupButton
                    render={<ComboboxTrigger />}
                    aria-label={t("workLocation.directorySuggestions")}
                    size="icon-xs"
                    className={cn(showLabel && "w-8!")}
                  />
                }
              />
              <TooltipContent className="text-caption">
                {t("workLocation.directorySuggestions")}
              </TooltipContent>
            </Tooltip>
          </InputGroupAddon>
          {location.isResolvingDirectory && (
            <InputGroupAddon align="inline-end">
              <LatticeLoader aria-label={t("common.loading")} />
            </InputGroupAddon>
          )}
        </ComboboxInput>
        <ComboboxContent
          className="w-[max(--spacing(80),var(--anchor-width))] min-w-0 text-body"
          aria-label={t("workLocation.directorySuggestions")}
        >
          {directories.isFetching && (
            <div className="flex items-center gap-2 p-2 text-caption color-muted">
              <LatticeLoader aria-hidden />
              {t("common.loading")}
            </div>
          )}
          {directories.isError && shouldShowLoadError(directories.error) && (
            <RequestError
              error={directories.error}
              onRetry={() => {
                input.current?.focus()
                void directories.refetch()
              }}
            />
          )}
          {!directories.data &&
            directories.isError &&
            !shouldShowLoadError(directories.error) && (
              <Skeleton className="h-28 w-full" />
            )}
          <ComboboxEmpty
            className={cn(
              "text-ui",
              (!directories.isSuccess || directories.isFetching) &&
                "group-data-empty/combobox-content:hidden"
            )}
          >
            {t("workLocation.noDirectories")}
          </ComboboxEmpty>
          {/* 列表最高到可用高度（弹层里没有搜索框，不用给它留位置）；候选加载完顶满可用高度后，下方放不下才会翻到上方 */}
          <ComboboxList className="max-h-[min(--spacing(63),var(--available-height))] p-1">
            {recentChoices.length > 0 && (
              <ComboboxGroup>
                <ComboboxLabel className="text-caption">
                  {t("workLocation.recentDirectories")}
                </ComboboxLabel>
                {recentChoices.map((choice) => (
                  <ComboboxItem
                    key={choice.directory}
                    value={choice}
                    className="text-table"
                  >
                    <OverflowTooltip
                      render={<span className="min-w-0 truncate" />}
                    >
                      {choice.directory}
                    </OverflowTooltip>
                  </ComboboxItem>
                ))}
              </ComboboxGroup>
            )}
            {recentChoices.length > 0 && subdirectoryChoices.length > 0 && (
              <ComboboxSeparator className="my-1" />
            )}
            <ComboboxGroup>
              {subdirectoryChoices.map((choice) => (
                <ComboboxItem
                  key={choice.name}
                  value={choice}
                  className="text-table"
                >
                  <OverflowTooltip
                    render={<span className="min-w-0 truncate" />}
                  >
                    {choice.name}/
                  </OverflowTooltip>
                </ComboboxItem>
              ))}
            </ComboboxGroup>
          </ComboboxList>
        </ComboboxContent>
      </Combobox>
      {errorText && (
        <FieldError className="text-caption wrap-anywhere">
          {errorText}
        </FieldError>
      )}
    </Field>
  )
}
