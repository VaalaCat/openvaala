// ConnectionStatus 表示 Runtime 客户端的连接进度。
public enum ConnectionStatus: Equatable, Sendable {
    case disconnected
    case connecting
    case connected
    case reconnecting
    case unauthorized
    case untrustedTarget
    case incompatible
}
