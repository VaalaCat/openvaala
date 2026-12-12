package cat.vaala.openvaala

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ServerTokenStoreTest {
    private lateinit var context: Context
    private lateinit var prefsName: String

    @Before
    fun setUp() {
        context = ApplicationProvider.getApplicationContext()
        prefsName = "test_server_tokens_${System.nanoTime()}"
    }

    @Test
    fun roundTripsAndRemoves() {
        val prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE)
        val store = ServerTokenStore(prefs = prefs, keyAlias = "openvaala.test-token-${System.nanoTime()}")
        val profileId = "wss://serve.example.com/api/v1/openvaala"
        val secret = "super-secret-token-42"

        // 1. 写入后可读出原文，但 SharedPreferences 中绝不含明文。
        store.set(profileId, secret)
        assertEquals(secret, store.get(profileId))
        val rawStored = prefs.getString(profileId, null)
        assertFalse(rawStored.isNullOrEmpty())
        assertFalse(rawStored!!.contains(secret))

        // 2. 篡改密文后解密失败返回 null。
        val tampered = rawStored.dropLast(4) + "AAAA"
        prefs.edit().putString(profileId, tampered).commit()
        assertNull(store.get(profileId))

        // 3. 重新写入并删除后返回 null。
        store.set(profileId, secret)
        assertEquals(secret, store.get(profileId))
        store.remove(profileId)
        assertNull(store.get(profileId))
    }
}
