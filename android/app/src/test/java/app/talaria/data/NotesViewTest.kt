package app.talaria.data

import kotlinx.serialization.json.Json
import org.junit.Assert.assertEquals
import org.junit.Test

class NotesViewTest {
    private val json = Json { ignoreUnknownKeys = true }

    @Test fun notesAreReadAsTheServerSendsThemNow() {
        val v = json.decodeFromString(ProfileDto.serializer(),
            """{"memory":{"entries":[{"text":"Telegram: token in place","date":"2026-12-01","age":"11 days ago","source":"abc"}],"used":5,"limit":10}}""")
        assertEquals(NoteEntry("Telegram: token in place", "2026-12-01", "11 days ago", "abc"), v.memory.entries.single())
        assertEquals(5, v.memory.used)
    }

    @Test fun notesFromAnOlderServerAreStillRead() {
        val v = json.decodeFromString(ProfileDto.serializer(), """{"user":{"entries":["Likes short answers"],"used":1,"limit":10}}""")
        assertEquals("Likes short answers", v.user.entries.single().text)
    }
}
