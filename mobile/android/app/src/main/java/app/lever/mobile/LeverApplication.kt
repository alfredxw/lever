package app.lever.mobile

import android.app.Application
import android.content.res.Configuration
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import app.lever.mobile.core.NetworkMonitor
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.store.LeverStore
import java.util.Locale

class LeverApplication : Application() {
    lateinit var store: LeverStore
        private set

    private var networkMonitor: NetworkMonitor? = null

    override fun onCreate() {
        super.onCreate()
        AppLocale.init(this)
        store = LeverStore(this)
        store.bootstrap()

        networkMonitor = NetworkMonitor(
            context = this,
            onInitialState = { connected, _ -> store.setInitialNetworkConnected(connected) },
            onNetworkChanged = { connected, _ -> store.onNetworkChanged(connected) },
        ).also { it.start() }

        ProcessLifecycleOwner.get().lifecycle.addObserver(
            object : DefaultLifecycleObserver {
                override fun onStart(owner: LifecycleOwner) {
                    store.onAppForeground()
                }

                override fun onStop(owner: LifecycleOwner) {
                    store.onAppBackground()
                }
            },
        )
    }

    override fun onConfigurationChanged(newConfig: Configuration) {
        super.onConfigurationChanged(newConfig)
        val locale = if (!newConfig.locales.isEmpty) newConfig.locales[0] else Locale.getDefault()
        if (locale != null) {
            AppLocale.updateSystemLocale(locale)
            if (::store.isInitialized) {
                store.onSystemLocaleChanged()
            }
        }
    }
}
