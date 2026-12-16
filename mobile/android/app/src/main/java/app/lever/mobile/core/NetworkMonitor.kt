package app.lever.mobile.core

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import java.net.Inet4Address

/**
 * Mirrors iOS NWPathMonitor + NetworkFingerprintTracker:
 * tracks physical Wi-Fi / Ethernet availability for Go Core LAN probing and
 * notifies observers on real network / IPv4 subnet transitions without
 * firing spurious reconnects on transient virtual interfaces.
 */
class NetworkMonitor(
    context: Context,
    private val onInitialState: ((isConnected: Boolean, hasLan: Boolean) -> Unit)? = null,
    private val onNetworkChanged: (isConnected: Boolean, hasLan: Boolean) -> Unit,
) {
    private val cm = context.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    private var registered = false
    private var lastSignature: String? = null

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) = evaluate()
        override fun onLost(network: Network) = evaluate()
        override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) = evaluate()
        override fun onLinkPropertiesChanged(network: Network, props: LinkProperties) = evaluate()
    }

    fun start() {
        if (registered) return
        registered = true
        evaluate(emitInitial = false)
        val request = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .build()
        runCatching { cm.registerNetworkCallback(request, callback) }
    }

    fun stop() {
        if (!registered) return
        registered = false
        runCatching { cm.unregisterNetworkCallback(callback) }
    }

    private fun evaluate(emitInitial: Boolean = true) {
        val active = cm.activeNetwork
        val caps = active?.let { cm.getNetworkCapabilities(it) }
        val hasInternet = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) == true
        val isCaptivePortal = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_CAPTIVE_PORTAL) == true
        val connected = hasInternet && !isCaptivePortal
        val hasLan = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true ||
            caps?.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) == true

        val ipv4 = active?.let { net ->
            cm.getLinkProperties(net)?.linkAddresses
                ?.mapNotNull { it.address as? Inet4Address }
                ?.filter { !it.isLoopbackAddress }
                ?.map { it.hostAddress.orEmpty() }
                ?.sorted()
                ?.joinToString(",")
        }.orEmpty()

        LeverBridge.setLANAvailable(hasLan)
        val sig = "$connected|$hasLan|$ipv4"
        if (sig == lastSignature) return
        val wasInitialized = lastSignature != null
        lastSignature = sig
        if (!wasInitialized) {
            onInitialState?.invoke(connected, hasLan)
            return
        }
        if (emitInitial) {
            onNetworkChanged(connected, hasLan)
        }
    }
}
