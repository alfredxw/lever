package app.lever.mobile

import android.content.Intent
import android.content.res.Configuration
import android.graphics.Color
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.ui.platform.LocalConfiguration
import app.lever.mobile.core.push.LeverMessagingService
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.model.AppThemePreference
import app.lever.mobile.theme.LeverAppTheme
import app.lever.mobile.ui.RootContainer
import java.util.Locale

class MainActivity : ComponentActivity() {
    private val appStore get() = (application as LeverApplication).store

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        handleIntent(intent)

        setContent {
            val state by appStore.state.collectAsState()
            val configuration = LocalConfiguration.current
            val systemLocale = if (!configuration.locales.isEmpty) configuration.locales[0] else Locale.getDefault()
            LaunchedEffect(systemLocale?.toLanguageTag()) {
                systemLocale?.let {
                    AppLocale.updateSystemLocale(it)
                    appStore.onSystemLocaleChanged()
                }
            }
            val dark = when (state.themePreference) {
                AppThemePreference.SYSTEM -> isSystemInDarkTheme()
                AppThemePreference.LIGHT -> false
                AppThemePreference.DARK -> true
            }
            LaunchedEffect(dark) {
                enableEdgeToEdge(
                    statusBarStyle = if (dark) {
                        SystemBarStyle.dark(Color.TRANSPARENT)
                    } else {
                        SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
                    },
                    navigationBarStyle = if (dark) {
                        SystemBarStyle.dark(Color.TRANSPARENT)
                    } else {
                        SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
                    },
                )
            }
            LeverAppTheme(preference = state.themePreference) {
                RootContainer(store = appStore)
            }
        }
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        val locale = if (!newConfig.locales.isEmpty) newConfig.locales[0] else Locale.getDefault()
        if (locale != null) {
            AppLocale.updateSystemLocale(locale)
            appStore.onSystemLocaleChanged()
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIntent(intent)
    }

    private fun handleIntent(intent: Intent?) {
        if (intent == null) return
        val pushPayload = intent.getStringExtra(LeverMessagingService.EXTRA_PUSH_PAYLOAD)
        if (!pushPayload.isNullOrBlank()) {
            intent.removeExtra(LeverMessagingService.EXTRA_PUSH_PAYLOAD)
            intent.data = null
            appStore.handlePushPayloadOpen(pushPayload)
            return
        }
        val uri = intent.data
        if (uri != null) {
            intent.data = null
            appStore.handleIncomingUri(uri)
        }
    }
}
