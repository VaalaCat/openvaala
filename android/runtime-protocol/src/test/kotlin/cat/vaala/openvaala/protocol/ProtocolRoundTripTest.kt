package cat.vaala.openvaala.protocol

import java.io.File
import kotlinx.serialization.KSerializer
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertInstanceOf
import org.junit.jupiter.api.Assertions.assertNotNull
import org.junit.jupiter.api.Assertions.assertNull
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

class ProtocolRoundTripTest {
    private data class WireCase<T>(val name: String, val serializer: KSerializer<T>)

    private val cases: List<WireCase<out Any>> = listOf(
        WireCase("attachmentUploadChunk", UploadAttachmentChunkParams.serializer()),
        WireCase("clientInput", ClientNotification.serializer()),
        WireCase("conversationSnapshot", SubscribeConversationResult.serializer()),
        WireCase("cursor", ListConversationsParams.serializer()),
        WireCase("daoHistory", ReadConversationResult.serializer()),
        WireCase("emptyParams", EmptyParams.serializer()),
        WireCase("fileList", ListFilesResult.serializer()),
        WireCase("initializeRequest", JSONRPCRequest.serializer()),
        WireCase("itemsSaved", ServerNotification.serializer()),
        WireCase("page", ListItemsResult.serializer()),
        WireCase("providerModelsEmpty", ProviderModelsResult.serializer()),
        WireCase("providerModelsNull", ProviderModelsResult.serializer()),
        WireCase("providerModelsOptions", ProviderModelsResult.serializer()),
        WireCase("snapshot", SubscribeSessionResult.serializer()),
        WireCase("terminalList", TerminalListResult.serializer()),
        WireCase("toolResultNull", ToolResult.serializer()),
        WireCase("unknownContent", Content.serializer()),
        WireCase("unknownItem", Item.serializer()),
        WireCase("unknownNotificationMissing", ServerNotification.serializer()),
        WireCase("unknownNotificationNull", ServerNotification.serializer()),
        WireCase("unknownNotificationObject", ServerNotification.serializer()),
        WireCase("unknownStringEnum", ItemEventParams.serializer()),
    )

    @Test
    fun goWireRoundTrips() {
        // 1. 读取 Go 维护的 wire.json，核对样本集合完整。
        val repoRoot = System.getProperty("openvaala.repoRoot")
            ?: error("openvaala.repoRoot system property is not set")
        val wireFile = File(repoRoot, "ios/Tests/RuntimeProtocolTests/Fixtures/wire.json")
        assertTrue(wireFile.isFile, "wire.json missing at ${wireFile.absolutePath}")
        val expected = RuntimeJson.parseToJsonElement(wireFile.readText()).jsonObject
        assertEquals(cases.map { it.name }.toSet(), expected.keys)

        // 2. 逐例解码后再编码，比较 JsonElement（与键顺序无关）。
        val decoded = mutableMapOf<String, Any>()
        for (item in cases) {
            val raw = expected.getValue(item.name)
            decoded[item.name] = roundTrip(item, raw)
        }

        // 3. 核对 64 位无符号序号、JsonElement 大整数原文、ItemKind 与 ModelCallResult。
        val page = assertInstanceOf(ListItemsResult::class.java, decoded.getValue("page"))
        val items = requireNotNull(page.items)
        assertEquals(9_007_199_254_740_993uL, items.first().ordinal)
        assertEquals(ULong.MAX_VALUE, page.nextCursor)

        val toolItem = assertInstanceOf(Item.ToolResult::class.java, items.last().item)
        assertEquals(1_795_000_000_123L, toolItem.metadata.updatedAt)
        val toolContent = requireNotNull(toolItem.payload?.content).jsonObject
        assertEquals("18446744073709551615", toolContent.getValue("large").jsonPrimitive.content)
        assertEquals("-9007199254740993", toolContent.getValue("negative").jsonPrimitive.content)

        assertEquals(ItemKind.TurnInterrupted, items[1].item?.kind)
        assertEquals(ModelCallResult.Reply, items[2].item?.metadata?.modelCallResult)

        // 4. 核对未知通知区分缺 params（null）和显式 params: null（JsonNull）。
        val missing = assertInstanceOf(
            ServerNotification.Unknown::class.java,
            decoded.getValue("unknownNotificationMissing"),
        )
        assertNull(missing.params)

        val explicitNull = assertInstanceOf(
            ServerNotification.Unknown::class.java,
            decoded.getValue("unknownNotificationNull"),
        )
        assertEquals(JsonNull, explicitNull.params)
    }

    private fun <T : Any> roundTrip(case: WireCase<T>, raw: kotlinx.serialization.json.JsonElement): T {
        val value = RuntimeJson.decodeFromJsonElement(case.serializer, raw)
        val encoded = RuntimeJson.encodeToJsonElement(case.serializer, value)
        assertEquals(raw, encoded, case.name)
        return value
    }
}
