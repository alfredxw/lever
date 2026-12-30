package app.lever.mobile.core.db

import android.content.ContentValues
import android.content.Context
import android.database.sqlite.SQLiteDatabase
import android.database.sqlite.SQLiteOpenHelper
import android.util.Log
import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.RunItem
import app.lever.mobile.model.SyncOutboxMutation
import app.lever.mobile.model.TaskNote
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString
import java.io.File

/**
 * Native SQLite WAL + FTS4 database mirroring iOS GRDB AppDatabase.swift:
 * - WAL mode enabled for concurrent multi-reader + single serialized writer queue
 * - Tables: kv, records + record_search (FTS4 unicode61), run_steps, note_docs + note_search (FTS4)
 * - CJK ideographic character spacing for millisecond unspaced Chinese prefix search
 */
@OptIn(ExperimentalCoroutinesApi::class)
class AppDatabase(context: Context) {
    private val appContext = context.applicationContext
    private val writerDispatcher = Dispatchers.IO.limitedParallelism(1)
    private val readerDispatcher = Dispatchers.IO

    private val helper: SQLiteOpenHelper = object : SQLiteOpenHelper(
        appContext,
        DB_NAME,
        null,
        DB_VERSION,
    ) {
        override fun onConfigure(db: SQLiteDatabase) {
            super.onConfigure(db)
            db.enableWriteAheadLogging()
            db.execSQL("PRAGMA synchronous = NORMAL;")
            db.execSQL("PRAGMA temp_store = MEMORY;")
        }

        override fun onCreate(db: SQLiteDatabase) {
            db.execSQL(
                """
                CREATE TABLE IF NOT EXISTS kv(
                    key TEXT PRIMARY KEY,
                    payload BLOB NOT NULL,
                    updated_at INTEGER NOT NULL
                )
                """.trimIndent(),
            )
            db.execSQL(
                """
                CREATE TABLE IF NOT EXISTS records(
                    scope TEXT NOT NULL,
                    kind TEXT NOT NULL,
                    id TEXT NOT NULL,
                    session_id TEXT NOT NULL DEFAULT '',
                    sequence INTEGER NOT NULL DEFAULT 0,
                    payload BLOB NOT NULL,
                    updated_at INTEGER NOT NULL,
                    PRIMARY KEY(scope, kind, id)
                )
                """.trimIndent(),
            )
            db.execSQL(
                "CREATE INDEX IF NOT EXISTS idx_records_scope_sess_seq ON records(scope, session_id, kind, sequence DESC)",
            )
            db.execSQL(
                "CREATE VIRTUAL TABLE IF NOT EXISTS record_search USING fts4(terms, tokenize=unicode61)",
            )
            db.execSQL(
                """
                CREATE TRIGGER IF NOT EXISTS remove_record_search AFTER DELETE ON records BEGIN
                    DELETE FROM record_search WHERE docid = old.rowid;
                END
                """.trimIndent(),
            )
            db.execSQL(
                """
                CREATE TABLE IF NOT EXISTS run_steps(
                    device_id TEXT NOT NULL,
                    run_id TEXT NOT NULL,
                    payload BLOB NOT NULL,
                    PRIMARY KEY(device_id, run_id)
                )
                """.trimIndent(),
            )
            db.execSQL(
                """
                CREATE TABLE IF NOT EXISTS note_docs(
                    device_id TEXT NOT NULL,
                    note_id TEXT NOT NULL,
                    title TEXT NOT NULL DEFAULT '',
                    project TEXT NOT NULL DEFAULT '',
                    state TEXT NOT NULL DEFAULT 'active',
                    version TEXT NOT NULL DEFAULT '',
                    updated_at INTEGER NOT NULL DEFAULT 0,
                    plain_text TEXT NOT NULL DEFAULT '',
                    payload BLOB NOT NULL,
                    PRIMARY KEY(device_id, note_id)
                )
                """.trimIndent(),
            )
            db.execSQL(
                "CREATE INDEX IF NOT EXISTS idx_note_docs_device_state ON note_docs(device_id, state, updated_at DESC)",
            )
            db.execSQL(
                "CREATE VIRTUAL TABLE IF NOT EXISTS note_search USING fts4(terms, tokenize=unicode61)",
            )
            db.execSQL(
                """
                CREATE TRIGGER IF NOT EXISTS remove_note_search AFTER DELETE ON note_docs BEGIN
                    DELETE FROM note_search WHERE docid = old.rowid;
                END
                """.trimIndent(),
            )
            db.execSQL(
                """
                CREATE TABLE IF NOT EXISTS pending_mutations(
                    id INTEGER PRIMARY KEY,
                    device_id TEXT NOT NULL,
                    entity_key TEXT NOT NULL,
                    kind TEXT NOT NULL,
                    session_id TEXT NOT NULL,
                    sequence INTEGER,
                    pinned_at INTEGER,
                    mark_read INTEGER NOT NULL DEFAULT 0,
                    state TEXT NOT NULL DEFAULT 'pending',
                    attempts INTEGER NOT NULL DEFAULT 0,
                    last_error TEXT NOT NULL DEFAULT '',
                    created_at REAL NOT NULL,
                    updated_at REAL NOT NULL
                )
                """.trimIndent(),
            )
            db.execSQL(
                "CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_mutations_device_entity ON pending_mutations(device_id, entity_key)",
            )
            db.execSQL(
                "CREATE INDEX IF NOT EXISTS idx_pending_mutations_device_id ON pending_mutations(device_id, id ASC)",
            )
        }

        override fun onUpgrade(db: SQLiteDatabase, oldVersion: Int, newVersion: Int) {
            onCreate(db)
            if (oldVersion < 2) {
                db.execSQL("DROP INDEX IF EXISTS idx_outbox_pending")
                db.execSQL("DROP TABLE IF EXISTS outbox")
            }
            if (oldVersion < 3) {
                rebuildFtsIndexes(db)
            }
        }

        private fun rebuildFtsIndexes(db: SQLiteDatabase) {
            db.delete("record_search", null, null)
            db.rawQuery("SELECT rowid, payload FROM records", null).use { c ->
                while (c.moveToNext()) {
                    val rowId = c.getLong(0)
                    val rec = runCatching {
                        LeverJson.decodeFromString<ArchiveRecord>(c.getBlob(1).toString(Charsets.UTF_8))
                    }.getOrNull() ?: continue
                    val isActiveStreamingRun = rec.kind == "run" && rec.status in setOf("starting", "running")
                    if (!isActiveStreamingRun && rec.superseded != true && rec.kind in setOf("agent", "chat", "session", "run")) {
                        val textParts = buildList {
                            rec.title?.let { add(it) }
                            rec.preview?.let { add(it) }
                            rec.text?.let { add(it) }
                            rec.items.orEmpty().forEach { item ->
                                if (item.kind == "text" || item.kind == "user") {
                                    item.text?.let { add(it) }
                                }
                            }
                        }
                        val terms = searchTerms(textParts.joinToString(" "))
                        if (terms.isNotBlank()) {
                            val ftsCv = ContentValues().apply {
                                put("docid", rowId)
                                put("terms", terms)
                            }
                            db.insert("record_search", null, ftsCv)
                        }
                    }
                }
            }
            db.delete("note_search", null, null)
            db.rawQuery("SELECT rowid, title, project, plain_text FROM note_docs", null).use { c ->
                while (c.moveToNext()) {
                    val rowId = c.getLong(0)
                    val title = c.getString(1).orEmpty()
                    val project = c.getString(2).orEmpty()
                    val plainText = c.getString(3).orEmpty()
                    val terms = searchTerms(listOf(title, project, plainText).joinToString(" "))
                    if (terms.isNotBlank()) {
                        val ftsCv = ContentValues().apply {
                            put("docid", rowId)
                            put("terms", terms)
                        }
                        db.insert("note_search", null, ftsCv)
                    }
                }
            }
        }
    }

