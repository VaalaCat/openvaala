package cat.vaala.openvaala.client

import cat.vaala.openvaala.protocol.EmptyResult
import cat.vaala.openvaala.protocol.InitializeResult
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.TerminalAttachResult
import cat.vaala.openvaala.protocol.TerminalExitedParams
import cat.vaala.openvaala.protocol.TerminalOpenParams
import cat.vaala.openvaala.protocol.TerminalOpenResult
import cat.vaala.openvaala.protocol.TerminalOutputParams
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.*
import org.junit.jupiter.api.Test

class TerminalSessionTest {
    @Test
    fun replaysRawFramesThenSendsOrderedNotifications() = runBlocking {
        for (attach in listOf(false, true)) withTimeout(8_000) {
            val h = ConnectionHarness()
            val display = RecordingTerminalDisplay()
            val session = TerminalSession(h.connection, display)
            display.onReplay = { session.sendInput(byteArrayOf(6)) }
            val connection = launch { h.connection.run() }
            val run = launch { if (attach) session.run(attaching = "pty") else session.run(open = openParams) }
            try {
                h.handshake()
                val request = h.transport.nextSent()
                if (attach) {
                    assertEquals("terminal/attach", request.method)
                    assertEquals("0", request.params?.get("cursor")?.jsonPrimitive?.content)
                    h.reply(request, TerminalAttachResult.serializer(), TerminalAttachResult("actual", "/actual", 24uL, 80uL))
                } else {
                    assertEquals("terminal/open", request.method)
                    h.reply(request, TerminalOpenResult.serializer(), TerminalOpenResult("pty", "actual", "/actual"))
                }
                val cursor = 9_007_199_254_740_999uL
                h.output(1uL, byteArrayOf(88), id = "other")
                val chunks = listOf(byteArrayOf(0xE4.toByte(), 0xB8.toByte()), byteArrayOf(0xAD.toByte(), 0xFF.toByte()))
                for ((index, chunk) in chunks.withIndex()) h.output(cursor + index.toUInt(), chunk, more = true)
                eventually { session.screen.value.nextCursor == cursor + 1uL }
                session.fit(32uL, 96uL)
                session.fit(0uL, 80uL)
                session.sendInput(byteArrayOf(23))
                assertNull(withTimeoutOrNull(100) { h.transport.nextSent() })
                h.output(cursor + 1uL, null)
                eventually { session.screen.value.phase == TerminalSession.Phase.Running }
                assertEquals(1, display.replays)
                assertEquals(listOf(24uL to 80uL), display.grids)
                assertArrayEquals(chunks[0] + chunks[1], display.bytes.toByteArray())
                assertEquals("actual", session.screen.value.executorID)
                assertEquals("/actual", session.screen.value.directory)
                session.sendInput(byteArrayOf(1))
                session.sendInput(byteArrayOf(2))
                session.fit(32uL, 96uL)
                session.hide()
                val frames = List(3) { h.transport.nextSent() }
                assertEquals(listOf("terminal/resize", "terminal/input", "terminal/input"), frames.map { it.method })
                assertTrue(frames.all { it.id == null })
                assertEquals("32", frames[0].params?.get("rows")?.jsonPrimitive?.content)
                assertEquals("96", frames[0].params?.get("cols")?.jsonPrimitive?.content)
                assertEquals(listOf("AQ==", "Ag=="), frames.drop(1).map { it.params?.get("data")?.jsonPrimitive?.content })
                val reset = async { session.reset() }
                val resetRequest = h.transport.nextSent()
                assertEquals("terminal/reset", resetRequest.method)
                assertEquals("pty", resetRequest.params?.get("terminal_id")?.jsonPrimitive?.content)
                h.reply(resetRequest, EmptyResult.serializer(), EmptyResult)
                reset.await()
                assertEquals(cursor + 1uL, session.screen.value.nextCursor)
                h.output(cursor + 2uL, byteArrayOf(7))
                h.transport.receive(ServerNotification.Serializer, ServerNotification.TerminalExited(TerminalExitedParams("pty", 7)))
                run.join()
                assertArrayEquals(chunks[0] + chunks[1] + byteArrayOf(7), display.bytes.toByteArray())
                assertEquals(7L, session.screen.value.exitCode)
                session.sendInput(byteArrayOf(8))
                session.run(attaching = "other")
                assertNull(withTimeoutOrNull(100) { h.transport.nextSent() })
            } finally {
                run.cancelAndJoin()
                connection.cancelAndJoin()
            }
        }
    }

