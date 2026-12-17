package app.lever.mobile

import app.lever.mobile.core.NetworkSnapshot
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Test

class NetworkMonitorSignatureTest {
    @Test
    fun detectsVpnToggleOnSameWifi() {
        val wifiOnly = NetworkSnapshot(
            connected = true,
            hasLan = true,
            hasVpn = false,
            ipv4Addresses = listOf("wlan0=198.51.100.20"),
        )
        val wifiWithVpn = NetworkSnapshot(
            connected = true,
            hasLan = true,
            hasVpn = true,
            ipv4Addresses = listOf("wlan0=198.51.100.20", "tun0=203.0.113.1"),
        )
        assertNotEquals(wifiOnly.signature, wifiWithVpn.signature)
    }

    @Test
    fun detectsUnderlyingWifiToCellularSwitchWhileVpnStaysActive() {
        val vpnOverWifi = NetworkSnapshot(
            connected = true,
            hasLan = true,
            hasVpn = true,
            ipv4Addresses = listOf("tun0=203.0.113.1", "wlan0=198.51.100.20"),
        )
        val vpnOverCellular = NetworkSnapshot(
            connected = true,
            hasLan = false,
            hasVpn = true,
            ipv4Addresses = listOf("tun0=203.0.113.1"),
        )
        assertNotEquals(vpnOverWifi.signature, vpnOverCellular.signature)
    }

    @Test
    fun normalizesAddressOrderAndDuplicates() {
        val first = NetworkSnapshot(
            connected = true,
            hasLan = true,
            hasVpn = true,
            ipv4Addresses = listOf("wlan0=198.51.100.20", "tun0=203.0.113.1", "tun0=203.0.113.1"),
        )
        val second = NetworkSnapshot(
            connected = true,
            hasLan = true,
            hasVpn = true,
            ipv4Addresses = listOf("tun0=203.0.113.1", "wlan0=198.51.100.20"),
        )
        assertEquals(first.signature, second.signature)
    }
}