    data class SearchMatch(
        val scope: String,
        val record: ArchiveRecord,
    )

    suspend fun prepare() = withContext(writerDispatcher) {
        helper.writableDatabase
        Unit
    }

    // MARK: - Key-Value Store

    private fun putRawKV(db: SQLiteDatabase, key: String, bytes: ByteArray) {
        db.execSQL(
            "INSERT OR REPLACE INTO kv(key,payload,updated_at) VALUES(?,?,?)",
            arrayOf(key, bytes, System.currentTimeMillis() / 1000L),
        )
    }

    suspend fun saveRawKV(key: String, bytes: ByteArray) = withContext(writerDispatcher) {
        runCatching { putRawKV(helper.writableDatabase, key, bytes) }
            .onFailure { Log.e(TAG, "saveKV($key) failed", it) }
        Unit
    }

    suspend inline fun <reified T> saveKV(key: String, value: T) {
        val bytes = withContext(Dispatchers.Default) {
            LeverJson.encodeToString(value).toByteArray(Charsets.UTF_8)
        }
        saveRawKV(key, bytes)
    }

    suspend fun loadRawKV(key: String): ByteArray? = withContext(readerDispatcher) {
        runCatching {
            helper.readableDatabase.rawQuery("SELECT payload FROM kv WHERE key = ?", arrayOf(key)).use { c ->
                if (c.moveToFirst()) c.getBlob(0) else null
            }
        }.getOrNull()
    }