    @Test
    fun reconnectUsesConsumedUnsignedCursorAndDropsOldFrames() = runBlocking {
        for (truncated in listOf(false, true)) withTimeout(8_000) {
            val h = ConnectionHarness()
            val display = RecordingTerminalDisplay()
            val session = TerminalSession(h.connection, display)
            val connection = launch { h.connection.run() }
            val run = launch { session.run(attaching = "pty") }
            try {
                h.handshake()
                h.reply(h.transport.nextSent(), TerminalAttachResult.serializer(), TerminalAttachResult("local", "/old", 24uL, 80uL))
                val cursor = 9_007_199_254_740_999uL
                h.output(cursor, byteArrayOf(1), more = true)
                eventually { session.screen.value.nextCursor == cursor }
                h.transport.drop()
                eventually { session.screen.value.phase == TerminalSession.Phase.Reconnecting }
                session.sendInput(byteArrayOf(3))
                session.fit(32uL, 96uL)
                session.hide()
                h.output(cursor + 100uL, byteArrayOf(5))
                h.clock.advance(nextSleep(handshake = false, h.clock))
                h.handshake()
                val attach = h.transport.nextSent()
                assertEquals("terminal/attach", attach.method)
                assertEquals(cursor.toString(), attach.params?.get("cursor")?.jsonPrimitive?.content)
                h.reply(attach, TerminalAttachResult.serializer(), TerminalAttachResult("local", "/actual", 28uL, 90uL))
                h.output(cursor + 4uL, byteArrayOf(2), truncated = truncated)
                eventually { session.screen.value.phase == TerminalSession.Phase.Running }
                assertArrayEquals(if (truncated) byteArrayOf(2) else byteArrayOf(1, 2), display.bytes.toByteArray())
                assertEquals(if (truncated) 1 else 0, display.clears)
                assertEquals(display.clears, session.screen.value.truncationCount)
                assertEquals(listOf(24uL to 80uL, 28uL to 90uL), display.grids)
                run.cancelAndJoin()
                assertNull(withTimeoutOrNull(100) { h.transport.nextSent() })
            } finally {
                run.cancelAndJoin()
                connection.cancelAndJoin()
            }
        }
    }

    @Test
    fun closeDuringOpenWaitsForIdAndConfirmationOrReportsUnconfirmed() = runBlocking {
        for (confirmed in listOf(false, true)) withTimeout(8_000) {
            val h = ConnectionHarness()
            val session = TerminalSession(h.connection, RecordingTerminalDisplay())
            val connection = launch { h.connection.run() }
            val run = launch { session.run(open = openParams) }
            try {
                h.handshake()
                val request = h.transport.nextSent()
                assertEquals("terminal/open", request.method)
                val close = async { runCatching { session.close() } }
                assertNull(withTimeoutOrNull(100) { h.transport.nextSent() })
                if (confirmed) {
                    h.reply(request, TerminalOpenResult.serializer(), TerminalOpenResult("pty", "local", "/tmp"))
                    val closeRequest = h.transport.nextSent()
                    assertEquals("terminal/close", closeRequest.method)
                    assertEquals("pty", closeRequest.params?.get("terminal_id")?.jsonPrimitive?.content)
                    assertFalse(close.isCompleted)
                    h.reply(closeRequest, EmptyResult.serializer(), EmptyResult)
                    close.await().getOrThrow()
                } else {
                    h.transport.drop()
                    assertInstanceOf(RuntimeConnectionException.Unconfirmed::class.java, close.await().exceptionOrNull())
                    run.join()
                    assertNotNull(session.screen.value.errorMessage)
                    h.clock.advance(nextSleep(handshake = false, h.clock))
                    h.handshake()
                    assertNull(withTimeoutOrNull(100) { h.transport.nextSent() })
                }
            } finally {
                run.cancelAndJoin()
                connection.cancelAndJoin()
            }
        }
    }

    private suspend fun ConnectionHarness.handshake() {
        val initialize = transport.nextSent()
        assertEquals("initialize", initialize.method)
        reply(initialize, InitializeResult.serializer(), identity)
    }

    private suspend fun ConnectionHarness.output(cursor: ULong, bytes: ByteArray?, more: Boolean = false,
        truncated: Boolean = false, id: String = "pty") {
        transport.receive(ServerNotification.Serializer,
            ServerNotification.TerminalOutput(TerminalOutputParams(id, bytes, cursor, truncated, more)))
    }

    private companion object {
        val openParams = TerminalOpenParams("local", "/tmp", 24uL, 80uL)
    }
}

internal class RecordingTerminalDisplay : TerminalDisplay {
    val bytes = java.io.ByteArrayOutputStream()
    val grids = mutableListOf<Pair<ULong, ULong>>()
    var clears = 0
    var replays = 0
    var onReplay: (() -> Unit)? = null
    override fun feed(bytes: ByteArray) { this.bytes.write(bytes) }
    override fun resize(rows: ULong, cols: ULong) { grids.add(rows to cols) }
    override fun clear() { bytes.reset(); clears++ }
    override suspend fun finishReplay() { replays++; onReplay?.invoke() }
}

private suspend fun eventually(predicate: () -> Boolean) = withTimeout(5_000) {
    while (!predicate()) delay(10)
}
