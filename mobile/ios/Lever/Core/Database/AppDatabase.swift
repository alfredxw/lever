import Foundation
import GRDB
import OSLog

/// Submit mutations in store order, including cache invalidations. Reads take WAL
/// snapshots on GRDB's readers after previously submitted writes have committed.
final class AppDatabase: Sendable {
    private final class PendingStreamBuffer: @unchecked Sendable {
        var byScope: [String: [String: ArchiveRecord]] = [:]
        var flushWorkItem: DispatchWorkItem?
    }

    static let shared = AppDatabase()
    private let writer = DispatchQueue(label: "app.lever.mobile.cache-writer", qos: .utility)
    private let pendingStream = PendingStreamBuffer()
    private static let log = Logger(subsystem: "app.lever.mobile", category: "database")

    private static let pool = Result {
        let support = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
        return try open(support: support)
    }

    static func open(support: URL) throws -> DatabasePool {
        let directory = support.appendingPathComponent("LeverDB", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        let pool = try DatabasePool(path: directory.appendingPathComponent("lever_mobile.sqlite").path)
        let legacy = support.appendingPathComponent("LeverCache", isDirectory: true)
        var migrator = DatabaseMigrator()
        migrator.registerMigration("archive-search-v1") { db in
            try db.execute(sql: """
                CREATE TABLE IF NOT EXISTS kv(key TEXT PRIMARY KEY, payload BLOB NOT NULL, updated_at INTEGER NOT NULL);
                CREATE TABLE IF NOT EXISTS records(scope TEXT NOT NULL, kind TEXT NOT NULL, id TEXT NOT NULL,
                    session_id TEXT NOT NULL DEFAULT '', sequence INTEGER NOT NULL DEFAULT 0, payload BLOB NOT NULL,
                    updated_at INTEGER NOT NULL, PRIMARY KEY(scope,kind,id));
                CREATE INDEX IF NOT EXISTS idx_records_scope_sess_seq ON records(scope,session_id,kind,sequence DESC);
                CREATE VIRTUAL TABLE record_search USING fts5(terms, tokenize='unicode61');
                CREATE TRIGGER remove_search AFTER DELETE ON records BEGIN DELETE FROM record_search WHERE rowid=old.rowid; END;
                DELETE FROM kv WHERE key LIKE 'avatar:%';
                """)
            let rows = try Row.fetchCursor(db, sql: "SELECT rowid,payload FROM records")
            while let row = try rows.next() {
                guard let record = try? JSONDecoder().decode(ArchiveRecord.self, from: row["payload"] as Data) else { continue }
                try index(db, record: record, rowID: row["rowid"])
            }
        }
        migrator.registerMigration("separate-run-steps") { db in
            try db.execute(sql: """
                CREATE TABLE run_steps(device_id TEXT NOT NULL, run_id TEXT NOT NULL, payload BLOB NOT NULL,
                    PRIMARY KEY(device_id,run_id)) WITHOUT ROWID;
                INSERT INTO run_steps SELECT substr(parts,1,instr(parts,':')-1),substr(parts,instr(parts,':')+1),payload
                    FROM (SELECT substr(key,11) AS parts,payload FROM kv WHERE key GLOB 'run_steps:*:*');
                DELETE FROM kv WHERE key GLOB 'run_steps:*:*';
                """)
        }
        migrator.registerMigration("works-notes-v1") { db in
            try db.execute(sql: """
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
                );
                CREATE INDEX IF NOT EXISTS idx_note_docs_device_state ON note_docs(device_id, state, updated_at DESC);
                CREATE VIRTUAL TABLE IF NOT EXISTS note_search USING fts5(terms, tokenize='unicode61');
                CREATE TRIGGER IF NOT EXISTS remove_note_search AFTER DELETE ON note_docs BEGIN
                    DELETE FROM note_search WHERE rowid = old.rowid;
                END;
                """)
            let rows = try Row.fetchAll(db, sql: "SELECT key, payload, updated_at FROM kv WHERE key LIKE 'note:%'")
            let decoder = JSONDecoder()
            for row in rows {
                let rawKey: String = row["key"]
                let suffix = String(rawKey.dropFirst(5))
                guard let pipe = suffix.firstIndex(of: "|") else { continue }
                let deviceId = String(suffix[..<pipe])
                let noteId = String(suffix[suffix.index(after: pipe)...])
                guard !deviceId.isEmpty, !noteId.isEmpty else { continue }
                let payload: Data = row["payload"]
                guard let note = try? decoder.decode(TaskNote.self, from: payload) else { continue }
                let plainText = note.plainText
                let updatedAt: Int64 = (row["updated_at"] as Int64? ?? 0) * 1000
                try Self.upsertNoteDocRow(
                    db,
                    device: deviceId,
                    note: note,
                    plainText: plainText,
                    updatedAt: updatedAt,
                    payload: payload
                )
            }
            try db.execute(sql: "DELETE FROM kv WHERE key LIKE 'note:%'")
        }
        migrator.registerMigration("durable-outbox-v1") { db in
            try db.execute(sql: """
                CREATE TABLE IF NOT EXISTS outbox(
                    id TEXT PRIMARY KEY,
                    device_id TEXT NOT NULL,
                    scope_key TEXT NOT NULL,
                    kind TEXT NOT NULL,
                    payload BLOB NOT NULL,
                    state TEXT NOT NULL DEFAULT 'queued',
                    enqueue_started INTEGER NOT NULL DEFAULT 0,
                    attempts INTEGER NOT NULL DEFAULT 0,
                    error TEXT NOT NULL DEFAULT '',
                    created_at REAL NOT NULL,
                    updated_at REAL NOT NULL
                );
                CREATE INDEX IF NOT EXISTS idx_outbox_pending ON outbox(state, created_at ASC);
                """)
        }
        migrator.registerMigration("drop-legacy-outbox-v2") { db in
            try db.execute(sql: """
                DROP INDEX IF EXISTS idx_outbox_pending;
                DROP TABLE IF EXISTS outbox;
                """)
        }
        migrator.registerMigration("records-scope-kind-idx-v1") { db in
            try db.execute(sql: """
                CREATE INDEX IF NOT EXISTS idx_records_scope_kind_sess_seq
                ON records(scope, kind, session_id, sequence DESC);
                """)
        }
        migrator.registerMigration("search-cjk-v2") { db in
            try db.execute(sql: "DELETE FROM record_search")
            let rows = try Row.fetchCursor(db, sql: "SELECT rowid, payload FROM records")
            let decoder = JSONDecoder()
            while let row = try rows.next() {
                guard let record = try? decoder.decode(ArchiveRecord.self, from: row["payload"] as Data) else { continue }
                try index(db, record: record, rowID: row["rowid"])
            }
            try db.execute(sql: "DELETE FROM note_search")
            let noteRows = try Row.fetchCursor(db, sql: "SELECT rowid, title, project, plain_text FROM note_docs")
            while let row = try noteRows.next() {
                let rowID: Int64 = row["rowid"]
                let title: String = row["title"] ?? ""
                let project: String = row["project"] ?? ""
                let plainText: String = row["plain_text"] ?? ""
                let terms = searchTerms([title, project, plainText].joined(separator: " "))
                if !terms.isEmpty {
                    try db.execute(sql: "INSERT INTO note_search(rowid, terms) VALUES(?, ?)", arguments: [rowID, terms])
                }
            }
        }
        migrator.registerMigration("sync-outbox-v1") { db in
            try db.execute(sql: """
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
                );
                CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_mutations_device_entity
                    ON pending_mutations(device_id, entity_key);
                CREATE INDEX IF NOT EXISTS idx_pending_mutations_device_id
                    ON pending_mutations(device_id, id ASC);
                """)
        }
        try migrator.migrate(pool)
        try LegacyCacheMigrator.migrate(legacy, into: pool)
        return pool
    }

    func prepare() async throws {
        try await withCheckedThrowingContinuation { (done: CheckedContinuation<Void, Error>) in
            writer.async(qos: .userInitiated) { done.resume(with: Self.pool.map { _ in () }) }
        }
    }

    private func write(_ work: @escaping @Sendable (Database) throws -> Void) {
        writer.async {
            do { try Self.pool.get().write(work) }
            catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
    }

    private func writeAwait(_ work: @escaping @Sendable (Database) throws -> Void) async {
        await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
            writer.async {
                do { try Self.pool.get().write(work) }
                catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
                continuation.resume()
            }
        }
    }

    private func read<T: Sendable>(
        _ fallback: T,
        qos: DispatchQoS = .utility,
        flushScope: String? = nil,
        _ work: @escaping @Sendable (Database) throws -> T
    ) async -> T {
        await withCheckedContinuation { continuation in
            writer.async(qos: qos) {
                self.flushPendingStreamingOnWriter(scope: flushScope)
                do {
                    try Self.pool.get().asyncRead { result in
                        do { continuation.resume(returning: try work(result.get())) }
                        catch {
                            Self.log.error("Cache read failed: \(error.localizedDescription, privacy: .private)")
                            continuation.resume(returning: fallback)
                        }
                    }
                } catch { continuation.resume(returning: fallback) }
            }
        }
    }

    private func flushPendingStreamingOnWriter(scope onlyScope: String? = nil) {
        if let onlyScope {
            guard let recordsMap = pendingStream.byScope.removeValue(forKey: onlyScope), !recordsMap.isEmpty else { return }
            let records = Array(recordsMap.values)
            do {
                try Self.pool.get().write { db in
                    try Self.insert(db, scope: onlyScope, records: records)
                }
            } catch {
                Self.log.error("Cache flush failed: \(error.localizedDescription, privacy: .private)")
            }
            if pendingStream.byScope.isEmpty {
                pendingStream.flushWorkItem?.cancel()
                pendingStream.flushWorkItem = nil
            }
            return
        }
        pendingStream.flushWorkItem?.cancel()
        pendingStream.flushWorkItem = nil
        guard !pendingStream.byScope.isEmpty else { return }
        let snapshot = pendingStream.byScope
        pendingStream.byScope.removeAll(keepingCapacity: true)
        do {
            try Self.pool.get().write { db in
                for (scope, map) in snapshot where !map.isEmpty {
                    try Self.insert(db, scope: scope, records: Array(map.values))
                }
            }
        } catch {
            Self.log.error("Cache flush failed: \(error.localizedDescription, privacy: .private)")
        }
    }

    func flushPendingWrites() {
        writer.async {
            self.flushPendingStreamingOnWriter()
        }
    }

    func saveKV<T: Encodable & Sendable>(_ value: T, forKey key: String) {
        write { db in try Self.put(db, key: key, data: JSONEncoder().encode(value)) }
    }

    static func put(_ db: Database, key: String, data: Data) throws {
        try db.execute(sql: "INSERT OR REPLACE INTO kv VALUES(?,?,unixepoch())", arguments: [key, data])
    }

    func loadKVAsync<T: Decodable & Sendable>(_ key: String, as type: T.Type) async -> T? {
        await read(nil) { db in
            try Data.fetchOne(db, sql: "SELECT payload FROM kv WHERE key=?", arguments: [key])
                .map { try JSONDecoder().decode(type, from: $0) }
        }
    }

    struct WorkspaceBootstrapSnapshot: Sendable {
        var localReadCursors: [String: Int64] = [:]
        var localClearedCursors: [String: Int64] = [:]
        var localClearedRestoreBase: [String: Int64] = [:]
        var localManualUnreadClears: [String: Int64] = [:]
        var failedSendCommandIds: [String: String] = [:]
        var localTopicPinOverrides: [String: LocalPinOverride] = [:]
        var starredModelsByDevice: [String: [String: [String]]] = [:]
        var providersByDevice: [String: [ProviderCatalog]] = [:]
        var delegationSettingsByDevice: [String: DelegationSettingsSpec] = [:]
        var permissionSettingsByDevice: [String: PermissionSettingsSpec] = [:]
        var usageOverviewByDevice: [String: DeviceUsageOverview] = [:]
        var rememberedSelectionsByAgent: [String: RememberedModelSelection] = [:]
        var rememberedSelectionsBySession: [String: RememberedSessionSelection] = [:]
        var lastExitedChatByAgent: [String: String] = [:]
        var composerDrafts: [String: ComposerDraft] = [:]
        var account: AccountInfo? = nil
        var devices: [DeviceInfo] = []
        var syncCursorByDevice: [String: SyncCursor] = [:]
        var lastAckedMutationIdByDevice: [String: Int64] = [:]
        var lastIssuedMutationId: Int64 = 0
        var pendingSyncMutations: [SyncOutboxMutation] = []
        var cloudStatus: MobileCloudStatus? = nil
        var indexByDevice: [String: [ArchiveRecord]] = [:]
    }

    /// Loads the entire cold-start workspace cache (all KV entries and host index records)
    /// in a single WAL snapshot read instead of 20+ serial hops.
    func loadWorkspaceBootstrapSnapshot() async -> WorkspaceBootstrapSnapshot {
        await withCheckedContinuation { continuation in
            writer.async(qos: .userInitiated) {
                self.flushPendingStreamingOnWriter()
                do {
                    try Self.pool.get().asyncRead { result in
                        do {
                            let db = try result.get()
                            let keys = [
                                "read_cursors",
                                "cleared_cursors",
                                "cleared_restore_base",
                                "manual_unread_clears",
                                "failed_send_command_ids",
                                "pinned_topics",
                                "starred_models",
                                "providers_by_device",
                                "delegation_settings_by_device",
                                "permission_settings_by_device",
                                "usage_overview_by_device",
                                "composer_selections",
                                "composer_session_selections",
                                "last_exited_chat_by_agent",
                                "composer_drafts",
                                "account",
                                "devices",
                                "sync_cursor_by_device",
                                "last_acked_mutation_by_device",
                                "last_issued_mutation_id",
                                "cloud_status_snapshot",
                            ]
                            let placeholders = keys.map { _ in "?" }.joined(separator: ",")
                            let kvRows = try Row.fetchAll(
                                db,
                                sql: "SELECT key, payload FROM kv WHERE key IN (\(placeholders))",
                                arguments: StatementArguments(keys)
                            )
                            var kvMap: [String: Data] = Dictionary(minimumCapacity: kvRows.count)
                            for row in kvRows {
                                if let k = row["key"] as String?, let data = row["payload"] as Data? {
                                    kvMap[k] = data
                                }
                            }
                            let decoder = JSONDecoder()
                            func decode<T: Decodable>(_ key: String, as type: T.Type) -> T? {
                                guard let data = kvMap[key] else { return nil }
                                return try? decoder.decode(type, from: data)
                            }

                            var snap = WorkspaceBootstrapSnapshot()
                            snap.localReadCursors = decode("read_cursors", as: [String: Int64].self) ?? [:]
                            snap.localClearedCursors = decode("cleared_cursors", as: [String: Int64].self) ?? [:]
                            snap.localClearedRestoreBase = decode("cleared_restore_base", as: [String: Int64].self) ?? [:]
                            snap.localManualUnreadClears = decode("manual_unread_clears", as: [String: Int64].self) ?? [:]
                            snap.failedSendCommandIds = decode("failed_send_command_ids", as: [String: String].self) ?? [:]
                            snap.localTopicPinOverrides = decode("pinned_topics", as: [String: LocalPinOverride].self) ?? [:]
                            snap.starredModelsByDevice = decode("starred_models", as: [String: [String: [String]]].self) ?? [:]
                            snap.providersByDevice = decode("providers_by_device", as: [String: [ProviderCatalog]].self) ?? [:]
                            snap.delegationSettingsByDevice = decode("delegation_settings_by_device", as: [String: DelegationSettingsSpec].self) ?? [:]
                            snap.permissionSettingsByDevice = decode("permission_settings_by_device", as: [String: PermissionSettingsSpec].self) ?? [:]
                            snap.usageOverviewByDevice = decode("usage_overview_by_device", as: [String: DeviceUsageOverview].self) ?? [:]
                            snap.rememberedSelectionsByAgent = decode("composer_selections", as: [String: RememberedModelSelection].self) ?? [:]
                            snap.rememberedSelectionsBySession = decode("composer_session_selections", as: [String: RememberedSessionSelection].self) ?? [:]
                            snap.lastExitedChatByAgent = decode("last_exited_chat_by_agent", as: [String: String].self) ?? [:]
                            snap.composerDrafts = decode("composer_drafts", as: [String: ComposerDraft].self) ?? [:]
                            snap.account = decode("account", as: AccountInfo.self)
                            snap.devices = decode("devices", as: [DeviceInfo].self) ?? []
                            snap.syncCursorByDevice = decode("sync_cursor_by_device", as: [String: SyncCursor].self) ?? [:]
                            snap.lastAckedMutationIdByDevice = decode("last_acked_mutation_by_device", as: [String: Int64].self) ?? [:]
                            snap.lastIssuedMutationId = decode("last_issued_mutation_id", as: Int64.self) ?? 0
                            snap.cloudStatus = decode("cloud_status_snapshot", as: MobileCloudStatus.self)
                            let mutRows = try Row.fetchAll(
                                db,
                                sql: """
                                    SELECT id, device_id, entity_key, kind, session_id, sequence, pinned_at,
                                           mark_read, state, attempts, last_error, created_at, updated_at
                                    FROM pending_mutations
                                    ORDER BY id ASC
                                    """
                            )
                            snap.pendingSyncMutations = mutRows.compactMap { row in
                                guard let id = row["id"] as Int64?,
                                      let deviceId = row["device_id"] as String?,
                                      let entityKey = row["entity_key"] as String?,
                                      let kind = row["kind"] as String?,
                                      let sessionId = row["session_id"] as String? else { return nil }
                                let markReadInt: Int = row["mark_read"] ?? 0
                                return SyncOutboxMutation(
                                    id: id,
                                    deviceId: deviceId,
                                    entityKey: entityKey,
                                    kind: kind,
                                    sessionId: sessionId,
                                    sequence: row["sequence"],
                                    pinnedAt: row["pinned_at"],
                                    markRead: markReadInt != 0 ? true : nil,
                                    state: row["state"] ?? "pending",
                                    attempts: row["attempts"] ?? 0,
                                    lastError: row["last_error"] ?? "",
                                    createdAt: row["created_at"] ?? 0,
                                    updatedAt: row["updated_at"] ?? 0
                                )
                            }

                            let hostIds = snap.devices.filter { $0.role != "controller" && !$0.revoked }.map(\.id)
                            if !hostIds.isEmpty {
                                let scopes = hostIds.map { "index:\($0)" }
                                let scopePlaceholders = scopes.map { _ in "?" }.joined(separator: ",")
                                let recRows = try Row.fetchAll(
                                    db,
                                    sql: "SELECT scope, payload FROM records WHERE scope IN (\(scopePlaceholders)) ORDER BY scope, kind, id",
                                    arguments: StatementArguments(scopes)
                                )
                                var byDevice: [String: [ArchiveRecord]] = [:]
                                for row in recRows {
                                    guard let scope = row["scope"] as String?,
                                          scope.hasPrefix("index:"),
                                          let payload = row["payload"] as Data?,
                                          let rec = try? decoder.decode(ArchiveRecord.self, from: payload) else {
                                        continue
                                    }
                                    let devId = String(scope.dropFirst("index:".count))
                                    byDevice[devId, default: []].append(rec)
                                }
                                snap.indexByDevice = byDevice
                            }
                            continuation.resume(returning: snap)
                        } catch {
                            Self.log.error("Bootstrap snapshot read failed: \(error.localizedDescription, privacy: .private)")
                            continuation.resume(returning: WorkspaceBootstrapSnapshot())
                        }
                    }
                } catch {
                    continuation.resume(returning: WorkspaceBootstrapSnapshot())
                }
            }
        }
    }

    func saveSteps(_ steps: [RunItem], device: String, run: String) {
        write { db in
            try db.execute(sql: "INSERT OR REPLACE INTO run_steps VALUES(?,?,?)", arguments: [device, run, try JSONEncoder().encode(steps)])
        }
    }

    func steps(device: String, run: String) async -> [RunItem]? {
        await read(nil) { db in
            try Data.fetchOne(db, sql: "SELECT payload FROM run_steps WHERE device_id=? AND run_id=?", arguments: [device, run])
                .map { try JSONDecoder().decode([RunItem].self, from: $0) }
        }
    }

    func deleteKV(_ key: String) {
        write { db in try db.execute(sql: "DELETE FROM kv WHERE key=?", arguments: [key]) }
    }

    // MARK: - Structured Notes & FTS5 Search

    struct NoteDocIndexRow: Sendable {
        let deviceId: String
        let noteId: String
        let version: String
        let plainText: String
        let updatedAt: Int64
    }

    private static func upsertNoteDocRow(
        _ db: Database,
        device: String,
        note: TaskNote,
        plainText: String,
        updatedAt: Int64,
        payload: Data
    ) throws {
        let rowID = try Int64.fetchOne(db, sql: """
            INSERT INTO note_docs(device_id, note_id, title, project, state, version, updated_at, plain_text, payload)
            VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
            ON CONFLICT(device_id, note_id) DO UPDATE SET
                title = excluded.title,
                project = excluded.project,
                state = excluded.state,
                version = excluded.version,
                updated_at = CASE WHEN excluded.updated_at > 0 THEN excluded.updated_at ELSE note_docs.updated_at END,
                plain_text = excluded.plain_text,
                payload = excluded.payload
            RETURNING rowid
            """, arguments: [
                device,
                note.id,
                note.title,
                note.project ?? "",
                note.state ?? "active",
                note.version,
                updatedAt,
                plainText,
                payload,
            ])
        if let rowID {
            try db.execute(sql: "DELETE FROM note_search WHERE rowid=?", arguments: [rowID])
            let terms = searchTerms([note.title, note.project ?? "", plainText].joined(separator: " "))
            if !terms.isEmpty {
                try db.execute(sql: "INSERT INTO note_search(rowid, terms) VALUES(?, ?)", arguments: [rowID, terms])
            }
        }
    }

    func saveNoteDoc(device: String, note: TaskNote, plainText: String, updatedAt: Int64 = 0) {
        write { db in
            let payload = try JSONEncoder().encode(note)
            try Self.upsertNoteDocRow(db, device: device, note: note, plainText: plainText, updatedAt: updatedAt, payload: payload)
        }
    }

    func loadNoteDoc(device: String, noteId: String) async -> TaskNote? {
        await read(nil) { db in
            if let data = try Data.fetchOne(db, sql: "SELECT payload FROM note_docs WHERE device_id=? AND note_id=?", arguments: [device, noteId]) {
                return try JSONDecoder().decode(TaskNote.self, from: data)
            }
            return nil
        }
    }

    func loadNoteIndexRows(devices: [String]) async -> [NoteDocIndexRow] {
        guard !devices.isEmpty else { return [] }
        return await read([]) { db in
            let placeholders = devices.map { _ in "?" }.joined(separator: ",")
            let rows = try Row.fetchAll(db, sql: """
                SELECT device_id, note_id, version, plain_text, updated_at
                FROM note_docs
                WHERE device_id IN (\(placeholders))
                """, arguments: StatementArguments(devices))
            return rows.map { row in
                NoteDocIndexRow(
                    deviceId: row["device_id"],
                    noteId: row["note_id"],
                    version: row["version"],
                    plainText: row["plain_text"],
                    updatedAt: row["updated_at"]
                )
            }
        }
    }

    func searchNotes(_ query: String, devices: [String]? = nil) async -> [(deviceId: String, noteId: String)] {
        guard let pattern = Self.buildFtsQuery(query) else { return [] }
        return await read([]) { db in
            if let devices, !devices.isEmpty {
                let placeholders = devices.map { _ in "?" }.joined(separator: ",")
                var args: [DatabaseValueConvertible] = [pattern]
                args.append(contentsOf: devices)
                let rows = try Row.fetchAll(db, sql: """
                    SELECT n.device_id, n.note_id
                    FROM note_search
                    JOIN note_docs n ON n.rowid = note_search.rowid
                    WHERE note_search MATCH ? AND n.device_id IN (\(placeholders))
                    ORDER BY rank LIMIT 200
                    """, arguments: StatementArguments(args))
                return rows.map { ($0["device_id"], $0["note_id"]) }
            }
            let rows = try Row.fetchAll(db, sql: """
                SELECT n.device_id, n.note_id
                FROM note_search
                JOIN note_docs n ON n.rowid = note_search.rowid
                WHERE note_search MATCH ?
                ORDER BY rank LIMIT 200
                """, arguments: [pattern])
            return rows.map { ($0["device_id"], $0["note_id"]) }
        }
    }

    func upsertSyncMutation(_ mutation: SyncOutboxMutation) {
        write { db in
            try db.execute(
                sql: "DELETE FROM pending_mutations WHERE device_id=? AND entity_key=?",
                arguments: [mutation.deviceId, mutation.entityKey]
            )
            try db.execute(
                sql: """
                    INSERT INTO pending_mutations(
                        id, device_id, entity_key, kind, session_id, sequence, pinned_at,
                        mark_read, state, attempts, last_error, created_at, updated_at
                    ) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
                    """,
                arguments: [
                    mutation.id,
                    mutation.deviceId,
                    mutation.entityKey,
                    mutation.kind,
                    mutation.sessionId,
                    mutation.sequence,
                    mutation.pinnedAt,
                    mutation.markRead == true ? 1 : 0,
                    mutation.state,
                    mutation.attempts,
                    mutation.lastError,
                    mutation.createdAt,
                    mutation.updatedAt,
                ]
            )
            // A superseded clear may leave the queue before its offline copy arrives.
            // Never recycle its ID on the next launch.
            try Self.put(db, key: "last_issued_mutation_id", data: JSONEncoder().encode(mutation.id))
        }
    }

    func updateSyncMutationsState(deviceId: String, ids: [Int64], state: String, attemptsDelta: Int = 0, lastError: String = "") {
        guard !ids.isEmpty else { return }
        let now = Date().timeIntervalSince1970
        write { db in
            for id in ids {
                try db.execute(
                    sql: """
                        UPDATE pending_mutations
                        SET state=?, attempts=attempts+?, last_error=?, updated_at=?
                        WHERE device_id=? AND id=?
                        """,
                    arguments: [state, attemptsDelta, lastError, now, deviceId, id]
                )
            }
        }
    }

    func deleteSyncMutations(deviceId: String, throughId: Int64) {
        guard throughId > 0 else { return }
        write { db in
            try db.execute(
                sql: "DELETE FROM pending_mutations WHERE device_id=? AND id<=?",
                arguments: [deviceId, throughId]
            )
        }
    }

    func deleteSyncMutations(deviceId: String, ids: [Int64]) {
        guard !ids.isEmpty else { return }
        write { db in
            for id in ids {
                try db.execute(
                    sql: "DELETE FROM pending_mutations WHERE device_id=? AND id=?",
                    arguments: [deviceId, id]
                )
            }
        }
    }

    func deleteSyncMutations(forDevice deviceId: String) {
        write { db in
            try db.execute(sql: "DELETE FROM pending_mutations WHERE device_id=?", arguments: [deviceId])
        }
    }

    static func insert(_ db: Database, scope: String, records: [ArchiveRecord]) throws {
        let encoder = JSONEncoder()
        let isIndexScope = scope.hasPrefix("index:")
        for rawRecord in records {
            var record = rawRecord
            if isIndexScope && record.kind == "session" {
                // Never persist volatile live run status onto disk index rows; cold starts
                // must rely on fresh live overview progress rather than stale "running" badges.
                record.activeStatus = nil
                record.pendingCount = nil
            }
            let rowID = try Int64.fetchOne(db, sql: """
                INSERT INTO records(scope,kind,id,session_id,sequence,payload,updated_at) VALUES(?,?,?,?,?,?,unixepoch())
                ON CONFLICT(scope,kind,id) DO UPDATE SET session_id=excluded.session_id, sequence=excluded.sequence,
                    payload=excluded.payload, updated_at=excluded.updated_at RETURNING rowid
                """, arguments: [scope, record.kind, record.id, record.sessionId ?? "", record.sequence ?? 0, try encoder.encode(record)])
            if let rowID { try index(db, record: record, rowID: rowID) }
        }
    }

    private static func index(_ db: Database, record: ArchiveRecord, rowID: Int64) throws {
        // Avoid O(N^2) FTS5 delete+re-tokenize churn while a run is actively streaming.
        // Full text is indexed immediately once the run pauses, waits for input, completes, or fails.
        if record.kind == "run" && (record.status == "running" || record.status == "starting") {
            return
        }
        try db.execute(sql: "DELETE FROM record_search WHERE rowid=?", arguments: [rowID])
        guard record.superseded != true, ["agent","chat","session","run"].contains(record.kind) else { return }
        let parts = [record.title, record.preview, record.text] + (record.items ?? []).filter { $0.kind == "text" || $0.kind == "user" }.map(\.text)
        let terms = searchTerms(parts.compactMap { $0 }.joined(separator: " "))
        guard !terms.isEmpty else { return }
        try db.execute(sql: "INSERT INTO record_search(rowid,terms) VALUES(?,?)", arguments: [rowID,terms])
    }

    private static func isCjkScalar(_ scalar: UnicodeScalar) -> Bool {
        if scalar.properties.isIdeographic { return true }
        let v = scalar.value
        return (0x3040...0x309F).contains(v) // Hiragana
            || (0x30A0...0x30FF).contains(v) // Katakana
            || (0xAC00...0xD7AF).contains(v) // Hangul Syllables
            || (0x1100...0x11FF).contains(v) // Hangul Jamo
            || (0x3130...0x318F).contains(v) // Hangul Compatibility Jamo
    }

    // unicode61 groups adjacent CJK characters. Separate Han, Kana, and Hangul
    // scalars so FTS5 phrase prefix queries match words inside unspaced text.
    static func searchTerms(_ text: String) -> String {
        var hasCjk = false
        for scalar in text.unicodeScalars where isCjkScalar(scalar) {
            hasCjk = true
            break
        }
        guard hasCjk else { return text }
        var scalars = String.UnicodeScalarView()
        scalars.reserveCapacity(text.utf8.count * 2)
        let space: UnicodeScalar = " "
        var prevSpace = true
        for scalar in text.unicodeScalars {
            if isCjkScalar(scalar) {
                if !prevSpace { scalars.append(space) }
                scalars.append(scalar)
                scalars.append(space)
                prevSpace = true
            } else {
                scalars.append(scalar)
                prevSpace = CharacterSet.whitespacesAndNewlines.contains(scalar)
            }
        }
        return String(scalars).trimmingCharacters(in: .whitespacesAndNewlines)
    }

    static func buildFtsQuery(_ query: String) -> String? {
        let words = query.split(whereSeparator: \.isWhitespace).prefix(12).compactMap { raw -> String? in
            let normalized = searchTerms(String(raw.prefix(100)))
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard !normalized.isEmpty else { return nil }
            let escaped = normalized.replacingOccurrences(of: "\"", with: "\"\"")
            return "\"\(escaped)\"*"
        }
        guard !words.isEmpty else { return nil }
        return words.joined(separator: " AND ")
    }

    struct Match: Sendable { let scope: String; let record: ArchiveRecord }

    func search(_ query: String) async -> [Match] {
        guard let pattern = Self.buildFtsQuery(query) else { return [] }
        return await read([]) { db in
            let rows = try Row.fetchAll(db, sql: """
                SELECT r.scope,r.payload FROM record_search JOIN records r ON r.rowid=record_search.rowid
                WHERE record_search MATCH ? AND (r.kind != 'run' OR r.scope LIKE 'chat:%')
                ORDER BY CASE WHEN r.kind = 'run' THEN 1 ELSE 0 END, r.sequence DESC, r.updated_at DESC LIMIT 300
                """, arguments: [pattern])
            let decoder = JSONDecoder()
            return try rows.map { Match(scope: $0["scope"], record: try decoder.decode(ArchiveRecord.self, from: $0["payload"] as Data)) }
        }
    }

    func upsertRecords(scope: String, records: [ArchiveRecord]) {
        guard !records.isEmpty else { return }
        writer.async {
            if var buffered = self.pendingStream.byScope[scope] {
                for r in records {
                    buffered.removeValue(forKey: "\(r.kind):\(r.id)")
                }
                if buffered.isEmpty {
                    self.pendingStream.byScope.removeValue(forKey: scope)
                } else {
                    self.pendingStream.byScope[scope] = buffered
                }
            }
            do { try Self.pool.get().write { db in try Self.insert(db, scope: scope, records: records) } }
            catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
    }

    /// Coalesces rapid in-flight streaming checkpoint writes (e.g. burst tool updates / 2s checkpoints)
    /// into a single SQLite transaction, while preserving read-your-writes consistency via `read()`.
    func upsertStreamingRecords(scope: String, records: [ArchiveRecord], delay: TimeInterval = 1.8) {
        guard !records.isEmpty else { return }
        writer.async {
            for r in records {
                self.pendingStream.byScope[scope, default: [:]]["\(r.kind):\(r.id)"] = r
            }
            guard self.pendingStream.flushWorkItem == nil else { return }
            let item = DispatchWorkItem { [weak self] in
                self?.flushPendingStreamingOnWriter()
            }
            self.pendingStream.flushWorkItem = item
            self.writer.asyncAfter(deadline: .now() + delay, execute: item)
        }
    }

    func upsertRecordsAwait(scope: String, records: [ArchiveRecord]) async {
        guard !records.isEmpty else { return }
        await writeAwait { db in
            if var buffered = self.pendingStream.byScope[scope] {
                for r in records {
                    buffered.removeValue(forKey: "\(r.kind):\(r.id)")
                }
                if buffered.isEmpty {
                    self.pendingStream.byScope.removeValue(forKey: scope)
                } else {
                    self.pendingStream.byScope[scope] = buffered
                }
            }
            try Self.insert(db, scope: scope, records: records)
        }
    }

    func deleteRecords(scope: String, keys: [(kind: String, id: String)]) {
        guard !keys.isEmpty else { return }
        writer.async {
            if var buffered = self.pendingStream.byScope[scope] {
                for key in keys { buffered.removeValue(forKey: "\(key.kind):\(key.id)") }
                if buffered.isEmpty { self.pendingStream.byScope.removeValue(forKey: scope) }
                else { self.pendingStream.byScope[scope] = buffered }
            }
            do {
                try Self.pool.get().write { db in
                    for key in keys { try db.execute(sql: "DELETE FROM records WHERE scope=? AND kind=? AND id=?", arguments: [scope,key.kind,key.id]) }
                }
            } catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
    }

    /// Incrementally updates a scope by deleting only removed rows and upserting only added/changed rows,
    /// avoiding full-scope DELETE + FTS5 trigger rebuild churn on every index sync.
    func syncScopeRecords(scope: String, changed: [ArchiveRecord], deletedKeys: [(kind: String, id: String)]) {
        guard !changed.isEmpty || !deletedKeys.isEmpty else { return }
        writer.async {
            self.pendingStream.byScope.removeValue(forKey: scope)
            do {
                try Self.pool.get().write { db in
                    for key in deletedKeys {
                        try db.execute(sql: "DELETE FROM records WHERE scope=? AND kind=? AND id=?", arguments: [scope, key.kind, key.id])
                    }
                    if !changed.isEmpty {
                        try Self.insert(db, scope: scope, records: changed)
                    }
                }
            } catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
    }

    func replaceScopeRecords(scope: String, records: [ArchiveRecord]) {
        writer.async {
            self.pendingStream.byScope.removeValue(forKey: scope)
            do {
                try Self.pool.get().write { db in
                    try db.execute(sql: "DELETE FROM records WHERE scope=?", arguments: [scope])
                    try Self.insert(db, scope: scope, records: records)
                }
            } catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
    }

    func deleteScope(_ scope: String) { replaceScopeRecords(scope: scope, records: []) }

    private static func records(_ db: Database, _ sql: String, _ arguments: StatementArguments) throws -> [ArchiveRecord] {
        let decoder = JSONDecoder()
        return try Data.fetchAll(db, sql: sql, arguments: arguments).compactMap { try? decoder.decode(ArchiveRecord.self, from: $0) }
    }

    func loadChatTailRecordsAsync(scope: String, topicId: String?, runLimit: Int) async -> [ArchiveRecord] {
        await read([], qos: .userInitiated, flushScope: scope) { db in
            var result = try Self.records(db, "SELECT payload FROM records WHERE scope=? AND kind!='run'", [scope])
            if let session = topicId ?? result.first(where: { $0.kind == "session" && $0.type == "main" })?.id {
                result += try Self.records(db, "SELECT payload FROM records WHERE scope=? AND kind='run' AND session_id=? ORDER BY sequence DESC LIMIT ?", [scope, session, runLimit])
                if topicId == nil {
                    result += try Self.records(db, """
                        SELECT payload FROM (
                            SELECT payload, sequence, row_number() OVER (PARTITION BY session_id ORDER BY sequence DESC) AS rn
                            FROM records WHERE scope=? AND kind='run' AND session_id!=?
                        ) WHERE rn<=3 ORDER BY sequence DESC LIMIT 180
                        """, [scope, session])
                }
            } else {
                result += try Self.records(db, "SELECT payload FROM records WHERE scope=? AND kind='run' ORDER BY sequence DESC LIMIT ?", [scope, runLimit])
            }
            return result
        }
    }

    func retainDeviceScopes(_ ids: Set<String>) {
        writer.async {
            if !self.pendingStream.byScope.isEmpty {
                self.pendingStream.byScope = self.pendingStream.byScope.filter { scope, _ in
                    ids.contains(where: { scope == "index:\($0)" || scope == "priv:\($0)" || scope.hasPrefix("chat:\($0)|") })
                }
            }
            do {
                try Self.pool.get().write { db in
                    for scope in try String.fetchAll(db, sql: "SELECT DISTINCT scope FROM records")
                    where !ids.contains(where: { scope == "index:\($0)" || scope == "priv:\($0)" || scope.hasPrefix("chat:\($0)|") }) {
                        try db.execute(sql: "DELETE FROM records WHERE scope=?", arguments: [scope])
                    }
                    for device in try String.fetchAll(db, sql: "SELECT DISTINCT device_id FROM run_steps") where !ids.contains(device) {
                        try db.execute(sql: "DELETE FROM run_steps WHERE device_id=?", arguments: [device])
                    }
                    for device in try String.fetchAll(db, sql: "SELECT DISTINCT device_id FROM note_docs") where !ids.contains(device) {
                        try db.execute(sql: "DELETE FROM note_docs WHERE device_id=?", arguments: [device])
                    }
                    for device in try String.fetchAll(db, sql: "SELECT DISTINCT device_id FROM pending_mutations") where !ids.contains(device) {
                        try db.execute(sql: "DELETE FROM pending_mutations WHERE device_id=?", arguments: [device])
                    }
                    for key in try String.fetchAll(db, sql: "SELECT key FROM kv")
                    where ((key.hasPrefix("index_cursor:") || key.hasPrefix("chat_cursor:") || key.hasPrefix("works:") || key.hasPrefix("automations:") || key.hasPrefix("handover:")) &&
                        !ids.contains(where: {
                            key == "index_cursor:\($0)" ||
                            key.hasPrefix("chat_cursor:\($0)|") ||
                            key == "works:\($0)" ||
                            key == "automations:\($0)" ||
                            key.hasPrefix("handover:\($0)|")
                        })) {
                        try db.execute(sql: "DELETE FROM kv WHERE key=?", arguments: [key])
                    }
                }
            } catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
        checkpoint()
    }

    func clearAll() {
        writer.async {
            self.pendingStream.flushWorkItem?.cancel()
            self.pendingStream.flushWorkItem = nil
            self.pendingStream.byScope.removeAll(keepingCapacity: false)
            do {
                try Self.pool.get().write { db in
                    try db.execute(sql: "DELETE FROM records; DELETE FROM kv; DELETE FROM run_steps; DELETE FROM note_docs; DELETE FROM pending_mutations")
                    let support = try FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: false)
                    let legacy = support.appendingPathComponent("LeverCache", isDirectory: true)
                    if FileManager.default.fileExists(atPath: legacy.path) { try? FileManager.default.removeItem(at: legacy) }
                }
            } catch { Self.log.error("Cache write failed: \(error.localizedDescription, privacy: .private)") }
        }
        checkpoint()
    }

    private func checkpoint() {
        writer.async {
            do { try Self.pool.get().writeWithoutTransaction { try $0.execute(sql: "PRAGMA wal_checkpoint(TRUNCATE)") } }
            catch { Self.log.error("Cache checkpoint failed: \(error.localizedDescription, privacy: .private)") }
        }
    }
}
