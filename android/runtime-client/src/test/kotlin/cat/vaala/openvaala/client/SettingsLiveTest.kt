package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.*
import java.net.InetAddress
import java.net.ServerSocket
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.attribute.PosixFilePermissions
import java.util.UUID
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import okhttp3.Request
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.jupiter.api.Assertions.*
import org.junit.jupiter.api.Test

class SettingsLiveTest {
    @Test
    fun settingsRoundTrip() = withSettingsServe { writer, reader ->
        // 1. 记录初始名单，创建、独立回读并带回留空的密钥。
        suspend fun providers() = reader.call(RuntimeMethods.providerList, EmptyParams)
        suspend fun agents() = reader.call(RuntimeMethods.agentList, EmptyParams).agents.orEmpty().map { it.name }.toSet()
        suspend fun executors() = reader.call(RuntimeMethods.executorConfigList, EmptyParams).executors.orEmpty()
        suspend fun installed() = reader.call(RuntimeMethods.executorList, ListExecutorsParams()).executors.orEmpty().map { it.id }.toSet()
        val initialProviderIds = providers().providers.orEmpty().map { it.id }.toSet()
        val initialAgents = agents()
        val initialExecutors = executors().map { it.id }.toSet()
        val initialInstalled = installed()
        val providerId = "settings-fixture"
        val ref = "$providerId/manual"
        val provider = ProviderConfig(providerId, "openai_chat", baseURL = modelURL, apiKey = fakeKey,
            models = mapOf("manual" to ProviderModelConfig(upstreamModel = "fixture-model")))
        fun expectNoPending(reply: SetDefinitionsResult) = assertEquals(0, reply.pendingConversationIDs.orEmpty().size)
        expectNoPending(writer.call(RuntimeMethods.providerSet, SetProviderParams(provider)))
        val original = providers().providers.orEmpty().single { it.id == providerId }
        assertTrue(original.apiKey == fakeKey, "第一次回读密钥匹配")
        assertEquals("fixture-model", original.models?.get("manual")?.upstreamModel)
        val replacement = ""
        val edited = original.copy(apiKey = replacement.ifEmpty { original.apiKey },
            models = mapOf("manual" to ProviderModelConfig(upstreamModel = "fixture-model", displayName = "Edited model")))
        expectNoPending(writer.call(RuntimeMethods.providerSet, SetProviderParams(edited)))
        val saved = providers().providers.orEmpty().single { it.id == providerId }
        assertTrue(saved.apiKey == fakeKey, "留空保存后回读密钥匹配")
        assertEquals("Edited model", saved.models?.get("manual")?.displayName)
        val models = writer.call(RuntimeMethods.providerFetchModels, ProviderParams(edited.copy(models = null)))
        assertTrue(models.models.orEmpty().containsKey("fixture-model"))
        assertEquals(1, upstream.requestCount)

        // 2. 保存默认模型、Agent 和 SSH 档案，并从另一条连接回读。
        expectNoPending(writer.call(RuntimeMethods.configSetDefaultModel, SetDefaultModelParams(ref)))
        val agent = AgentConfig("live-settings-agent", AgentType.Native, instructions = "Check the isolated settings fixture.",
            model = AgentModelConfig(providerId, "manual"))
        val ssh = SSHExecutorConfig("fixture@127.0.0.1:${unusedPort()}")
        val executor = ExecutorConfig("live-settings-ssh", ExecutorKind.Ssh, "Isolated settings SSH", workspace.toString(), ssh)
        expectNoPending(writer.call(RuntimeMethods.agentSet, SetAgentParams(agent)))
        expectNoPending(writer.call(RuntimeMethods.executorSet, SetExecutorParams(executor)))
        suspend fun assertReadback() {
            assertEquals(ref, providers().defaultModel)
            val configured = reader.call(RuntimeMethods.modelList, ListModelsParams()).models.orEmpty()
            assertTrue(configured.any { it?.ref == ModelRef(providerId, "manual") })
            val readAgent = reader.call(RuntimeMethods.agentGet, AgentNameParams(agent.name))
            assertEquals(agent.instructions, readAgent.instructions)
            assertEquals(agent.model, readAgent.model)
            assertTrue(agent.name in agents())
            val readExecutor = executors().single { it.id == executor.id }
            assertEquals(executor, readExecutor)
            assertTrue(executor.id in installed())
        }
        assertReadback()
        val failure = runCatching { writer.call(RuntimeMethods.executorTest, TestSSHExecutorParams(ssh, workspace.toString())) }
        assertTrue(failure.exceptionOrNull() is RuntimeConnectionException.Rpc, "未监听回环 SSH 返回普通 RPC 失败")
        assertEquals(initialExecutors + executor.id, executors().map { it.id }.toSet())
        expectNoPending(writer.call(RuntimeMethods.configReload, EmptyParams))
        assertReadback()

        // 3. 删除样本并核对初始名录和默认值。
        expectNoPending(writer.call(RuntimeMethods.agentDelete, AgentNameParams(agent.name)))
        expectNoPending(writer.call(RuntimeMethods.executorDelete, DeleteExecutorParams(executor.id)))
        expectNoPending(writer.call(RuntimeMethods.configSetDefaultModel, SetDefaultModelParams("local/default")))
        expectNoPending(writer.call(RuntimeMethods.providerDelete, ProviderIDParams(providerId)))
        assertEquals("local/default", providers().defaultModel)
        assertEquals(initialProviderIds, providers().providers.orEmpty().map { it.id }.toSet())
        assertEquals(initialAgents, agents())
        assertEquals(initialExecutors, executors().map { it.id }.toSet())
        assertEquals(initialInstalled, installed())
        println("写入/独立回读通过；密钥保留匹配；上游认证匹配；等待对话数均为 0；名单已恢复")
    }

