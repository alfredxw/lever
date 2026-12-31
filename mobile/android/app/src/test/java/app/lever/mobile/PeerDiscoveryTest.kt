package app.lever.mobile

import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.PeerIndex
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class PeerDiscoveryTest {
    private val snapshot = LeverJson.decodeFromString<PeerIndex>(
        """{"node":{"nodeId":"mac","name":"Studio","platform":"darwin","protocolVersion":1,
            "minCompatibleProtocol":1,"features":["peer_v1","sync_v2"],"accessLevel":"workspace",
            "readOnlyFs":true,"draining":true,"online":true}}""",
    )

    @Test
    fun liveOverviewPreservesHostRestrictions() {
        val device = requireNotNull(snapshot.pairedDevice("mac", fromCache = false))
        assertEquals("Studio", device.name)
        assertEquals(true, device.draining)
        assertEquals(true, device.node?.readOnlyFs)
        assertEquals(true, device.node?.supportsSyncV2)
    }

    @Test
    fun unverifiedResponsesCannotIntroduceDevices() {
        val descriptor = requireNotNull(snapshot.node)
        assertNull(snapshot.pairedDevice("other", false))
        assertNull(snapshot.pairedDevice("mac", true))
        assertNull(snapshot.copy(incremental = true).pairedDevice("mac", false))
        assertNull(snapshot.copy(node = null).pairedDevice("mac", false))
        assertNull(snapshot.copy(node = descriptor.copy(accessLevel = "none")).pairedDevice("mac", false))
        assertNull(snapshot.copy(node = descriptor.copy(minCompatibleProtocol = 0)).pairedDevice("mac", false))
        assertNull(snapshot.copy(node = descriptor.copy(minCompatibleProtocol = 2)).pairedDevice("mac", false))
    }
}
