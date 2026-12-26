package app.lever.mobile.core

import android.content.Context
import android.content.SharedPreferences
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.nio.charset.StandardCharsets
import java.security.KeyStore
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Tri-state secret lookup distinguishing definite missing entries from
 * transient Keystore/Keymaster/Direct-Boot unavailability or decryption failure.
 */
sealed class SecretReadResult {
    data class Found(val value: String) : SecretReadResult()
    data object NotFound : SecretReadResult()
    data class Unavailable(val reason: String? = null) : SecretReadResult()
}

internal interface SecretKeyBackend {
    fun getExistingKey(): SecretKey?
    fun generateKey(): SecretKey
    fun deleteKey()
}

private class AndroidKeyStoreBackend(
    private val keyAlias: String,
) : SecretKeyBackend {
    override fun getExistingKey(): SecretKey? {
        val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        return ks.getKey(keyAlias, null) as? SecretKey
    }

    override fun generateKey(): SecretKey {
        val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        val spec = KeyGenParameterSpec.Builder(
            keyAlias,
            KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
        )
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        gen.init(spec)
        return gen.generateKey()
    }

    override fun deleteKey() {
        runCatching {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            if (ks.containsAlias(keyAlias)) {
                ks.deleteEntry(keyAlias)
            }
        }
    }

    companion object {
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
    }
}

/**
 * Hardware-backed Android Keystore (AES-256-GCM) credential store.
 * Avoids deprecated Jetpack EncryptedSharedPreferences while keeping all
 * Ed25519 keys, Cloud tokens, LAN grants, and push seal keys encrypted at rest.
 *
 * Read paths strictly use [SecretKeyBackend.getExistingKey] and never generate
 * or overwrite the keystore alias when ciphertext is already persisted.
 */
class KeystoreSecretStore internal constructor(
    private val prefs: SharedPreferences,
    private val keyBackend: SecretKeyBackend,
) {
    constructor(context: Context) : this(
        prefs = context.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE),
        keyBackend = AndroidKeyStoreBackend(KEY_ALIAS),
    )

    private val lock = Any()

    fun read(key: String): SecretReadResult = synchronized(lock) {
        val encoded = try {
            prefs.getString(key, null)
        } catch (t: Throwable) {
            return SecretReadResult.Unavailable(t.message)
        } ?: return SecretReadResult.NotFound

        return try {
            val raw = Base64.getDecoder().decode(encoded.trim())
            if (raw.size <= IV_LENGTH) {
                return SecretReadResult.Unavailable("corrupted ciphertext")
            }
            val secretKey = keyBackend.getExistingKey()
                ?: return SecretReadResult.Unavailable("keystore key unavailable")
            val iv = raw.copyOfRange(0, IV_LENGTH)
            val ciphertext = raw.copyOfRange(IV_LENGTH, raw.size)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, secretKey, GCMParameterSpec(TAG_BITS, iv))
            SecretReadResult.Found(String(cipher.doFinal(ciphertext), StandardCharsets.UTF_8))
        } catch (t: Throwable) {
            SecretReadResult.Unavailable(t.message ?: t.javaClass.simpleName)
        }
    }

    fun get(key: String): String? = when (val res = read(key)) {
        is SecretReadResult.Found -> res.value
        SecretReadResult.NotFound, is SecretReadResult.Unavailable -> null
    }

    fun set(key: String, value: String): Boolean = synchronized(lock) {
        return runCatching {
            val secretKey = getOrCreateKeyForWrite() ?: return false
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.ENCRYPT_MODE, secretKey)
            val iv = cipher.iv
            val encrypted = cipher.doFinal(value.toByteArray(StandardCharsets.UTF_8))
            val combined = ByteArray(iv.size + encrypted.size)
            System.arraycopy(iv, 0, combined, 0, iv.size)
            System.arraycopy(encrypted, 0, combined, iv.size, encrypted.size)
            val b64 = Base64.getEncoder().encodeToString(combined)
            prefs.edit().putString(key, b64).commit()
        }.getOrDefault(false)
    }

    fun delete(key: String): Boolean = synchronized(lock) {
        runCatching { prefs.edit().remove(key).commit() }.getOrDefault(false)
    }

    /**
     * Explicitly wipes all persisted ciphertexts and deletes the keystore alias.
     * Must only be invoked after explicit user confirmation on credential recovery.
     */
    fun resetAll(): Boolean = synchronized(lock) {
        val cleared = runCatching { prefs.edit().clear().commit() }.getOrDefault(false)
        keyBackend.deleteKey()
        cleared
    }

    private fun getOrCreateKeyForWrite(): SecretKey? {
        keyBackend.getExistingKey()?.let { return it }
        // Never overwrite an alias when encrypted entries already exist in SharedPreferences:
        // a transient Keystore HAL/Direct-Boot null would otherwise permanently brick all
        // previously encrypted credentials.
        if (prefs.all.isNotEmpty()) {
            return null
        }
        return keyBackend.generateKey()
    }

    companion object {
        private const val KEY_ALIAS = "app.lever.mobile.credentials.v1"
        private const val PREFS_NAME = "lever_secure_credentials_v1"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val IV_LENGTH = 12
        private const val TAG_BITS = 128
    }
}
