package cat.vaala.openvaala

import android.net.ConnectivityManager
import android.net.Network
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.launch

// MainActivity 是唯一的界面入口；配置变化只重组不重建，前后台切换驱动服务器连接池启停。
class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val app = application as OpenVaalaApplication
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) {
                val connectivity = getSystemService(ConnectivityManager::class.java)
                val callback = object : ConnectivityManager.NetworkCallback() {
                    override fun onAvailable(network: Network) {
                        launch { app.library.wakeReconnectingServers() }
                    }
                }
                connectivity.registerDefaultNetworkCallback(callback)
                try {
                    app.library.run()
                } finally {
                    connectivity.unregisterNetworkCallback(callback)
                }
            }
        }
        setContent {
            OpenVaalaTheme(appearanceMode = app.library.appearanceMode) {
                AppShell(library = app.library)
            }
        }
    }
}