    suspend inline fun <reified T> loadKV(key: String): T? {
        val bytes = loadRawKV(key) ?: return null
        return withContext(Dispatchers.Default) {
            runCatching { LeverJson.decodeFromString<T>(bytes.toString(Charsets.UTF_8)) }.getOrNull()
        }
    }

    // MARK: - Run Steps (Lazy Hydration Cache)

    suspend fun saveSteps(deviceId: String, runId: String, steps: List<RunItem>) = withContext(writerDispatcher) {
        runCatching {
            val cv = ContentValues().apply {
                put("device_id", deviceId)
                put("run_id", runId)
                put("payload", LeverJson.encodeToString(steps).toByteArray(Charsets.UTF_8))
            }
            helper.writableDatabase.insertWithOnConflict("run_steps", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
        }
        Unit
    }

    suspend fun loadSteps(deviceId: String, runId: String): List<RunItem>? = withContext(readerDispatcher) {
        runCatching {
            helper.readableDatabase.rawQuery(
                "SELECT payload FROM run_steps WHERE device_id = ? AND run_id = ?",
                arrayOf(deviceId, runId),
            ).use { c ->
                if (c.moveToFirst()) {
                    LeverJson.decodeFromString<List<RunItem>>(c.getBlob(0).toString(Charsets.UTF_8))
                } else null
            }
        }.getOrNull()
    }

    // MARK: - Archive Records & Full-Text Search

    suspend fun upsertRecords(scope: String, records: List<ArchiveRecord>) = withContext(writerDispatcher) {
        if (records.isEmpty()) return@withContext
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            insertRecordsInTx(db, scope, records)
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "upsertRecords($scope) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    suspend fun replaceScopeRecords(scope: String, records: List<ArchiveRecord>) = withContext(writerDispatcher) {
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            db.delete("records", "scope = ?", arrayOf(scope))
            insertRecordsInTx(db, scope, records)
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "replaceScopeRecords($scope) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    suspend fun deleteRecords(scope: String, keys: List<Pair<String, String>>) = withContext(writerDispatcher) {
        if (keys.isEmpty()) return@withContext
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            for ((kind, id) in keys) {
                db.delete("records", "scope = ? AND kind = ? AND id = ?", arrayOf(scope, kind, id))
            }
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "deleteRecords($scope) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    suspend fun deleteDeviceChatCaches(deviceId: String) = withContext(writerDispatcher) {
        if (deviceId.isBlank()) return@withContext
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            db.delete("records", "scope LIKE ?", arrayOf("chat:$deviceId|%"))
            db.delete("run_steps", "device_id = ?", arrayOf(deviceId))
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "deleteDeviceChatCaches($deviceId) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    suspend fun deleteDeviceNotes(deviceId: String) = withContext(writerDispatcher) {
        if (deviceId.isBlank()) return@withContext
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            db.delete("note_docs", "device_id = ?", arrayOf(deviceId))
            db.delete("kv", "key IN (?, ?)", arrayOf("works:$deviceId", "automations:$deviceId"))
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "deleteDeviceNotes($deviceId) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    suspend fun deleteDeviceAll(deviceId: String) = withContext(writerDispatcher) {
        if (deviceId.isBlank()) return@withContext
        val db = helper.writableDatabase
        db.beginTransaction()
        try {
            db.delete("records", "scope = ? OR scope LIKE ?", arrayOf("index:$deviceId", "chat:$deviceId|%"))
            db.delete("run_steps", "device_id = ?", arrayOf(deviceId))
            db.delete("note_docs", "device_id = ?", arrayOf(deviceId))
            db.delete("pending_mutations", "device_id = ?", arrayOf(deviceId))
            db.delete("kv", "key IN (?, ?)", arrayOf("works:$deviceId", "automations:$deviceId"))
            db.setTransactionSuccessful()
        } catch (t: Throwable) {
            Log.e(TAG, "deleteDeviceAll($deviceId) failed", t)
        } finally {
            db.endTransaction()
        }
    }

    // MARK: - Durable Sync Outbox

    suspend fun loadAllSyncMutations(): List<SyncOutboxMutation> = withContext(readerDispatcher) {
        runCatching {
            val out = mutableListOf<SyncOutboxMutation>()
            helper.readableDatabase.rawQuery(
                """
                SELECT id, device_id, entity_key, kind, session_id, sequence, pinned_at,
                       mark_read, state, attempts, last_error, created_at, updated_at
                FROM pending_mutations
                ORDER BY id ASC
                """.trimIndent(),
                null,
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(
                        SyncOutboxMutation(
                            id = c.getLong(0),
                            deviceId = c.getString(1).orEmpty(),
                            entityKey = c.getString(2).orEmpty(),
                            kind = c.getString(3).orEmpty(),
                            sessionId = c.getString(4).orEmpty(),
                            sequence = if (c.isNull(5)) null else c.getLong(5),
                            pinnedAt = if (c.isNull(6)) null else c.getLong(6),
                            markRead = if (c.getInt(7) != 0) true else null,
                            state = c.getString(8).orEmpty().ifEmpty { "pending" },
                            attempts = c.getInt(9),
                            lastError = c.getString(10).orEmpty(),
                            createdAt = c.getDouble(11),
                            updatedAt = c.getDouble(12),
                        ),
                    )
                }
            }
            out
        }.getOrDefault(emptyList())
    }

