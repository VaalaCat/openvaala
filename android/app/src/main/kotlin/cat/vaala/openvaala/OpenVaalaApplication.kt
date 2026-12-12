package cat.vaala.openvaala

import android.app.Application
import cat.vaala.openvaala.client.newRuntimeHttpClient
import okhttp3.OkHttpClient

// OpenVaalaApplication 是进程级状态的拥有者；服务器库和共享 HTTP 客户端挂在这里，跨 Activity 重建保留。
class OpenVaalaApplication : Application() {
    val httpClient: OkHttpClient by lazy { newRuntimeHttpClient() }

    val tokenStore: ServerTokenStore by lazy { ServerTokenStore(this) }

    val library: ServerLibrary by lazy {
        ServerLibrary(
            prefs = getSharedPreferences(ServerLibrary.DEFAULT_PREFS_NAME, MODE_PRIVATE),
            tokens = tokenStore,
            http = httpClient,
        )
    }
}
