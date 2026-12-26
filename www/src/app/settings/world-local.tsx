import { useDraftBaseline } from "@/hooks/use-draft-baseline"
import { sameDraftJSON, StaleSettingsDraftError } from "@/lib/draft-baseline"
import { startTransition, useEffect, useState, type ReactNode } from "react"
import { useQuery, useQueryClient, queryOptions } from "@tanstack/react-query"
import { useStore } from "@nanostores/react"
import { QRCodeCanvas } from "qrcode.react"
import { OverflowTooltip } from "@/components/base/overflow-tooltip"
import { CopyButton } from "@/components/base/copy-button"
import { useTranslation } from "react-i18next"
import { Navigate, useLocation, useNavigate } from "react-router"
import { ConfigurationChangeDialog } from "@/components/base/configuration-change-dialog"
import {
  SettingsAddButton,
  SettingsRemoveButton,
  SettingsTextButton,
  SettingsRow,
} from "@/components/settings/settings-row"
import { SettingsSection } from "@/components/settings/settings-section"
import { FormInput } from "@/components/base/form-input"
import {
  SettingsDraftActions,
  SettingsStaleDraftNotice,
} from "@/components/settings/settings-layout"
import { StatusDot } from "@/components/base/status-dot"
import { LatticeLoader } from "@/components/base/lattice-loader"
import { RequestError } from "@/components/base/request-error"
import { UnsavedChangesGuard } from "@/components/base/unsaved-changes-guard"
import { useServerConnection } from "@/components/server-connection-provider"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogFooter,
  DialogTitle,
} from "@/components/ui/dialog"
import type {
  AdvertisedTarget,
  WorldSettings,
  WorldNodeSettings,
  GetWorldResult,
} from "@/lib/api/protocol.gen"
import {
  getRemoteAccessPage,
  getWorldRouteHost,
} from "@/lib/api/world-transport"
import { saveServerToken, syncWorldServerTarget } from "@/lib/api/servers"
import { agentCatalogOptions } from "@/lib/query/agent-settings"
import { worldStatusOptions } from "@/lib/query/world"
import { getConversationListSearch, getSettingsEditorRoot } from "@/lib/paths"
import { shouldShowLoadError } from "@/lib/rpc-error"
import { notifySuccess } from "@/lib/notify"
import { cacheSavedSettings } from "@/lib/query/client"
import type { ServerConnection } from "@/lib/api/server-connection"

function worldSettingsOptions(connection: ServerConnection) {
  return queryOptions({
    queryKey: [connection.getServerID(), "worldSettings"],
    queryFn: () => connection.call("config/getWorld", {}),
    refetchOnWindowFocus: true,
  })
}