    suspend fun upsertSyncMutation(mutation: SyncOutboxMutation) = withContext(writerDispatcher) {
        runCatching {
            val db = helper.writableDatabase
            db.beginTransaction()
            try {
                db.delete(
                    "pending_mutations",
                    "device_id = ? AND entity_key = ?",
                    arrayOf(mutation.deviceId, mutation.entityKey),
                )
                val cv = ContentValues().apply {
                    put("id", mutation.id)
                    put("device_id", mutation.deviceId)
                    put("entity_key", mutation.entityKey)
                    put("kind", mutation.kind)
                    put("session_id", mutation.sessionId)
                    if (mutation.sequence != null) put("sequence", mutation.sequence) else putNull("sequence")
                    if (mutation.pinnedAt != null) put("pinned_at", mutation.pinnedAt) else putNull("pinned_at")
                    put("mark_read", if (mutation.markRead == true) 1 else 0)
                    put("state", mutation.state)
                    put("attempts", mutation.attempts)
                    put("last_error", mutation.lastError)
                    put("created_at", mutation.createdAt)
                    put("updated_at", mutation.updatedAt)
                }
                db.insertOrThrow("pending_mutations", null, cv)
                // A superseded clear may still be in transit after it leaves the queue.
                putRawKV(db, "last_issued_mutation_id", LeverJson.encodeToString(mutation.id).toByteArray())
                db.setTransactionSuccessful()
            } finally {
                db.endTransaction()
            }
        }.onFailure { Log.e(TAG, "upsertSyncMutation failed", it) }
        Unit
    }

    suspend fun updateSyncMutationsState(
        deviceId: String,
        ids: List<Long>,
        state: String,
        attemptsDelta: Int = 0,
        lastError: String = "",
    ) = withContext(writerDispatcher) {
        if (ids.isEmpty()) return@withContext
        runCatching {
            val db = helper.writableDatabase
            val nowSec = System.currentTimeMillis() / 1000.0
            db.beginTransaction()
            try {
                for (id in ids) {
                    db.execSQL(
                        "UPDATE pending_mutations SET state = ?, attempts = attempts + ?, last_error = ?, updated_at = ? WHERE device_id = ? AND id = ?",
                        arrayOf<Any>(state, attemptsDelta, lastError, nowSec, deviceId, id),
                    )
                }
                db.setTransactionSuccessful()
            } finally {
                db.endTransaction()
            }
        }.onFailure { Log.e(TAG, "updateSyncMutationsState failed", it) }
        Unit
    }

