package cat.vaala.openvaala.client

// ConnectionStatus 是一台 Runtime 连接对外公布的状态。
enum class ConnectionStatus { Disconnected, Connecting, Connected, Reconnecting, Unauthorized, UntrustedTarget, Incompatible }
