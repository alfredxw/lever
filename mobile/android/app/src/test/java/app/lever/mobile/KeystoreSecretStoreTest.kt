package app.lever.mobile

import android.content.SharedPreferences
import app.lever.mobile.core.KeystoreSecretStore
import app.lever.mobile.core.SecretKeyBackend
import app.lever.mobile.core.SecretReadResult
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.KeyStoreException
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey

class KeystoreSecretStoreTest {
    private class InMemorySharedPreferences : SharedPreferences {
        private val map = LinkedHashMap<String, Any?>()

        override fun getAll(): MutableMap<String, *> = LinkedHashMap(map)
        override fun getString(key: String?, defValue: String?): String? =
            (map[key] as? String) ?: defValue
        override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? = null
        override fun getInt(key: String?, defValue: Int): Int = defValue
        override fun getLong(key: String?, defValue: Long): Long = defValue
        override fun getFloat(key: String?, defValue: Float): Float = defValue
        override fun getBoolean(key: String?, defValue: Boolean): Boolean = defValue
        override fun contains(key: String?): Boolean = map.containsKey(key)
        override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}
        override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}

        override fun edit(): SharedPreferences.Editor = object : SharedPreferences.Editor {
            private var clearAll = false
            private val updates = LinkedHashMap<String, Any?>()
            private val removals = HashSet<String>()

            override fun putString(key: String?, value: String?): SharedPreferences.Editor = apply {
                if (key != null) {
                    if (value == null) removals.add(key) else {
                        removals.remove(key)
                        updates[key] = value
                    }
                }
            }
            override fun putStringSet(key: String?, values: MutableSet<String>?) = this
            override fun putInt(key: String?, value: Int) = this
            override fun putLong(key: String?, value: Long) = this
            override fun putFloat(key: String?, value: Float) = this
            override fun putBoolean(key: String?, value: Boolean) = this
            override fun remove(key: String?): SharedPreferences.Editor = apply {
                if (key != null) {
                    updates.remove(key)
                    removals.add(key)
                }
            }
            override fun clear(): SharedPreferences.Editor = apply {
                clearAll = true
                updates.clear()
                removals.clear()
            }
            override fun commit(): Boolean {
                apply()
                return true
            }
            override fun apply() {
                if (clearAll) map.clear()
                for (k in removals) map.remove(k)
                map.putAll(updates)
            }
        }
    }

    private class FakeKeyBackend : SecretKeyBackend {
        var storedKey: SecretKey? = null
        var transientNull: Boolean = false
        var transientThrow: Throwable? = null
        var generateCalls: Int = 0
        var deleteCalls: Int = 0

        override fun getExistingKey(): SecretKey? {
            transientThrow?.let { throw it }
            if (transientNull) return null
            return storedKey
        }

        override fun generateKey(): SecretKey {
            generateCalls++
            val gen = KeyGenerator.getInstance("AES")
            gen.init(256)
            val key = gen.generateKey()
            storedKey = key
            return key
        }

        override fun deleteKey() {
            deleteCalls++
            storedKey = null
        }
    }

    @Test
    fun readReturnsNotFoundWithoutTouchingKeystore() {
        val prefs = InMemorySharedPreferences()
        val backend = FakeKeyBackend().apply {
            transientThrow = KeyStoreException("should not be called for absent key")
        }
        val store = KeystoreSecretStore(prefs, backend)

        assertEquals(SecretReadResult.NotFound, store.read("paired-controller-v1"))
        assertEquals(0, backend.generateCalls)
    }

    @Test
    fun readNeverGeneratesOrOverwritesKeyOnTransientNullOrException() {
        val prefs = InMemorySharedPreferences()
        val backend = FakeKeyBackend()
        val store = KeystoreSecretStore(prefs, backend)

        assertTrue(store.set("paired-controller-v1", """{"host":"work-mac"}"""))
        assertEquals(1, backend.generateCalls)
        val originalKey = backend.storedKey

        // Simulate transient Direct-Boot / HAL null key on read.
        backend.transientNull = true
        val nullRead = store.read("paired-controller-v1")
        assertTrue("expected Unavailable on null key, got $nullRead", nullRead is SecretReadResult.Unavailable)
        assertEquals("read path must NEVER generate a replacement key", 1, backend.generateCalls)
        assertEquals("original AES key must remain intact", originalKey, backend.storedKey)

        // Writing while existing ciphertext is present and key is unavailable must ALSO fail closed.
        assertFalse(store.set("another-key", "value"))
        assertEquals("write path must not overwrite alias while ciphertext exists", 1, backend.generateCalls)
        assertEquals(originalKey, backend.storedKey)

        // Simulate transient KeyStoreException on read.
        backend.transientNull = false
        backend.transientThrow = KeyStoreException("Keystore Binder busy")
        val errRead = store.read("paired-controller-v1")
        assertTrue("expected Unavailable on KeyStoreException, got $errRead", errRead is SecretReadResult.Unavailable)
        assertEquals(1, backend.generateCalls)

        // Once Keystore recovers, original ciphertext decrypts cleanly.
        backend.transientThrow = null
        assertEquals(
            SecretReadResult.Found("""{"host":"work-mac"}"""),
            store.read("paired-controller-v1"),
        )
    }

    @Test
    fun explicitResetClearsCiphertextAndAllowsFreshKeyInitialization() {
        val prefs = InMemorySharedPreferences()
        val backend = FakeKeyBackend()
        val store = KeystoreSecretStore(prefs, backend)

        assertTrue(store.set("paired-controller-v1", "old-secret"))
        assertEquals(1, backend.generateCalls)

        // Simulate permanently lost keystore key.
        backend.storedKey = null
        assertTrue(store.read("paired-controller-v1") is SecretReadResult.Unavailable)
        assertFalse(store.set("paired-controller-v1", "new-secret"))

        // Explicit user-confirmed reset wipes ciphertext + alias, enabling clean re-init.
        assertTrue(store.resetAll())
        assertEquals(1, backend.deleteCalls)
        assertEquals(SecretReadResult.NotFound, store.read("paired-controller-v1"))

        assertTrue(store.set("paired-controller-v1", "fresh-secret"))
        assertEquals(2, backend.generateCalls)
        assertEquals(SecretReadResult.Found("fresh-secret"), store.read("paired-controller-v1"))
    }
}
