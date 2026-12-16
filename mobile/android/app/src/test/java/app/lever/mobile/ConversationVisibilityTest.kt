package app.lever.mobile

import app.lever.mobile.model.ChatRoute
import app.lever.mobile.model.ChatViewScope
import app.lever.mobile.model.TopicRoute
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ConversationVisibilityTest {
    @Test
    fun lateHistoryMayOnlyMarkTheVisibleConversationRead() {
        val chat = ChatRoute("mac", "agent", "chat", scope = ChatViewScope.SINGLE_CHAT)
        val state = LeverUiState(activeChatRoute = chat)
        val key = LeverStore.chatKey("mac", "chat", false)
        assertTrue(state.showsConversation(key))
        assertFalse(state.showsConversation(LeverStore.chatKey("other", "chat", false)))
        assertFalse(state.showsConversation(LeverStore.chatKey("mac", "chat", true)))
        assertFalse(state.copy(activeChatRoute = null).showsConversation(key))
        assertFalse(state.copy(activeChatRoute = chat.copy(scope = ChatViewScope.ALL_SESSIONS)).showsConversation(key))

        val topic = state.copy(activeTopicRoute = TopicRoute("mac", "agent", "chat", topicId = "new"))
        assertTrue(topic.showsConversation(key, "new"))
        assertFalse(topic.showsConversation(key, "old"))
        assertFalse(topic.showsConversation(key))
        assertFalse(state.showsConversation(key, "new"))
    }
}
