package app.lever.mobile.core

import android.content.Context
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import java.net.Inet4Address
import java.util.concurrent.ConcurrentHashMap

internal data class NetworkSnapshot(
    val connected: Boolean,
    val hasLan: Boolean,
    val hasVpn: Boolean,
    val ipv4Addresses: List<String>,
) {
    val signature: String
        get() = "$connected|$hasLan|$hasVpn|${ipv4Addresses.sorted().distinct().joinToString(",")}"
}

/**
 * Mirrors iOS NWPathMonitor + NetworkFingerprintTracker:
 * tracks physical Wi-Fi / Ethernet availability for Go Core LAN probing and
 * notifies observers on real network, IPv4 subnet, or VPN/proxy tunnel
 * transitions without firing spurious reconnects on transient virtual interfaces.
 */
class NetworkMonitor(
    context: Context,
    private val onInitialState: ((isConnected: Boolean, hasLan: Boolean) -> Unit)? = null,
    private val onNetworkChanged: (isConnected: Boolean, hasLan: Boolean) -> Unit,
) {
    private val cm = context.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as ConnectivityManager
    private var registered = false
    private var lastSignature: String? = null
    private val trackedCaps = ConcurrentHashMap<Network, NetworkCapabilities>()
    private val trackedIpv4 = ConcurrentHashMap<Network, List<String>>()

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            cm.getNetworkCapabilities(network)?.let { trackedCaps[network] = it }
            cm.getLinkProperties(network)?.let { trackedIpv4[network] = extractIPv4(it) }
            evaluate()
        }

        override fun onLost(network: Network) {
            trackedCaps.remove(network)
            trackedIpv4.remove(network)
            evaluate()
        }

        override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
            trackedCaps[network] = caps
            evaluate()
        }

        override fun onLinkPropertiesChanged(network: Network, props: LinkProperties) {
            trackedIpv4[network] = extractIPv4(props)
            evaluate()
        }
    }

    fun start() {
        if (registered) return
        registered = true
        evaluate(emitInitial = false)
        // Remove the default NET_CAPABILITY_NOT_VPN filter so VPN/proxy apps
        // (Clash, Shadowrocket, WireGuard, Tailscale, etc.) trigger callbacks too.
        val request = NetworkRequest.Builder()
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .removeCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN)
            .build()
        runCatching { cm.registerNetworkCallback(request, callback) }
    }

    fun stop() {
        if (!registered) return
        registered = false
        trackedCaps.clear()
        trackedIpv4.clear()
        runCatching { cm.unregisterNetworkCallback(callback) }
    }

    private fun extractIPv4(props: LinkProperties): List<String> {
        val iface = props.interfaceName.orEmpty()
        return props.linkAddresses
            .mapNotNull { it.address as? Inet4Address }
            .filter { !it.isLoopbackAddress && !it.isLinkLocalAddress }
            .map { addr ->
                val ip = addr.hostAddress.orEmpty()
                if (iface.isNotEmpty()) "$iface=$ip" else ip
            }
    }

    private fun evaluate(emitInitial: Boolean = true) {
        val active = cm.activeNetwork
        val caps = active?.let { cm.getNetworkCapabilities(it) }
        val activeIps = active?.let { cm.getLinkProperties(it)?.let(::extractIPv4) }.orEmpty()

        val hasInternet = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET) == true
        val isCaptivePortal = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_CAPTIVE_PORTAL) == true
        val connected = hasInternet && !isCaptivePortal

        val activeHasVpn = caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true
        val anyTrackedVpn = trackedCaps.values.any { it.hasTransport(NetworkCapabilities.TRANSPORT_VPN) }
        val hasVpn = activeHasVpn || anyTrackedVpn

        val activeHasLan = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true ||
            caps?.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) == true
        val underlyingHasLan = trackedCaps.values.any { c ->
            !c.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
                (c.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
                    c.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))
        }
        val hasLan = activeHasLan || underlyingHasLan

        // Include active network IPs plus any tracked VPN or underlying LAN IPs so
        // toggling a VPN on the same Wi-Fi OR changing Wi-Fi under an active VPN
        // always updates the fingerprint.
        val ips = buildList {
            addAll(activeIps)
            for ((net, netCaps) in trackedCaps) {
                if (net == active) continue
                val relevant = netCaps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) ||
                    netCaps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
                    netCaps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
                if (relevant) {
                    trackedIpv4[net]?.let(::addAll)
                }
            }
        }

        val snapshot = NetworkSnapshot(
            connected = connected,
            hasLan = hasLan,
            hasVpn = hasVpn,
            ipv4Addresses = ips,
        )

        LeverBridge.setLANAvailable(snapshot.hasLan)
        val sig = snapshot.signature
        if (sig == lastSignature) return
        val wasInitialized = lastSignature != null
        lastSignature = sig
        if (!wasInitialized) {
            onInitialState?.invoke(snapshot.connected, snapshot.hasLan)
            return
        }
        if (emitInitial) {
            onNetworkChanged(snapshot.connected, snapshot.hasLan)
        }
    }
}
