package app.lever.mobile.core.push

import android.content.ContentProvider
import android.content.ContentValues
import android.content.Context
import android.database.Cursor
import android.net.Uri
import android.util.Log
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.FirebaseClientConfig
import app.lever.mobile.model.LeverJson
import com.google.firebase.FirebaseApp
import com.google.firebase.FirebaseOptions
import com.google.firebase.messaging.FirebaseMessaging
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.encodeToString
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * Supports pairing a single Lever APK with Lever Cloud or direct hosts that
 * provide their own Firebase project credentials. Restores FirebaseApp during
 * process cold-start so background FCM delivery works even without an Activity.
 */
object LeverFirebaseManager {
    private const val PREFS_NAME = "lever-firebase"
    private const val KEY_OPTIONS = "options"
    private const val TAG = "LeverFirebase"

    fun configureAndPersist(context: Context, config: FirebaseClientConfig): Boolean {
        if (!config.isValid) return false
        val ok = configure(context, config)
        if (ok) {
            val raw = LeverJson.encodeToString(config)
            context.applicationContext
                .getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
                .edit()
                .putString(KEY_OPTIONS, raw)
                .apply()
        }
        return ok
    }

    fun restoreSaved(context: Context): Boolean {
        val raw = context.applicationContext
            .getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .getString(KEY_OPTIONS, null) ?: return false
        val config = runCatching { LeverJson.decodeFromString(FirebaseClientConfig.serializer(), raw) }.getOrNull()
            ?: return false
        return configure(context, config)
    }

    fun clear(context: Context) {
        context.applicationContext
            .getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .remove(KEY_OPTIONS)
            .apply()
    }

    fun configure(context: Context, config: FirebaseClientConfig): Boolean {
        if (!config.isValid) return false
        return runCatching {
            val appCtx = context.applicationContext
            val options = FirebaseOptions.Builder()
                .setProjectId(config.projectId)
                .setApplicationId(config.appId)
                .setApiKey(config.apiKey)
                .setGcmSenderId(config.senderId)
                .build()
            val current = FirebaseApp.getApps(appCtx).find { it.name == FirebaseApp.DEFAULT_APP_NAME }
            if (current != null && current.options == options) return true
            current?.delete()
            FirebaseApp.initializeApp(appCtx, options)
            true
        }.onFailure {
            Log.w(TAG, "Firebase initialization skipped: ${it.message}")
        }.getOrDefault(false)
    }

    suspend fun fetchFcmToken(context: Context): String {
        val appCtx = context.applicationContext
        AppLocale.init(appCtx)
        if (FirebaseApp.getApps(appCtx).isEmpty()) {
            check(restoreSaved(appCtx)) {
                L(
                    "尚未配置 Firebase 推送参数，请先登录 Lever Cloud 或在主机配置 push.json",
                    "Firebase push settings are not configured. Sign in to Lever Cloud or configure push.json on your host.",
                )
            }
        }
        return suspendCancellableCoroutine { cont ->
            FirebaseMessaging.getInstance().token
                .addOnSuccessListener { token ->
                    if (cont.isActive) cont.resume(token)
                }
                .addOnFailureListener { err ->
                    if (cont.isActive) cont.resumeWithException(err)
                }
        }
    }
}

class LeverFirebaseInit : ContentProvider() {
    override fun onCreate(): Boolean {
        context?.let {
            AppLocale.init(it)
            LeverFirebaseManager.restoreSaved(it)
        }
        return true
    }

    override fun query(uri: Uri, projection: Array<out String>?, selection: String?, args: Array<out String>?, sort: String?): Cursor? = null
    override fun getType(uri: Uri): String? = null
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun delete(uri: Uri, selection: String?, args: Array<out String>?): Int = 0
    override fun update(uri: Uri, values: ContentValues?, selection: String?, args: Array<out String>?): Int = 0
}
