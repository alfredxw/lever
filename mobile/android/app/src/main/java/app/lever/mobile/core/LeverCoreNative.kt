package app.lever.mobile.core

import android.content.Context
import android.net.wifi.WifiManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log

/** Returned by nativeFetchBinary across JNI. Kept by ProGuard. */
class NativeBinaryResult(
    val status: Int,
    val contentType: String?,
    val error: String?,
    val data: ByteArray?,
)

/** Tri-state secret lookup result returned across JNI. Kept by ProGuard. */
class NativeSecretReadResult(
    val status: Int,
    val value: String?,
) {
    companion object {
        const val STATUS_OK = 0
        const val STATUS_NOT_FOUND = 1
        const val STATUS_TRANSIENT_ERROR = -1
    }
}

/** Invoked by libLeverCoreJNI.so from Go goroutines. Kept by ProGuard. */
interface LeverCoreCallbacks {
    fun onSecretGet(key: String): NativeSecretReadResult
    fun onSecretSet(key: String, value: String): Boolean
    fun onSecretDelete(key: String): Boolean
    fun onEvent(kind: String, payload: String)
    fun onDiscoveryHook()
}

object LeverCoreNative {
    @Volatile
    private var loaded = false

    fun ensureLoaded() {
        if (loaded) return
        synchronized(this) {
            if (loaded) return
            System.loadLibrary("LeverCore")
            System.loadLibrary("LeverCoreJNI")
            loaded = true
        }
    }

    external fun nativeInit(callback: LeverCoreCallbacks)
    external fun nativeSetPlatform(platform: String, defaultName: String)
    external fun nativeStatus(): String?
    external fun nativeValidPairLink(link: String): Boolean
    external fun nativePair(link: String, deviceName: String): String?
    external fun nativeUnpair(): String?
    external fun nativeRequest(reqId: Long, method: String, path: String, body: String): String?
    external fun nativeCancelRequest(reqId: Long)
    external fun nativeFetchBinary(reqId: Long, path: String): NativeBinaryResult?
    external fun nativeWatch(active: Boolean, gen: Long): String?
    external fun nativeWatchChat(nodeId: String, chatId: String, after: String)
    external fun nativeSetLANAvailable(available: Boolean)
    external fun nativeNetworkChanged()
    external fun nativePrepareReconnect(forceRestart: Boolean)
    external fun nativeClearSecretCache()
    external fun nativeRegisterPushToken(token: String): String?
    external fun nativeDisablePush(): String?
    external fun nativeOpenPush(payload: String): String?
}

/**
 * Acquires a bounded Android WifiManager.MulticastLock before Go mDNS/Bonjour
 * probes run, preventing Wi-Fi drivers from silently dropping mDNS packets.
 */
class AndroidMulticastDiscoveryHelper(context: Context) {
    private val appContext = context.applicationContext
    private val mainHandler = Handler(Looper.getMainLooper())
    private val lockObj = Any()
    private var multicastLock: WifiManager.MulticastLock? = null
    private val releaseRunnable = Runnable {
        synchronized(lockObj) {
            runCatching {
                multicastLock?.let { if (it.isHeld) it.release() }
            }
        }
    }

    fun allowDiscovery() {
        runCatching {
            val wifi = appContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager ?: return
            synchronized(lockObj) {
                val lock = multicastLock ?: wifi.createMulticastLock("lever-discovery").apply {
                    setReferenceCounted(false)
                    multicastLock = this
                }
                if (!lock.isHeld) lock.acquire()
            }
            mainHandler.removeCallbacks(releaseRunnable)
            mainHandler.postDelayed(releaseRunnable, 2200L)
        }.onFailure {
            Log.w("LeverDiscovery", "MulticastLock unavailable: ${it.message}")
        }
    }

    companion object {
        fun defaultDeviceName(): String {
            val model = Build.MODEL?.trim().orEmpty()
            val brand = Build.MANUFACTURER?.trim().orEmpty()
            return when {
                model.isNotEmpty() && brand.isNotEmpty() && !model.startsWith(brand, ignoreCase = true) ->
                    "${brand.replaceFirstChar { it.uppercase() }} $model"
                model.isNotEmpty() -> model
                else -> "Android"
            }
        }
    }
}