export function WorldLocalSettings({
  target,
  newTarget,
  restarting,
  localTabActive,
  setRestarting,
  renderPage,
}: {
  target?: string
  newTarget: boolean
  restarting: boolean
  localTabActive: boolean
  setRestarting: (value: boolean) => void
  renderPage: (editor: ReactNode, agentName?: string) => ReactNode
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const connected = useStore(connection.$state) === "connected"
  const query = useQuery({
    ...worldSettingsOptions(connection),
    enabled: connected,
  })
  const { refetch } = query
  useEffect(
    () =>
      connection.onConnected(() => {
        void refetch().then((result) => {
          if (restarting) {
            setRestarting(false)
            if (result.isSuccess) notifySuccess(t("worldSettings.restarted"))
          }
        })
      }),
    [connection, refetch, restarting, setRestarting, t]
  )
  if (restarting && !query.isError)
    return renderPage(
      <div
        role="status"
        className="flex min-h-60 items-center justify-center gap-2 p-4"
      >
        <LatticeLoader />
        {t("worldSettings.restarting")}
      </div>
    )
  if (query.isError && !query.data)
    return renderPage(
      <RequestError
        error={query.error}
        onRetry={() => {
          void refetch().then((r) => {
            if (r.isSuccess) setRestarting(false)
          })
        }}
      />
    )
  if (!query.data)
    return renderPage(<LatticeLoader aria-label={t("common.loading")} />)
  return (
    <WorldEditor
      target={target}
      newTarget={newTarget}
      localTabActive={localTabActive}
      saved={query.data}
      onRestart={() => setRestarting(true)}
      renderPage={renderPage}
      reloadError={
        query.isError && shouldShowLoadError(query.error) ? (
          <RequestError error={query.error} onRetry={() => void refetch()} />
        ) : undefined
      }
    />
  )
}

type LocalSection =
  | "node"
  | "relays"
  | "remoteAccess"
  | "relayMode"
  | "server"
  | "targets"
  | "direct"

// 按 config/setWorld 返回的校验原因定位表单；默认 Agent 必须同时出现在通告目标里。
function getWorldErrorSections(
  error: unknown,
  node: WorldNodeSettings
): LocalSection[] {
  if (!(error instanceof Error)) return []
  const reason = error.message
  if (reason.startsWith("invalid world.web_url")) return ["remoteAccess"]
  if (reason.startsWith("invalid world.relays URL")) return ["relays"]
  if (reason.startsWith("invalid world.node.direct_urls URL")) return ["direct"]
  if (/^(invalid )?world\.relay_mode/.test(reason)) return ["relayMode"]
  if (/^(world\.server\.domain|world server requires)/.test(reason))
    return ["server"]
  if (reason.startsWith("invalid exposed world target")) return ["targets"]
  if (reason === "world default target must be exposed")
    return ["node", "targets"]
  if (reason.startsWith("unknown agent ")) {
    return node.advertise_targets.some(
      (target) => reason === `unknown agent ${target.name} in world settings`
    )
      ? ["targets"]
      : ["node"]
  }
  if (reason.startsWith("world.node requires")) return ["node"]
  return []
}

const worldDraftRules = {
  readDraft: (saved: WorldSettings) => saved,
  isSameDraft: (a: WorldSettings, b: WorldSettings) => {
    const editable = (settings: WorldSettings) => ({
      ...settings,
      remote_access: {
        ...settings.remote_access,
        name: settings.remote_access.name || undefined,
      },
      node: {
        enabled: settings.node.enabled,
        default_target: settings.node.default_target,
        direct_urls: settings.node.direct_urls,
        advertise_targets: settings.node.advertise_targets.map((target) => ({
          ...target,
          description: target.description || undefined,
        })),
      },
      server: {
        enabled: settings.server.enabled,
        domain: settings.server.domain,
      },
    })
    return sameDraftJSON(editable(a), editable(b))
  },
}

function WorldEditor({
  target,
  newTarget,
  saved,
  localTabActive,
  onRestart,
  renderPage,
  reloadError,
}: {
  target?: string
  newTarget: boolean
  saved: GetWorldResult
  localTabActive: boolean
  onRestart: () => void
  reloadError?: ReactNode
  renderPage: (editor: ReactNode, agentName?: string) => ReactNode
}) {
  const { t } = useTranslation()
  const connection = useServerConnection()
  const queryClient = useQueryClient()
  const { state: connectionState, route: connectionRoute } = useStore(
    connection.$status
  )
  const connected = connectionState === "connected"
  const agents = useQuery(agentCatalogOptions(connection))
  const navigate = useNavigate()
  const { hash, pathname, search } = useLocation()
  const root = getSettingsEditorRoot(pathname)!
  const listSearch = getConversationListSearch(search)
  const worldPath = root + listSearch
  const editingTarget = !!target || newTarget
  const targetPath = (name: string) =>
    `${root}/target/${encodeURIComponent(name)}${listSearch}`
  const linkedSection = localTabActive
    ? hash === "#world-relays"
      ? "relays"
      : hash === "#world-node"
        ? "node"
        : undefined
    : undefined
  useEffect(() => {
    if (linkedSection)
      document
        .getElementById("world-" + linkedSection)
        ?.scrollIntoView({ block: "start" })
  }, [linkedSection])
  const names = agents.data?.agents.map((a) => a.name) ?? []
  const [saving, setSaving] = useState(false)
  const edit = useDraftBaseline({
    saved: saved.settings,
    pending: saving,
    rules: worldDraftRules,
  })
  const { baseline: base, draft, dirty, setDraft } = edit
  const node = draft.node
  const registered = !!base.node.server_url
  const { data: statusSnapshot } = useQuery({
    ...worldStatusOptions(connection),
    enabled: connected && localTabActive,
    refetchInterval:
      localTabActive &&
      (saved.running.remote_access_enabled ||
        saved.running.node_enabled ||
        saved.running.server_enabled)
        ? 3000
        : false,
  })
  const liveNode =
    saved.running.node_enabled && statusSnapshot?.enabled
      ? statusSnapshot
      : undefined
  const nodeAddress = liveNode?.node_addr || `${node.name}@${node.domain}`
  const nodeConnection = liveNode?.connected
    ? t("connection.state.connected")
    : t("worldSettings.disconnected")
  const identityDetails = [liveNode?.server_url || node.server_url]
  if (liveNode) {
    identityDetails.push(nodeConnection)
    if (liveNode.pending_outbox_count > 0)
      identityDetails.push(
        t("worldSettings.pendingMessages", {
          count: liveNode.pending_outbox_count,
        })
      )
  }
  const [inviteCode, setInviteCode] = useState("")
  const [relayURL, setRelayURL] = useState("")
  const relays = draft.relays ?? []
  const attachments = saved.running.node_enabled
    ? (statusSnapshot?.relay_attachments ?? [])
    : (statusSnapshot?.remote_access_relays ??
      statusSnapshot?.relay_attachments ??
      [])
  const home = saved.running.node_enabled ? node.server_url : ""
  const remoteURL = statusSnapshot?.remote_access_url
  const remote = draft.remote_access ?? { enabled: false }
  const [editPage, setEditPage] = useState(false)
  const [resetOpen, setResetOpen] = useState(false)
  const [resetError, setResetError] = useState<unknown>()
  const selectedPage =
    !dirty && remoteURL
      ? {
          origin: new URL(remoteURL).origin,
          local: statusSnapshot?.remote_access_local_only,
        }
      : getRemoteAccessPage(
          draft.web_url,
          relays,
          node.direct_urls ?? [],
          remoteURL
        )
  const route = statusSnapshot?.remote_access_relays
    ?.find((r) => r.connected)
    ?.url.replace(/^ws/, "http")
  async function resetToken() {
    setSaving(true)
    try {
      const result = await connection.call("server/resetToken", {})
      saveServerToken(connection.entry.url, result.token)
      setResetOpen(false)
    } catch (err) {
      setResetError(err)
    } finally {
      setSaving(false)
    }
  }
  function relayKey(raw: string) {
    try {
      return new URL(raw.replace(/^http/i, "ws")).href.replace(/\/+$/, "")
    } catch {
      return raw
    }
  }
  const connectedRelays = new Set(
    attachments
      .filter((item) => item.connected)
      .map((item) => relayKey(item.url))
  )
  const currentRelay =
    connectionRoute?.kind === "relay"
      ? relayKey(connectionRoute.entry)
      : undefined
  const currentInstance =
    connectionRoute?.kind === "relay" &&
    relayKey(connectionRoute.instance) !== currentRelay
      ? getWorldRouteHost(connectionRoute.instance)
      : undefined
  const relayRows = [
    ...(home ? [{ url: home, implicit: true }] : []),
    ...relays.map((url) => ({ url, implicit: false })),
  ].map((row) => ({
    ...row,
    connected: connectedRelays.has(relayKey(row.url)),
  }))
  const relayMode =
    draft.relay_mode || (draft.server.enabled ? "domain" : "off")
  const modeLabels: Record<string, string> = {
    off: t("worldSettings.mode_off"),
    domain: t("worldSettings.mode_domain"),
    public: t("worldSettings.mode_public"),
  }
  const [directURL, setDirectURL] = useState("")
  const [changing, setChanging] = useState(false)
  const [confirm, setConfirm] = useState<"save" | "join" | null>(null)
  const [error, setError] = useState<unknown>()
  const joinStale =
    confirm === "join" && error instanceof StaleSettingsDraftError
  const archive =
    base.server.is_database_created &&
    base.server.domain !== draft.server.domain
  const patch = (v: Partial<WorldNodeSettings>) =>
    setDraft({ ...draft, node: { ...node, ...v } })
  function status(enabled: boolean, running: boolean, unjoined = false) {
    const label =
      enabled !== running
        ? t("worldSettings.pending")
        : unjoined
          ? t("worldSettings.unjoined")
          : running
            ? t("worldSettings.running")
            : t("worldSettings.stopped")
    return (
      <span className="inline-flex items-center gap-2 text-table color-muted">
        <StatusDot
          label={label}
          tone={
            enabled !== running ? "warning" : running ? "success" : "neutral"
          }
        />
        {label}
      </span>
    )
  }
  async function save() {
    if (!connected || saving || edit.stale) return
    setSaving(true)
    setError(undefined)
    try {
      const latest = (
        await queryClient.fetchQuery(worldSettingsOptions(connection))
      ).settings
      edit.checkLatest(latest)
      const settings = {
        ...draft,
        node: {
          ...draft.node,
          name: latest.node.name,
          domain: latest.node.domain,
          server_url: latest.node.server_url,
        },
        server: {
          ...draft.server,
          is_database_created: latest.server.is_database_created,
        },
      }
      const result = await connection.call("config/setWorld", {
        settings,
        join: confirm === "join" ? { invite_code: inviteCode } : undefined,
      })
      // 重连后由现有查询重读实际生效的配置和入域身份。
      await cacheSavedSettings<GetWorldResult>(
        queryClient,
        worldSettingsOptions(connection).queryKey,
        (previous) => ({ ...(previous ?? saved), settings }),
        false
      )
      syncWorldServerTarget(connection, result.remote_access_url)
      onRestart()
    } catch (e) {
      setSaving(false)
      if (e instanceof StaleSettingsDraftError) {
        if (confirm === "join") setError(e)
        return
      }
      const sections = getWorldErrorSections(e, node)
      if (!sections.length && confirm === "join") {
        sections.push("node")
        if (registered) setChanging(true)
      }
      if (sections.length)
        document
          .getElementById("world-" + sections[0])
          ?.scrollIntoView({ block: "start" })
      setError(e)
    }
  }
  const joinFields = (
    <FormInput
      id="world-join-invite"
      required
      label={t("worldSettings.invite")}
      type="password"
      value={inviteCode}
      onChange={(e) => setInviteCode(e.target.value)}
    />
  )
  const joinButton = (
    <Button
      className="self-end text-ui"
      disabled={!connected || saving || !inviteCode.trim()}
      onClick={() => {
        setChanging(false)
        setConfirm("join")
      }}
    >
      {t("worldSettings.join")}
    </Button>
  )
  const revokedLabel = liveNode?.revoked
    ? t("worldSettings.revoked", { domain: node.domain })
    : undefined
  const agentChoices = names.map((value) => ({ value, label: value }))
  const visibilityChoices = [
    { value: "domain", label: t("worldSettings.mode_domain") },
    { value: "public", label: t("worldSettings.mode_public") },
  ]
  const advertisedTargets = node.advertise_targets
  const targetMatches = advertisedTargets.filter((item) => item.name === target)
  const targetDraft = targetMatches.length === 1 ? targetMatches[0] : undefined
  const advertisedNames = new Set(advertisedTargets.map((item) => item.name))
  const targetChoices = agentChoices.filter(
    ({ value }) => value === target || !advertisedNames.has(value)
  )
  if (
    targetDraft &&
    !targetChoices.some(({ value }) => value === targetDraft.name)
  )
    targetChoices.unshift({ value: targetDraft.name, label: targetDraft.name })
  if (editingTarget && (!registered || (!newTarget && !targetDraft)))
    return <Navigate to={worldPath} replace />

  function updateTarget(fields: Partial<AdvertisedTarget>) {
    if (saving) return
    const name = fields.name
    if (name && name !== target && advertisedNames.has(name)) return
    if (newTarget && !name) return
    const nextTargets: AdvertisedTarget[] =
      newTarget && name
        ? [...advertisedTargets, { name, visibility: "domain" }]
        : advertisedTargets.map((item) =>
            item === targetDraft ? { ...item, ...fields } : item
          )
    const update = () =>
      patch({
        ...(name && node.default_target === target
          ? { default_target: name }
          : {}),
        advertise_targets: nextTargets,
      })
    if (name && name !== target) {
      // 草稿的目标名和路由一起切换，旧路径不会先被判定为不存在。
      startTransition(() => {
        update()
        void navigate(targetPath(name), { replace: true })
      })
    } else update()
  }
  const targetEditor = (
    <>
      <SettingsSection id="world-targets">
        <SettingsRow
          title={t("settings.sections.agents")}
          select={{
            value: targetDraft?.name ?? null,
            placeholder: t("worldSettings.selectAgent"),
            choices: targetChoices,
            onValueChange: (name) => {
              if (name) updateTarget({ name })
            },
          }}
        />
        <SettingsRow
          title={t("worldSettings.visibility")}
          disabled={newTarget}
          select={{
            value: targetDraft?.visibility ?? "domain",
            choices: visibilityChoices,
            onValueChange: (visibility) => {
              if (visibility) updateTarget({ visibility })
            },
          }}
        />
        <SettingsRow
          title={t("worldSettings.description")}
          disabled={newTarget}
          input={{
            value: targetDraft?.description ?? "",
            onChange: (e) => updateTarget({ description: e.target.value }),
          }}
        />
      </SettingsSection>
      {targetDraft && (
        <SettingsSection>
          <SettingsRow
            title={t("worldSettings.remove")}
            action={{
              danger: true,
              onClick: () => {
                patch({
                  advertise_targets: advertisedTargets.filter(
                    (item) => item !== targetDraft
                  ),
                })
                void navigate(worldPath, { replace: true })
              },
            }}
          />
        </SettingsSection>
      )}
    </>
  )
  const worldSections = (
    <>
      <SettingsSection
        id="world-node"
        title={t("worldSettings.node")}
        footer={
          !registered
            ? t("worldSettings.joinInfo")
            : liveNode?.revoked
              ? t("worldSettings.revokedHelp")
              : undefined
        }
      >
        {registered ? (
          <>
            <SettingsRow
              title={t("worldSettings.enableNode")}
              trailing={
                revokedLabel ? (
                  <span className="color-warning">{revokedLabel}</span>
                ) : (
                  status(base.node.enabled, saved.running.node_enabled)
                )
              }
              check={{
                checked: node.enabled,
                onCheckedChange: (enabled) => patch({ enabled }),
              }}
            />
            <SettingsRow
              title={t("worldSettings.defaultAgent")}
              select={{
                value: node.default_target,
                choices: [
                  { value: "", label: t("worldSettings.auto") },
                  ...agentChoices,
                ],
                onValueChange: (default_target) => {
                  if (default_target !== null) patch({ default_target })
                },
              }}
            />
            <SettingsRow
              title={nodeAddress}
              description={identityDetails.filter(Boolean).join(" ")}
              trailing={
                <SettingsTextButton
                  onClick={() => {
                    setError(undefined)
                    setChanging(true)
                  }}
                >
                  {t(
                    liveNode?.revoked
                      ? "worldSettings.rejoin"
                      : "worldSettings.change"
                  )}
                </SettingsTextButton>
              }
            />
          </>
        ) : (
          <>
            <SettingsRow
              title={t("worldSettings.invite")}
              input={{
                type: "password",
                value: inviteCode,
                onChange: (e) => setInviteCode(e.target.value),
              }}
            />
            <SettingsRow
              title={t("worldSettings.join")}
              disabled={!connected || saving || !inviteCode.trim()}
              action={{ onClick: () => setConfirm("join") }}
            />
          </>
        )}
      </SettingsSection>
      <SettingsSection
        id="world-remoteAccess"
        title={t("worldSettings.remoteAccess")}
        footer={
          remoteURL && remote.enabled ? t("worldSettings.trustHint") : undefined
        }
      >
        <SettingsRow
          title={t("worldSettings.enableRemoteAccess")}
          trailing={status(
            base.remote_access?.enabled ?? false,
            saved.running.remote_access_enabled ?? false
          )}
          description={route}
          check={{
            checked: remote.enabled,
            onCheckedChange: (enabled) =>
              setDraft({
                ...draft,
                remote_access: { ...remote, enabled },
                relays:
                  enabled && !relays.length ? ["https://open.vaa.la"] : relays,
              }),
          }}
        />
        {remote.enabled && (
          <>
            <SettingsRow
              title={t("worldSettings.machineName")}
              input={{
                value: remote.name ?? "",
                placeholder: t("worldSettings.hostname"),
                onChange: (e) =>
                  setDraft({
                    ...draft,
                    remote_access: { ...remote, name: e.target.value },
                  }),
              }}
            />
            <SettingsRow
              title={t("worldSettings.webURL")}
              description={
                selectedPage?.local ? t("worldSettings.localOnly") : undefined
              }
              trailing={
                <>
                  <OverflowTooltip
                    render={<span className="min-w-0 truncate" />}
                  >
                    {selectedPage?.origin || t("worldSettings.auto")}
                  </OverflowTooltip>
                  <SettingsTextButton onClick={() => setEditPage(!editPage)}>
                    {t("worldSettings.editPage")}
                  </SettingsTextButton>
                </>
              }
            />
            {editPage && (
              <SettingsRow
                title={t("worldSettings.webURL")}
                input={{
                  value: draft.web_url ?? "",
                  onChange: (e) =>
                    setDraft({ ...draft, web_url: e.target.value }),
                }}
              />
            )}
            {remoteURL && (
              <>
                <SettingsRow
                  title={t("worldSettings.remoteLink")}
                  trailing={
                    <>
                      <code className="min-w-0 truncate text-code">
                        {remoteURL}
                      </code>
                      <CopyButton value={remoteURL} />
                    </>
                  }
                />
                {new TextEncoder().encode(remoteURL).length <= 2953 && (
                  <SettingsRow
                    title={t("worldSettings.qrCode")}
                    body={
                      <QRCodeCanvas
                        value={remoteURL}
                        size={160}
                        marginSize={4}
                      />
                    }
                  />
                )}
                <SettingsRow
                  title={t("worldSettings.resetToken")}
                  action={{
                    danger: true,
                    onClick: () => {
                      setResetError(undefined)
                      setResetOpen(true)
                    },
                  }}
                />
              </>
            )}
          </>
        )}
      </SettingsSection>
      <SettingsSection id="world-relays" title={t("worldSettings.relays")}>
        {relayRows.map(({ url, implicit, connected }, index) => {
          const label = connected
            ? t("connection.state.connected")
            : t("worldSettings.disconnected")
          return (
            <SettingsRow
              key={index}
              title={url}
              trailing={
                <>
                  <StatusDot
                    label={label}
                    tone={connected ? "success" : "neutral"}
                  />
                  <span>{label}</span>
                  {currentRelay === relayKey(url) && (
                    <Badge variant="outline" title={currentInstance}>
                      {t("worldSettings.currentConnection")}
                    </Badge>
                  )}
                  {implicit ? (
                    t("worldSettings.homeRelay")
                  ) : (
                    <SettingsRemoveButton
                      label={t("worldSettings.remove")}
                      onClick={() =>
                        setDraft({
                          ...draft,
                          relays: relays.filter(
                            (_, i) => i !== index - (home ? 1 : 0)
                          ),
                        })
                      }
                    />
                  )}
                </>
              }
            />
          )
        })}
        <SettingsRow
          title={t("worldSettings.relayURL")}
          input={{
            value: relayURL,
            placeholder: "https://open.vaa.la",
            onChange: (e) => setRelayURL(e.target.value),
          }}
          trailing={
            <SettingsAddButton
              onClick={() => {
                setDraft({ ...draft, relays: [...relays, relayURL.trim()] })
                setRelayURL("")
              }}
              disabled={
                !relayURL.trim() ||
                [home, ...relays].some(
                  (url) => url && relayKey(url) === relayKey(relayURL.trim())
                )
              }
            />
          }
        />
      </SettingsSection>
      <SettingsSection id="world-relayMode">
        <SettingsRow
          title={t("worldSettings.relayMode")}
          select={{
            value: relayMode,
            choices: Object.entries(modeLabels).map(([value, label]) => ({
              value,
              label,
              disabled: value === "domain" && !draft.server.enabled,
            })),
            onValueChange: (relay_mode) => {
              if (relay_mode) setDraft({ ...draft, relay_mode })
            },
          }}
        />
      </SettingsSection>
      <SettingsSection
        id="world-server"
        title={t("worldSettings.server")}
        footer={
          <>
            {t("worldSettings.domainHelp")}
            {base.server.is_database_created && (
              <p>{t("worldSettings.domainHint")}</p>
            )}
          </>
        }
      >
        <SettingsRow
          title={t("worldSettings.enableServer")}
          trailing={status(base.server.enabled, saved.running.server_enabled)}
          check={{
            checked: draft.server.enabled,
            onCheckedChange: (enabled) =>
              setDraft({
                ...draft,
                relay_mode:
                  !enabled && draft.relay_mode === "domain"
                    ? "off"
                    : draft.relay_mode,
                server: { ...draft.server, enabled },
              }),
          }}
        />
        <SettingsRow
          title={t("worldSettings.domain")}
          input={{
            placeholder: "home",
            value: draft.server.domain,
            onChange: (e) =>
              setDraft({
                ...draft,
                server: { ...draft.server, domain: e.target.value },
              }),
          }}
        />
      </SettingsSection>
      {registered && (
        <>
          <SettingsSection
            id="world-targets"
            title={t("worldSettings.targets")}
            footer={
              !node.advertise_targets.length
                ? t("worldSettings.targetsEmpty")
                : undefined
            }
          >
            {node.advertise_targets.map((item, index) => (
              <SettingsRow
                key={index}
                title={item.name}
                description={item.description}
                trailing={
                  visibilityChoices.find(
                    ({ value }) => value === item.visibility
                  )?.label ?? item.visibility
                }
                {...(advertisedTargets.filter(({ name }) => name === item.name)
                  .length === 1
                  ? { open: { to: targetPath(item.name) } }
                  : {
                      trailing: (
                        <SettingsRemoveButton
                          label={t("worldSettings.removeDuplicate")}
                          onClick={() =>
                            patch({
                              advertise_targets: advertisedTargets.filter(
                                (_, i) => i !== index
                              ),
                            })
                          }
                        />
                      ),
                    })}
              />
            ))}
            <SettingsRow
              title={t("worldSettings.addTarget")}
              open={{ to: `${root}/add-target${listSearch}` }}
            />
          </SettingsSection>
          <SettingsSection
            id="world-direct"
            title={t("worldSettings.direct")}
            footer={t("worldSettings.directHint")}
          >
            {node.direct_urls.map((url, index) => (
              <SettingsRow
                key={index}
                title={url}
                trailing={
                  <SettingsRemoveButton
                    label={t("worldSettings.remove")}
                    onClick={() =>
                      patch({
                        direct_urls: node.direct_urls.filter(
                          (_, i) => i !== index
                        ),
                      })
                    }
                  />
                }
              />
            ))}
            <SettingsRow
              title={t("worldSettings.direct")}
              input={{
                value: directURL,
                onChange: (e) => setDirectURL(e.target.value),
              }}
              trailing={
                <SettingsAddButton
                  onClick={() => {
                    patch({
                      direct_urls: [...node.direct_urls, directURL.trim()],
                    })
                    setDirectURL("")
                  }}
                  disabled={!directURL.trim()}
                />
              }
            />
          </SettingsSection>
        </>
      )}
    </>
  )
  return renderPage(
    <div className="settings-groups">
      <UnsavedChangesGuard
        dirty={dirty}
        isLeaving={(next) => getSettingsEditorRoot(next.pathname) !== root}
      />
      {reloadError}
      <SettingsStaleDraftNotice stale={edit.stale} />
      {localTabActive && (
        <SettingsDraftActions
          dirty={dirty}
          saving={saving}
          saveDisabled={!connected || newTarget || edit.stale}
          onRevert={() => {
            edit.revert()
            setError(undefined)
          }}
          saveLabel={t("worldSettings.save")}
          onSave={() => setConfirm("save")}
        />
      )}
      <fieldset className="contents" disabled={saving}>
        {editingTarget ? targetEditor : worldSections}
      </fieldset>
      <Dialog open={changing} onOpenChange={setChanging}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle className="text-section">
              {t(
                liveNode?.revoked
                  ? "worldSettings.rejoin"
                  : "worldSettings.change"
              )}
            </DialogTitle>
          </DialogHeader>
          {error != null && <RequestError error={error} />}
          {joinFields}
          <DialogFooter className="flex-row justify-end">
            {joinButton}
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <ConfigurationChangeDialog
        open={resetOpen}
        onOpenChange={setResetOpen}
        title={t("worldSettings.resetToken")}
        description={t("worldSettings.resetWarning")}
        confirmLabel={t("worldSettings.resetToken")}
        pending={saving}
        destructive
        onConfirm={() => void resetToken()}
        preview={resetError ? <RequestError error={resetError} /> : undefined}
      />
      <ConfigurationChangeDialog
        open={confirm !== null}
        title={t("worldSettings.confirm")}
        description={t("worldSettings.warning")}
        preview={
          <>
            {archive &&
              t("worldSettings.archive", { domain: draft.server.domain })}
            {joinStale ? (
              <p role="status" className="text-caption color-warning">
                {t(
                  edit.stale
                    ? "worldSettings.joinConfigChangedWithEdits"
                    : "worldSettings.joinConfigChanged"
                )}
              </p>
            ) : (
              error != null && <RequestError error={error} />
            )}
            <SettingsStaleDraftNotice stale={edit.stale && !joinStale} />
          </>
        }
        confirmLabel={t("worldSettings.save")}
        pending={saving}
        confirmDisabled={!connected || edit.stale}
        onOpenChange={(open) => {
          if (!open) {
            setConfirm(null)
            setError(undefined)
          }
        }}
        onConfirm={() => void save()}
      />
    </div>,
    targetDraft?.name
  )
}