    suspend fun deleteSyncMutationsThrough(deviceId: String, throughId: Long) = withContext(writerDispatcher) {
        if (throughId <= 0L) return@withContext
        runCatching {
            helper.writableDatabase.delete(
                "pending_mutations",
                "device_id = ? AND id <= ?",
                arrayOf(deviceId, throughId.toString()),
            )
        }
        Unit
    }

    suspend fun deleteSyncMutationsByIds(deviceId: String, ids: List<Long>) = withContext(writerDispatcher) {
        if (ids.isEmpty()) return@withContext
        runCatching {
            val db = helper.writableDatabase
            db.beginTransaction()
            try {
                for (id in ids) {
                    db.delete("pending_mutations", "device_id = ? AND id = ?", arrayOf(deviceId, id.toString()))
                }
                db.setTransactionSuccessful()
            } finally {
                db.endTransaction()
            }
        }
        Unit
    }

    suspend fun deleteDeviceSyncMutations(deviceId: String) = withContext(writerDispatcher) {
        runCatching {
            helper.writableDatabase.delete("pending_mutations", "device_id = ?", arrayOf(deviceId))
        }
        Unit
    }

    private fun insertRecordsInTx(db: SQLiteDatabase, scope: String, records: List<ArchiveRecord>) {
        val now = System.currentTimeMillis() / 1000L
        val isIndexScope = scope.startsWith("index:")
        for (rawRec in records) {
            val rec = if (isIndexScope && rawRec.kind == "session") {
                // Never freeze volatile running/pending status onto disk index rows.
                rawRec.copy(activeStatus = null, pendingCount = null)
            } else {
                rawRec
            }
            val bytes = LeverJson.encodeToString(rec).toByteArray(Charsets.UTF_8)
            val cv = ContentValues().apply {
                put("scope", scope)
                put("kind", rec.kind)
                put("id", rec.id)
                put("session_id", rec.sessionId.orEmpty())
                put("sequence", rec.sequence ?: 0L)
                put("payload", bytes)
                put("updated_at", now)
            }
            val rowId = db.insertWithOnConflict("records", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
            if (rowId > 0) {
                db.delete("record_search", "docid = ?", arrayOf(rowId.toString()))
                val isActiveStreamingRun = rec.kind == "run" && rec.status in setOf("starting", "running")
                if (!isActiveStreamingRun && rec.superseded != true && rec.kind in setOf("agent", "chat", "session", "run")) {
                    val textParts = buildList {
                        rec.title?.let { add(it) }
                        rec.preview?.let { add(it) }
                        rec.text?.let { add(it) }
                        rec.items.orEmpty().forEach { item ->
                            if (item.kind == "text" || item.kind == "user") {
                                item.text?.let { add(it) }
                            }
                        }
                    }
                    val terms = searchTerms(textParts.joinToString(" "))
                    if (terms.isNotBlank()) {
                        val ftsCv = ContentValues().apply {
                            put("docid", rowId)
                            put("terms", terms)
                        }
                        db.insert("record_search", null, ftsCv)
                    }
                }
            }
        }
    }

    suspend fun loadAllRecords(scope: String): List<ArchiveRecord> = withContext(readerDispatcher) {
        runCatching {
            val out = mutableListOf<ArchiveRecord>()
            helper.readableDatabase.rawQuery(
                "SELECT payload FROM records WHERE scope = ? ORDER BY kind, id",
                arrayOf(scope),
            ).use { c ->
                while (c.moveToNext()) {
                    runCatching {
                        LeverJson.decodeFromString<ArchiveRecord>(c.getBlob(0).toString(Charsets.UTF_8))
                    }.getOrNull()?.let { out.add(it) }
                }
            }
            out
        }.getOrDefault(emptyList())
    }

    suspend fun loadChatTailRecords(scope: String, runLimit: Int = 60): List<ArchiveRecord> = withContext(readerDispatcher) {
        runCatching {
            val out = mutableListOf<ArchiveRecord>()
            val db = helper.readableDatabase
            db.rawQuery(
                "SELECT payload FROM records WHERE scope = ? AND kind != 'run' ORDER BY kind, id",
                arrayOf(scope),
            ).use { c ->
                while (c.moveToNext()) {
                    runCatching {
                        LeverJson.decodeFromString<ArchiveRecord>(c.getBlob(0).toString(Charsets.UTF_8))
                    }.getOrNull()?.let { out.add(it) }
                }
            }
            val runs = mutableListOf<ArchiveRecord>()
            db.rawQuery(
                "SELECT payload FROM records WHERE scope = ? AND kind = 'run' ORDER BY sequence DESC, updated_at DESC LIMIT ?",
                arrayOf(scope, runLimit.coerceAtLeast(1).toString()),
            ).use { c ->
                while (c.moveToNext()) {
                    runCatching {
                        LeverJson.decodeFromString<ArchiveRecord>(c.getBlob(0).toString(Charsets.UTF_8))
                    }.getOrNull()?.let { runs.add(it) }
                }
            }
            runs.reverse()
            out.addAll(runs)
            out
        }.getOrDefault(emptyList())
    }

    suspend fun searchRecords(query: String): List<SearchMatch> = withContext(readerDispatcher) {
        val pattern = buildFtsQuery(query) ?: return@withContext emptyList()
        runCatching {
            val out = mutableListOf<SearchMatch>()
            helper.readableDatabase.rawQuery(
                """
                SELECT r.scope, r.payload
                FROM record_search
                JOIN records r ON r.rowid = record_search.docid
                WHERE record_search MATCH ? AND (r.kind != 'run' OR r.scope LIKE 'chat:%')
                ORDER BY CASE WHEN r.kind = 'run' THEN 1 ELSE 0 END, r.sequence DESC, r.updated_at DESC
                LIMIT 300
                """.trimIndent(),
                arrayOf(pattern),
            ).use { c ->
                while (c.moveToNext()) {
                    val scope = c.getString(0)
                    runCatching {
                        LeverJson.decodeFromString<ArchiveRecord>(c.getBlob(1).toString(Charsets.UTF_8))
                    }.getOrNull()?.let { out.add(SearchMatch(scope, it)) }
                }
            }
            out
        }.getOrDefault(emptyList())
    }

    // MARK: - Notes Docs & Full-Text Search

    suspend fun saveNoteDoc(deviceId: String, note: TaskNote, plainText: String, updatedAt: Long = System.currentTimeMillis()) =
        withContext(writerDispatcher) {
            val db = helper.writableDatabase
            db.beginTransaction()
            try {
                val bytes = LeverJson.encodeToString(note).toByteArray(Charsets.UTF_8)
                val cv = ContentValues().apply {
                    put("device_id", deviceId)
                    put("note_id", note.id)
                    put("title", note.title)
                    put("project", note.project.orEmpty())
                    put("state", note.state ?: "active")
                    put("version", note.version)
                    put("updated_at", updatedAt)
                    put("plain_text", plainText)
                    put("payload", bytes)
                }
                val rowId = db.insertWithOnConflict("note_docs", null, cv, SQLiteDatabase.CONFLICT_REPLACE)
                if (rowId > 0) {
                    db.delete("note_search", "docid = ?", arrayOf(rowId.toString()))
                    val terms = searchTerms(listOf(note.title, note.project.orEmpty(), plainText).joinToString(" "))
                    if (terms.isNotBlank()) {
                        val ftsCv = ContentValues().apply {
                            put("docid", rowId)
                            put("terms", terms)
                        }
                        db.insert("note_search", null, ftsCv)
                    }
                }
                db.setTransactionSuccessful()
            } catch (t: Throwable) {
                Log.e(TAG, "saveNoteDoc failed", t)
            } finally {
                db.endTransaction()
            }
        }

    suspend fun loadNoteDoc(deviceId: String, noteId: String): TaskNote? = withContext(readerDispatcher) {
        runCatching {
            helper.readableDatabase.rawQuery(
                "SELECT payload FROM note_docs WHERE device_id = ? AND note_id = ?",
                arrayOf(deviceId, noteId),
            ).use { c ->
                if (c.moveToFirst()) {
                    LeverJson.decodeFromString<TaskNote>(c.getBlob(0).toString(Charsets.UTF_8))
                } else null
            }
        }.getOrNull()
    }

    suspend fun searchNotes(query: String): List<Pair<String, String>> = withContext(readerDispatcher) {
        val pattern = buildFtsQuery(query) ?: return@withContext emptyList()
        runCatching {
            val out = mutableListOf<Pair<String, String>>()
            helper.readableDatabase.rawQuery(
                """
                SELECT n.device_id, n.note_id
                FROM note_search
                JOIN note_docs n ON n.rowid = note_search.docid
                WHERE note_search MATCH ?
                LIMIT 200
                """.trimIndent(),
                arrayOf(pattern),
            ).use { c ->
                while (c.moveToNext()) {
                    out.add(c.getString(0) to c.getString(1))
                }
            }
            out
        }.getOrDefault(emptyList())
    }

    // MARK: - Governance & Cleanup

    suspend fun clearAll() = withContext(writerDispatcher) {
        runCatching {
            val db = helper.writableDatabase
            db.beginTransaction()
            try {
                db.delete("records", null, null)
                db.delete("kv", null, null)
                db.delete("run_steps", null, null)
                db.delete("note_docs", null, null)
                db.delete("pending_mutations", null, null)
                db.setTransactionSuccessful()
            } finally {
                db.endTransaction()
            }
            db.rawQuery("PRAGMA wal_checkpoint(TRUNCATE)", null).use { }
            File(appContext.filesDir, "NoteAssets").deleteRecursively()
        }
        Unit
    }

    companion object {
        private const val TAG = "LeverAppDatabase"
        private const val DB_NAME = "lever_mobile_v2.sqlite"
        private const val DB_VERSION = 4

        private fun isCjkCodePoint(cp: Int): Boolean =
            Character.isIdeographic(cp) ||
                (cp in 0x3040..0x309F) || // Hiragana
                (cp in 0x30A0..0x30FF) || // Katakana
                (cp in 0xAC00..0xD7AF) || // Hangul Syllables
                (cp in 0x1100..0x11FF) || // Hangul Jamo
                (cp in 0x3130..0x318F)    // Hangul Compatibility Jamo

        /** Separate CJK characters so unicode61 matches phrases inside unspaced CJK text. */
        fun searchTerms(text: String): String {
            if (text.isEmpty()) return ""
            val sb = StringBuilder(text.length * 2)
            var i = 0
            while (i < text.length) {
                val cp = text.codePointAt(i)
                if (isCjkCodePoint(cp)) {
                    if (sb.isNotEmpty() && sb[sb.length - 1] != ' ') sb.append(' ')
                    sb.appendCodePoint(cp).append(' ')
                } else {
                    sb.appendCodePoint(cp)
                }
                i += Character.charCount(cp)
            }
            return sb.toString()
        }

        /**
         * Builds an FTS4-compatible MATCH expression:
         * - Latin/digit runs use bare lowercase prefix syntax (`token*`), because
         *   SQLite FTS4 ignores `*` after double-quoted phrases (`"token"*`).
         * - CJK runs emit quoted space-separated character phrases (`"权 限"`).
         */
        fun buildFtsQuery(query: String): String? {
            val rawTokens = query.trim()
                .split(Regex("\\s+"))
                .filter { it.isNotEmpty() }
                .take(12)
            if (rawTokens.isEmpty()) return null

            val clauses = mutableListOf<String>()
            for (raw in rawTokens) {
                val clipped = raw.take(100)
                val wordBuf = StringBuilder()
                val cjkChars = mutableListOf<String>()

                fun flushWord() {
                    if (wordBuf.isEmpty()) return
                    clauses.add("${wordBuf.toString().lowercase()}*")
                    wordBuf.setLength(0)
                }

                fun flushCjk() {
                    if (cjkChars.isEmpty()) return
                    clauses.add("\"${cjkChars.joinToString(" ")}\"")
                    cjkChars.clear()
                }

                var i = 0
                while (i < clipped.length) {
                    val cp = clipped.codePointAt(i)
                    when {
                        isCjkCodePoint(cp) -> {
                            flushWord()
                            cjkChars.add(String(Character.toChars(cp)))
                        }
                        Character.isLetterOrDigit(cp) -> {
                            flushCjk()
                            wordBuf.appendCodePoint(cp)
                        }
                        else -> {
                            flushWord()
                            flushCjk()
                        }
                    }
                    i += Character.charCount(cp)
                }
                flushWord()
                flushCjk()
            }
            val unique = clauses.distinct()
            if (unique.isEmpty()) return null
            return unique.joinToString(" ")
        }
    }
}
