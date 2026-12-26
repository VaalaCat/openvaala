package runtimeprotocol

import worldpeer "github.com/VaalaCat/openvaala/pkg/world/peer"

// WebSocketCompressionThreshold 与 World 通道使用相同的 16 KiB 门槛，小消息不进压缩流程。
const WebSocketCompressionThreshold = worldpeer.WebSocketCompressionThreshold
