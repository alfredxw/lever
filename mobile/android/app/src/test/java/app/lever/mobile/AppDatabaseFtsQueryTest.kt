package app.lever.mobile

import app.lever.mobile.core.db.AppDatabase
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class AppDatabaseFtsQueryTest {
    @Test
    fun fts4QueryUsesBarePrefixForLatinAndQuotedPhraseForCjk() {
        // FTS4 ignores `*` after double-quoted phrases; Latin tokens must use bare prefix syntax.
        assertEquals("auth*", AppDatabase.buildFtsQuery("auth"))
        assertEquals("quic* \"重 连\"", AppDatabase.buildFtsQuery("QUIC 重连"))
        assertEquals("quic* \"重 连\"", AppDatabase.buildFtsQuery("QUIC重连"))
        assertEquals("\"权 限\"", AppDatabase.buildFtsQuery("权限"))
        assertEquals("\"ス ト\"", AppDatabase.buildFtsQuery("スト"))
        assertEquals("\"권 한\"", AppDatabase.buildFtsQuery("권한"))
        // Special operators and quotes must be neutralized instead of throwing FTS4 syntax errors.
        assertEquals("and* or* not*", AppDatabase.buildFtsQuery("AND OR NOT"))
        assertEquals("col* val*", AppDatabase.buildFtsQuery("col:val"))
        assertNull(AppDatabase.buildFtsQuery("   ---   "))
    }

    @Test
    fun searchTermsSeparatesHanKanaAndHangul() {
        assertEquals("QUIC 重 连 ", AppDatabase.searchTerms("QUIC重连"))
        assertEquals("テ ス ト 권 한 ", AppDatabase.searchTerms("テスト권한"))
    }
}