    @Test
    fun extensionsReloadRoundTrip() = withSettingsServe { writer, reader ->
        // 1. 读取起服时的样本，改本机文件并重载。
        suspend fun verify(timeout: Long, description: String) {
            val hooks = reader.call(RuntimeMethods.hookList, EmptyParams).hooks.orEmpty()
            assertTrue(hooks.filterNotNull().any { it.sourcePath.endsWith("/release-check.yaml") && it.timeoutSeconds == timeout })
            val skills = reader.call(RuntimeMethods.skillList, ListSkillsParams(agentName = "default", executorSettings = ExecutorSettings()))
            assertTrue(skills.orEmpty().any { it.name == "release-check" && it.description == description })
        }
        verify(5, "Isolated release checklist")
        writeExtensions(9, "Updated isolated release checklist")
        val reload = writer.call(RuntimeMethods.configReload, EmptyParams)
        assertEquals(0, reload.pendingConversationIDs.orEmpty().size)
        verify(9, "Updated isolated release checklist")
        println("Hook 与 Skill 独立回读已更新；等待对话数为 0")
    }

    private fun withSettingsServe(test: suspend SettingsServe.(RuntimeConnection, RuntimeConnection) -> Unit) {
        // 1. 用指定的同提交二进制启动独立 serve 和两条连接。
        val executable = System.getenv("OPENVAALA_ANDROID_SERVE_BIN")?.let(Path::of)?.toAbsolutePath()
        require(executable != null && Files.isExecutable(executable)) { "缺少可执行的隔离 serve 二进制" }
        runBlocking {
            SettingsServe(executable).use { serve ->
                withTimeout(45_000) {
                    serve.start()
                    val writer = RuntimeConnection(serve.transport())
                    val reader = RuntimeConnection(serve.transport())
                    val writerJob = launch { writer.run() }
                    val readerJob = launch { reader.run() }
                    try {
                        withTimeout(8_000) {
                            while (listOf(writer, reader).any { it.status.value != ConnectionStatus.Connected }) delay(30)
                        }
                        assertTrue(!writer.serverId.value.isNullOrBlank() && writer.serverId.value == reader.serverId.value)
                        try { serve.test(writer, reader) }
                        catch (error: RuntimeConnectionException.Rpc) { fail<Unit>("${error.method} RPC code=${error.code} data=${error.dataCode in setOf("unauthorized", "invalid_params")}") }
                    } finally {
                        writerJob.cancel()
                        readerJob.cancel()
                        withContext(NonCancellable) { joinAll(writerJob, readerJob) }
                    }
                }
            }
        }
    }

