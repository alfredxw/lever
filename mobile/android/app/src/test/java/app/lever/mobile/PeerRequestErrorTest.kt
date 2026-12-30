package app.lever.mobile

import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class PeerRequestErrorTest {
    @Test
    fun connectionLossIsDistinctFromRejectionOrLegacyErrors() {
        fun failure(json: String) = LeverBridge.envelopeError(LeverBridge.parseEnvelope(json))

        val lost = failure("""{"ok":false,"error":"连接中断","connectionLost":true}""")
        assertTrue(lost is LeverCoreException.ConnectionLost)
        assertEquals("连接中断", lost.message)
        val denied = failure("""{"ok":false,"error":"denied","status":403}""")
        assertEquals(403, (denied as LeverCoreException.Http).status)
        assertTrue(failure("""{"ok":false,"error":"other"}""") is LeverCoreException.Message)
    }
}