    private class SettingsServe(private val executable: Path) : AutoCloseable {
        private val mode600 = PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rw-------"))
        private val mode700 = PosixFilePermissions.asFileAttribute(PosixFilePermissions.fromString("rwx------"))
        private val home = Files.createTempDirectory("openvaala-settings-live-", mode700)
        private val config = home.resolve(".config/openvaala")
        val workspace: Path = home.resolve("workspace")
        private val loopback = InetAddress.getByName("127.0.0.1")
        val upstream = MockWebServer()
        private val http = newRuntimeHttpClient()
        private val token = UUID.randomUUID().toString()
        val fakeKey = UUID.randomUUID().toString()
        val modelURL get() = "http://127.0.0.1:${upstream.port}/v1"
        private val port = unusedPort()
        private var process: Process? = null

        fun unusedPort() = ServerSocket(0, 1, loopback).use { it.localPort }

        suspend fun start() {
            // 1. 准备回环模型目录、配置、SSH 与工作目录。
            upstream.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    if (request.path != "/v1/models") return MockResponse().setResponseCode(404)
                    if (request.getHeader("Authorization") != "Bearer $fakeKey") return MockResponse().setResponseCode(401)
                    return MockResponse().setHeader("Content-Type", "application/json").setBody("""{"data":[{"id":"fixture-model"}]}""")
                }
            }
            upstream.start(loopback, 0)
            listOf(workspace, home.resolve(".ssh"), home.resolve(".local/share/openvaala")).forEach { Files.createDirectories(it, mode700) }
            val configPath = config.resolve("config.yaml")
            write(configPath, """
                models:
                  default_model: local/default
                server:
                  listen: "127.0.0.1:$port"
                  token: "$token"
                  workspace_directory: "$workspace"
            """.trimIndent())
            write(config.resolve("models/local.yaml"), """
                id: local
                protocol: openai_chat
                base_url: "$modelURL"
                models:
                  default:
                    context_window: 32000
            """.trimIndent())
            write(home.resolve(".cache/openvaala/models-dev.json"),
                """{"local":{"id":"local","name":"Local","models":{"default":{"id":"default","name":"Default"}}}}""")
            writeExtensions(5, "Isolated release checklist")

            // 2. 启动 serve，等待回环健康检查。
            process = ProcessBuilder(executable.toString(), "--config-file", configPath.toString(), "serve")
                .directory(workspace.toFile()).redirectErrorStream(true).redirectOutput(ProcessBuilder.Redirect.DISCARD)
                .apply {
                    environment().clear()
                    environment().putAll(mapOf("HOME" to home.toString(), "PATH" to "/usr/bin:/bin", "SHELL" to "/bin/bash", "LANG" to "C.UTF-8"))
                }.start()
            val health = Request.Builder().url("http://127.0.0.1:$port/api/v1/healthz").build()
            withTimeout(12_000) {
                while (true) {
                    check(process?.isAlive == true) { "隔离 serve 启动失败" }
                    val ready = withContext(Dispatchers.IO) {
                        try { http.newCall(health).execute().use { it.isSuccessful } } catch (_: java.io.IOException) { false }
                    }
                    if (ready) break
                    delay(30)
                }
            }
        }

        fun writeExtensions(timeout: Long, description: String) {
            write(config.resolve("hooks/release-check.yaml"), """
                hooks:
                  Stop:
                    - hooks:
                        - type: command
                          command: "true"
                          timeout: $timeout
            """.trimIndent())
            write(config.resolve("skills/release-check/SKILL.md"), """
                ---
                name: release-check
                description: $description
                ---
                Check the isolated release fixture.
            """.trimIndent())
        }

        private fun write(path: Path, body: String) {
            Files.createDirectories(path.parent, mode700)
            if (!Files.exists(path)) Files.createFile(path, mode600)
            Files.writeString(path, body)
        }

        fun transport() = DirectTransport("ws://127.0.0.1:$port", token, allowsLocalPlaintext = true, http = http)

        override fun close() {
            // 1. 停止 serve 和测试上游，删除隔离 HOME。
            try {
                process?.let {
                    it.destroy()
                    if (!it.waitFor(5, TimeUnit.SECONDS)) {
                        it.destroyForcibly()
                        check(it.waitFor(5, TimeUnit.SECONDS)) { "隔离 serve 未退出" }
                    }
                }
            } finally {
                try { upstream.close() } finally {
                    http.dispatcher.executorService.shutdownNow()
                    http.connectionPool.evictAll()
                    check(home.toFile().deleteRecursively()) { "未清理隔离 HOME" }
                }
            }
        }
    }
}
