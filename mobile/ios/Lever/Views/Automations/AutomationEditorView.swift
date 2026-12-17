import Observation
import SwiftUI

enum AutomationFrequency: String, CaseIterable, Identifiable {
    case daily
    case weekdays
    case weekly
    case monthly
    case interval
    case once

    var id: String { rawValue }

    var label: String {
        switch self {
        case .daily: L("每天", "Daily")
        case .weekdays: L("工作日", "Weekdays")
        case .weekly: L("指定星期", "Weekly")
        case .monthly: L("每月", "Monthly")
        case .interval: L("固定间隔", "Interval")
        case .once: L("仅一次", "Once")
        }
    }
}

enum AutomationConfigSectionID: String, Hashable {
    case prompt
    case targets
    case trigger
    case output
}

/// Shared draft model for creating or inline-editing an `Automation`, preserving 1:1 wire compatibility with Desktop.
@Observable
@MainActor
final class AutomationFormModel {
    var targetDevice: String = ""
    var name: String = ""
    var prompt: String = ""
    var targets: [AutomationTarget] = []

    var triggerKind: String = "schedule" // "schedule" | "event"
    var frequency: AutomationFrequency = .daily
    var date: Date = .now
    var time: Date = Calendar.current.date(bySettingHour: 9, minute: 0, second: 0, of: .now) ?? .now
    var timezone: String = TimeZone.current.identifier
    var weekdays: Set<Int> = [1, 3, 5]
    var dayOfMonth: Int = 1
    var intervalMinutes: Int = 60
    var afterFinish: Bool = false
    var expiresAt: Int64? = nil
    var preRunCommand: String = ""
    var preRunTimeoutSeconds: Int = 30

    private var initialAfterFinish: Bool? = nil
    private var initialPreRunHook: AutomationPreRunHook? = nil

    var sourceKey: String = "webhook"
    var sourceFields: [String: String] = [:]
    var batchSize: Int = 1

    var destinationMode: String = "topic" // "topic" | "chat" | "newChat" | "session"
    var boundSessionId: String? = nil
    var boundChatId: String? = nil
    var isChannelSession: Bool = false
    var deliverToChannel: Bool = false
    var deliveryMode: String = "deliver" // "deliver" | "audit" | "propose" | "curate"
    var notifyPolicy: String = "always" // "always" | "actionable" | "silent"
    var workItem: Bool = true
    var memoryEnabled: Bool = true
    var memoryTouched: Bool = false
    var memoryReview: String? = nil
    var sessionBound: Bool? = nil

    var supportsMemory: Bool {
        sessionBound != true && (memoryReview ?? "").isEmpty
    }

    private var initialSourceKey: String = "webhook"
    private var initialSourceConfig: [String: String] = [:]
    private var savedSecretIds: Set<String> = []

    private static let dayFormat: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "yyyy-MM-dd"
        f.locale = Locale(identifier: "en_US_POSIX")
        return f
    }()

    private static let timeFormat: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        f.locale = Locale(identifier: "en_US_POSIX")
        return f
    }()

    func load(deviceId: String, plan: Automation?, works: WorksStore) {
        targetDevice = deviceId
        guard let plan else {
            if let first = works.agents(on: deviceId).first {
                targets = [AutomationTarget(id: UUID().uuidString.lowercased(), agentId: first.id, enabled: true)]
            } else {
                targets = []
            }
            workItem = false
            memoryEnabled = true
            memoryTouched = false
            memoryReview = nil
            sessionBound = nil
            boundSessionId = nil
            boundChatId = nil
            isChannelSession = false
            deliverToChannel = false
            afterFinish = false
            initialAfterFinish = nil
            expiresAt = nil
            preRunCommand = ""
            preRunTimeoutSeconds = 30
            initialPreRunHook = nil
            return
        }

        name = plan.name
        prompt = plan.prompt
        targets = plan.effectiveTargets.map { t in
            var copy = t
            if copy.id == "primary" || copy.id.isEmpty {
                copy.id = UUID().uuidString.lowercased()
            }
            return copy
        }

        triggerKind = plan.trigger.kind
        let isMessageAssistant = plan.preRunHook?.effectiveKind == "larkx_assistant"
        let s = plan.trigger.schedule
        if let tz = s?.timezone, !tz.isEmpty { timezone = tz }
        if let minutes = s?.intervalMinutes, minutes > 0 {
            frequency = .interval
            intervalMinutes = minutes
        } else if isMessageAssistant && s == nil {
            frequency = .interval
            intervalMinutes = 30
        } else if let day = s?.date, !day.isEmpty {
            frequency = .once
            date = Self.dayFormat.date(from: day) ?? .now
        } else if let dom = s?.dayOfMonth, dom > 0 {
            frequency = .monthly
            dayOfMonth = dom
        } else if let days = s?.weekdays, !days.isEmpty {
            weekdays = Set(days)
            frequency = Set(days) == [1, 2, 3, 4, 5] ? .weekdays : .weekly
        } else {
            frequency = .daily
        }
        if let t = s?.time, let parsed = Self.timeFormat.date(from: t) {
            time = parsed
        }
        initialAfterFinish = s?.afterFinish
        afterFinish = s?.afterFinish == true
        expiresAt = s?.expiresAt
        initialPreRunHook = plan.preRunHook
        preRunCommand = plan.preRunHook?.trimmedCommand ?? ""
        preRunTimeoutSeconds = max(1, plan.preRunHook?.timeoutSeconds ?? 30)

        if let src = plan.trigger.source {
            let key = "\(src.pluginId)/\(src.contributionId)"
            sourceKey = key
            initialSourceKey = key
            initialSourceConfig = src.config ?? [:]
            sourceFields = src.config ?? [:]
        } else if isMessageAssistant && triggerKind == "schedule" {
            sourceKey = "lever.larkx/messages"
            initialSourceKey = sourceKey
            sourceFields = ["triggers": "mention,dm", "quietSeconds": "45", "ignoreMineOnly": "true"]
            initialSourceConfig = sourceFields
        } else {
            sourceKey = "webhook"
            initialSourceKey = "webhook"
            initialSourceConfig = [:]
            sourceFields = [:]
        }
        savedSecretIds = Set(plan.sourceSecrets ?? [])
        batchSize = max(1, plan.trigger.batchSize ?? 1)

        destinationMode = plan.destination.mode
        boundSessionId = plan.destination.sessionId
        boundChatId = plan.destination.chatId
        let boundChat = plan.destination.chatId.flatMap { cid in
            works.store.mergedIndex(for: deviceId).first(where: { $0.id == cid })
        }
        isChannelSession = (plan.sessionBound == true || plan.destination.mode == "session")
            && ((boundChat?.channel?.isEmpty == false) || plan.deliverToChannel == true)
        deliverToChannel = plan.deliverToChannel == true
        deliveryMode = works.deliveryMode(of: plan)
        notifyPolicy = works.notifyPolicy(of: plan)
        workItem = plan.workItem ?? true
        memoryReview = plan.memoryReview
        sessionBound = plan.sessionBound
        memoryEnabled = plan.isMemoryEnabled
        memoryTouched = true
    }

    func hasSavedSecret(for fieldId: String) -> Bool {
        sourceKey == initialSourceKey && savedSecretIds.contains(fieldId) && (sourceFields[fieldId] ?? "").isEmpty
    }

    func canSave(eventTypes: [AutomationEventType]) -> Bool {
        guard !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              !prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              !targets.filter({ $0.enabled != false && !$0.agentId.isEmpty }).isEmpty else {
            return false
        }
        if triggerKind == "event" && sourceKey != "webhook" {
            guard let source = eventTypes.first(where: { "\($0.pluginId)/\($0.contribution.id)" == sourceKey }) else {
                return false
            }
            for field in source.contribution.fields where field.required == true {
                let raw = (sourceFields[field.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                let def = (field.default ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                if raw.isEmpty && def.isEmpty && !hasSavedSecret(for: field.id) {
                    return false
                }
            }
        }
        return true
    }

    var schedulePreview: String {
        if triggerKind == "event" {
            return batchSize > 1
                ? L("每累计 \(batchSize) 条事件运行一轮", "Run every \(batchSize) events")
                : L("收到事件立即运行", "Run on every event")
        }
        if frequency == .interval {
            let base: String
            if intervalMinutes % 60 == 0 {
                let hours = intervalMinutes / 60
                base = hours == 1
                    ? L("每 1 小时运行", "Every hour")
                    : L("每 \(hours) 小时运行", "Every \(hours) hours")
            } else {
                base = intervalMinutes == 1
                    ? L("每 1 分钟运行", "Every minute")
                    : L("每 \(intervalMinutes) 分钟运行", "Every \(intervalMinutes) min")
            }
            return afterFinish ? L("\(base)（完成后计时）", "\(base) (after finish)") : base
        }
        let timeStr = Self.timeFormat.string(from: time)
        let tzSuffix = timezone != TimeZone.current.identifier ? " (\(timezone))" : ""
        switch frequency {
        case .daily:
            return L("每天 \(timeStr)\(tzSuffix)", "Daily at \(timeStr)\(tzSuffix)")
        case .weekdays:
            return L("周一至周五 \(timeStr)\(tzSuffix)", "Weekdays at \(timeStr)\(tzSuffix)")
        case .weekly:
            let names = [
                L("日", "Sun"), L("一", "Mon"), L("二", "Tue"), L("三", "Wed"),
                L("四", "Thu"), L("五", "Fri"), L("六", "Sat"),
            ]
            let ordered = [1, 2, 3, 4, 5, 6, 0].filter { weekdays.contains($0) }.map { names[$0] }
            let joined = ordered.joined(separator: L("、", ", "))
            return L("每周\(joined) \(timeStr)\(tzSuffix)", "\(joined) at \(timeStr)\(tzSuffix)")
        case .monthly:
            return L("每月 \(dayOfMonth) 日 \(timeStr)\(tzSuffix)", "Day \(dayOfMonth) monthly at \(timeStr)\(tzSuffix)")
        case .once:
            return "\(Self.dayFormat.string(from: date)) \(timeStr)\(tzSuffix)"
        case .interval:
            return ""
        }
    }

    func buildInput(eventTypes: [AutomationEventType]) -> AutomationInput {
        let trigger: AutomationTrigger
        if triggerKind == "schedule" {
            var s = AutomationSchedule()
            if frequency == .interval {
                s.intervalMinutes = intervalMinutes
                if afterFinish {
                    s.afterFinish = true
                } else if initialAfterFinish == false {
                    s.afterFinish = false
                }
            } else {
                s.time = Self.timeFormat.string(from: time)
                s.timezone = timezone
                switch frequency {
                case .once:
                    s.date = Self.dayFormat.string(from: date)
                case .weekdays:
                    s.weekdays = [1, 2, 3, 4, 5]
                case .weekly:
                    s.weekdays = [1, 2, 3, 4, 5, 6, 0].filter { weekdays.contains($0) }
                case .monthly:
                    s.dayOfMonth = dayOfMonth
                case .daily, .interval:
                    break
                }
            }
            s.expiresAt = expiresAt
            trigger = AutomationTrigger(kind: "schedule", schedule: s)
        } else {
            let matchedSource = eventTypes.first { "\($0.pluginId)/\($0.contribution.id)" == sourceKey }
            var mergedFields = sourceFields
            if let matchedSource, sourceKey == initialSourceKey {
                for f in matchedSource.contribution.fields where f.kind == "secret" {
                    if (mergedFields[f.id] ?? "").isEmpty, let old = initialSourceConfig[f.id] {
                        mergedFields[f.id] = old
                    }
                }
            }
            trigger = AutomationTrigger(
                kind: "event",
                schedule: nil,
                batchSize: max(1, min(50, batchSize)),
                source: matchedSource.map {
                    AutomationEventSource(pluginId: $0.pluginId, contributionId: $0.contribution.id, config: mergedFields)
                }
            )
        }

        let isNewChat = destinationMode == "newChat"
        let cleanedTargets: [AutomationTarget] = targets.map { t in
            var copy = t
            copy.selection = t.selection?.cleaned
            if isNewChat || targets.count > 1 { copy.chatId = nil }
            if let p = copy.prompt?.trimmingCharacters(in: .whitespacesAndNewlines), !p.isEmpty {
                copy.prompt = p
            } else {
                copy.prompt = nil
            }
            return copy
        }

        var destination = AutomationDestination(mode: destinationMode)
        if destinationMode == "session" {
            destination.sessionId = boundSessionId
            destination.chatId = boundChatId
        }
        var topSelection: AutomationSelection? = nil
        var finalTargets: [AutomationTarget]? = nil

        if cleanedTargets.count == 1, cleanedTargets[0].prompt == nil, cleanedTargets[0].enabled != false {
            let primary = cleanedTargets[0]
            destination.agentId = primary.agentId
            destination.workingCopyId = primary.workingCopyId
            if destinationMode != "session" {
                destination.chatId = isNewChat ? nil : primary.chatId
            }
            topSelection = primary.selection
        } else {
            finalTargets = cleanedTargets
            destination.agentId = cleanedTargets.first(where: { $0.enabled != false })?.agentId ?? cleanedTargets.first?.agentId
        }

        let resolvedPreRunHook: AutomationPreRunHook? = {
            if initialPreRunHook?.effectiveKind == "larkx_assistant" { return initialPreRunHook }
            if initialPreRunHook?.effectiveKind == "larkx_digest" {
                return trigger.kind == "schedule" ? initialPreRunHook : nil
            }
            let trimmed = preRunCommand.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty { return nil }
            if let initial = initialPreRunHook,
               initial.trimmedCommand == trimmed,
               (initial.timeoutSeconds ?? 30) == preRunTimeoutSeconds {
                return initial
            }
            return AutomationPreRunHook(
                kind: initialPreRunHook?.kind ?? "shell",
                command: trimmed,
                timeoutSeconds: preRunTimeoutSeconds
            )
        }()

        return AutomationInput(
            name: String(name.trimmingCharacters(in: .whitespacesAndNewlines).prefix(80)),
            prompt: prompt.trimmingCharacters(in: .whitespacesAndNewlines),
            trigger: trigger,
            destination: destination,
            selection: topSelection,
            targets: finalTargets,
            preRunHook: resolvedPreRunHook,
            notifyPolicy: notifyPolicy,
            deliveryMode: deliveryMode,
            memoryReview: memoryReview,
            memoryEnabled: supportsMemory ? memoryEnabled : false,
            sessionBound: sessionBound,
            deliverToChannel: isChannelSession ? deliverToChannel : nil,
            workItem: workItem,
            quiet: notifyPolicy == "silent"
        )
    }
}

// MARK: - Modal Sheet Wrapper for Creating / Editing an Automation

struct AutomationEditor: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let plan: Automation?
    var onCreated: ((PlanRoute) -> Void)? = nil
    @Environment(\.dismiss) private var dismiss

    @State private var form = AutomationFormModel()
    @State private var saving = false
    @State private var error: String?

    private var adminDevices: [DeviceInfo] {
        works.devices.filter { works.isAdmin($0.id) && works.isOnline($0.id) }
    }
    private var eventTypes: [AutomationEventType] {
        works.automations[form.targetDevice]?.eventTypes ?? []
    }
    private var isValid: Bool {
        form.canSave(eventTypes: eventTypes) && !saving
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    if plan == nil && adminDevices.count > 1 {
                        DeviceFilterStrip(
                            hosts: adminDevices,
                            selectedDeviceId: Binding(
                                get: { form.targetDevice },
                                set: { nextDev in
                                    guard let nextDev, nextDev != form.targetDevice else { return }
                                    form.targetDevice = nextDev
                                    if let first = works.agents(on: nextDev).first {
                                        form.targets = [AutomationTarget(id: UUID().uuidString.lowercased(), agentId: first.id, enabled: true)]
                                    } else {
                                        form.targets = []
                                    }
                                }
                            )
                        )
                    }

                    AutomationConfigSectionsView(works: works, form: form)

                    if let error {
                        Text(error)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 36)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .floatingBottomBar {
                LiquidGlassGroup(spacing: 10) {
                    LiquidGlassProminentButton(
                        title: plan == nil ? L("创建自动化计划", "Create Automation") : L("保存规则修改", "Save Changes"),
                        systemImage: "checkmark",
                        size: .md,
                        isLoading: saving,
                        fullWidth: true
                    ) {
                        submit()
                    }
                    .disabled(!isValid)
                    .opacity(isValid ? 1 : 0.45)
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                    .padding(.bottom, 10)
                }
            }
            .navigationTitle(plan == nil ? L("新建自动化", "New Automation") : L("编辑自动化", "Edit Automation"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .onAppear {
                form.load(deviceId: deviceId, plan: plan, works: works)
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }

    private func submit() {
        let input = form.buildInput(eventTypes: eventTypes)
        saving = true
        error = nil
        Task {
            do {
                let saved = try await works.savePlan(form.targetDevice, id: plan?.id, input)
                works.store.showBanner(plan == nil ? L("已创建自动化计划", "Automation created") : L("已保存自动化配置", "Automation saved"))
                dismiss()
                if plan == nil {
                    onCreated?(PlanRoute(deviceId: form.targetDevice, planId: saved.id))
                }
            } catch {
                self.error = error.localizedDescription
            }
            saving = false
        }
    }
}

// MARK: - Shared 4-Section Structured Configurator (Used in Both Sheet & Inline Plan Config Tab)

struct AutomationConfigSectionsView: View {
    @Bindable var works: WorksStore
    @Bindable var form: AutomationFormModel

    @State private var showingFullPromptEditor = false
    @State private var showingTimezonePicker = false
    @State private var expandedPromptTargetIds: Set<String> = []

    private var eventTypes: [AutomationEventType] {
        works.automations[form.targetDevice]?.eventTypes ?? []
    }
    private var selectedEventSource: AutomationEventType? {
        eventTypes.first { "\($0.pluginId)/\($0.contribution.id)" == form.sourceKey }
    }
    private var agentsOnDevice: [ArchiveRecord] {
        works.store.mergedIndex(for: form.targetDevice).filter { $0.kind == "agent" }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 20) {
            basicsSection
                .id(AutomationConfigSectionID.prompt)

            targetsSection
                .id(AutomationConfigSectionID.targets)

            triggerSection
                .id(AutomationConfigSectionID.trigger)

            outputSection
                .id(AutomationConfigSectionID.output)
        }
        .sheet(isPresented: $showingFullPromptEditor) {
            FullScreenInstructionsEditorView(
                agentName: form.name.isEmpty ? L("自动化指令", "Automation Prompt") : form.name,
                instructions: $form.prompt
            )
        }
        .sheet(isPresented: $showingTimezonePicker) {
            SearchableTimezoneSheet(selectedTimezone: $form.timezone)
        }
    }

    // MARK: 1. Basics & Prompt

    private var basicsSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack {
                WorkbenchSectionHeader(title: L("基础与执行指令", "Basics & Prompt"))
                Spacer()
                LiquidGlassCapsuleButton(title: L("全屏编辑", "Full Screen"), systemImage: "arrow.up.left.and.arrow.down.right", size: .xs) {
                    showingFullPromptEditor = true
                }
            }

            WorkbenchCard(padding: 0) {
                VStack(spacing: 0) {
                    TextField(L("计划名称（如：每日早报审查、PR 自动巡检）", "Automation name (e.g. Daily Digest, PR Audit)"), text: $form.name)
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 13)

                    Divider().overlay(LeverTheme.hairline).padding(.leading, 14)

                    TextField(
                        form.targets.count > 1 ? L("通用执行指令（所有执行目标共享）…", "Shared instructions for all targets…") : L("希望 Agent 定期或收到事件后做什么？", "What should the Agent do when triggered?"),
                        text: $form.prompt,
                        axis: .vertical
                    )
                    .font(.system(size: 14.5))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(5...12)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
                }
            }
        }
    }

    // MARK: 2. Unified Targets & Runtime

    private var targetsSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            WorkbenchSectionHeader(
                title: form.targets.count > 1 ? L("执行目标（\(form.targets.count) 个范围并行）", "Targets (\(form.targets.count) parallel scopes)") : L("执行对象与运行时", "Target & Runtime"),
                subtitle: form.targets.count > 1 ? L("各自独立运行，统一汇入运行流", "Runs independently into one feed") : nil
            )

            if agentsOnDevice.isEmpty {
                WorkbenchCard {
                    Text(L("当前设备尚无可用 Agent，请先在「聊天」页创建一个 Agent。", "No Agents available on this device. Create one in Chats first."))
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            } else {
                ForEach($form.targets) { $target in
                    targetCard(target: $target)
                }

                LiquidGlassCapsuleButton(
                    title: form.targets.isEmpty ? L("添加执行 Agent", "Add Agent") : L("添加并行 Agent / 范围", "Add Agent / Scope"),
                    systemImage: "plus",
                    size: .sm
                ) {
                    let existingAgentIds = Set(form.targets.map(\.agentId))
                    let nextAgent = agentsOnDevice.first(where: { !existingAgentIds.contains($0.id) }) ?? agentsOnDevice.first
                    if let nextAgent {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            form.targets.append(
                                AutomationTarget(id: UUID().uuidString.lowercased(), agentId: nextAgent.id, enabled: true)
                            )
                        }
                    }
                }
            }
        }
    }

    private func targetCard(target: Binding<AutomationTarget>) -> some View {
        let currentTarget = target.wrappedValue
        let agentRec = works.agentRecord(form.targetDevice, currentTarget.agentId)
        let copies = works.workingCopies(form.targetDevice, currentTarget.agentId)
        let chats = works.chats(form.targetDevice, currentTarget.agentId)
        let isMulti = form.targets.count > 1
        let isEnabled = currentTarget.enabled != false
        let showExtraPrompt = isMulti && (expandedPromptTargetIds.contains(currentTarget.id) || (currentTarget.prompt?.isEmpty == false))

        return WorkbenchCard(padding: 13) {
            VStack(alignment: .leading, spacing: 12) {
                // Agent Header Row
                HStack(spacing: 10) {
                    Menu {
                        ForEach(agentsOnDevice) { candidate in
                            Button {
                                target.wrappedValue.agentId = candidate.id
                                target.wrappedValue.workingCopyId = nil
                                target.wrappedValue.chatId = nil
                                target.wrappedValue.selection = nil
                            } label: {
                                HStack {
                                    Text(candidate.title ?? "Agent")
                                    if candidate.id == currentTarget.agentId {
                                        Image(systemName: "checkmark")
                                    }
                                }
                            }
                        }
                    } label: {
                        HStack(spacing: 9) {
                            AgentAvatarView(
                                name: agentRec?.title ?? "AG",
                                avatar: agentRec?.avatar,
                                avatarSpec: agentRec?.avatarSpec,
                                deviceId: form.targetDevice,
                                store: works.store,
                                seed: currentTarget.agentId,
                                size: 34
                            )
                            VStack(alignment: .leading, spacing: 1.5) {
                                HStack(spacing: 4) {
                                    Text(agentRec?.title ?? L("选择 Agent", "Select Agent"))
                                        .font(.system(size: 15, weight: .semibold))
                                        .foregroundStyle(isEnabled ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    Image(systemName: "chevron.up.chevron.down")
                                        .font(.system(size: 10, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                Text(workingCopyLabel(for: currentTarget, copies: copies))
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }
                    .buttonStyle(.plain)

                    Spacer()

                    if isMulti {
                        Toggle("", isOn: Binding(
                            get: { target.wrappedValue.enabled ?? true },
                            set: { target.wrappedValue.enabled = $0 }
                        ))
                        .labelsHidden()
                        .tint(LeverTheme.switchTint)
                        .scaleEffect(0.88)

                        Button {
                            Haptics.light()
                            withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                                form.targets.removeAll { $0.id == currentTarget.id }
                            }
                        } label: {
                            Image(systemName: "trash")
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.unreadRed)
                                .frame(width: 30, height: 30)
                                .background(LeverTheme.surfaceInset, in: Circle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("移除执行目标", "Remove target"))
                    }
                }

                if isEnabled {
                    // Working Directory Capsules
                    if !copies.isEmpty {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 6) {
                                miniPill(L("默认目录", "Default Dir"), active: (currentTarget.workingCopyId ?? "").isEmpty) {
                                    target.wrappedValue.workingCopyId = nil
                                }
                                ForEach(copies) { copy in
                                    miniPill(copy.name, active: currentTarget.workingCopyId == copy.id) {
                                        target.wrappedValue.workingCopyId = copy.id
                                    }
                                }
                            }
                        }
                    }

                    // Existing vs Dedicated Chat (Single Target & non-newChat)
                    if !isMulti && form.destinationMode != "newChat" && !chats.isEmpty {
                        HStack {
                            Text(L("投递对话", "Destination Chat"))
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            Menu {
                                Button {
                                    target.wrappedValue.chatId = nil
                                } label: {
                                    HStack {
                                        Text(L("自动创建专属对话", "Auto-create Dedicated Chat"))
                                        if (currentTarget.chatId ?? "").isEmpty { Image(systemName: "checkmark") }
                                    }
                                }
                                Divider()
                                ForEach(chats, id: \.id) { chat in
                                    Button {
                                        target.wrappedValue.chatId = chat.id
                                    } label: {
                                        HStack {
                                            Text(chat.title)
                                            if currentTarget.chatId == chat.id { Image(systemName: "checkmark") }
                                        }
                                    }
                                }
                            } label: {
                                HStack(spacing: 4) {
                                    let currentChatTitle = chats.first(where: { $0.id == currentTarget.chatId })?.title ?? L("专属对话", "Dedicated Chat")
                                    Text(currentChatTitle)
                                        .font(.system(size: 12.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    Image(systemName: "chevron.up.chevron.down")
                                        .font(.system(size: 9.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                            }
                        }
                    }

                    // Model / Effort / Speed / Permission Override
                    WorkbenchRuntimeOverrideCard(
                        works: works,
                        deviceId: form.targetDevice,
                        agentId: currentTarget.agentId,
                        warnOnAskPermission: true,
                        selection: Binding(
                            get: { target.wrappedValue.selection ?? AutomationSelection() },
                            set: { target.wrappedValue.selection = $0.cleaned }
                        )
                    )

                    if isMulti {
                        if showExtraPrompt {
                            TextField(
                                L("该目标的专属补充说明（可选，留空继承主指令）", "Target-specific instructions (optional; inherits main prompt)"),
                                text: Binding(
                                    get: { target.wrappedValue.prompt ?? "" },
                                    set: { target.wrappedValue.prompt = $0.isEmpty ? nil : $0 }
                                ),
                                axis: .vertical
                            )
                            .font(.system(size: 13.5))
                            .lineLimit(2...6)
                            .padding(10)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        } else {
                            Button {
                                Haptics.light()
                                expandedPromptTargetIds.insert(currentTarget.id)
                            } label: {
                                Label(L("添加此目标专属指令", "Add Target Instructions"), systemImage: "plus.bubble")
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
        }
    }

    private func workingCopyLabel(for target: AutomationTarget, copies: [DirectoryGroup]) -> String {
        if let wc = target.workingCopyId, !wc.isEmpty {
            return copies.first(where: { $0.id == wc })?.name ?? wc
        }
        return L("默认工作目录", "Default working directory")
    }

    private func miniPill(_ label: String, active: Bool, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.light()
            action()
        } label: {
            Text(label)
                .font(.system(size: 12, weight: active ? .semibold : .medium))
                .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                .padding(.horizontal, 10)
                .frame(height: 28)
                .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
        }
        .buttonStyle(.plain)
    }

    // MARK: 3. Trigger (Touch-First Schedule & Event Controls)

    private var triggerSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            WorkbenchSectionHeader(title: L("触发方式", "Trigger"), subtitle: form.schedulePreview)

            WorkbenchCard(padding: 13) {
                VStack(alignment: .leading, spacing: 14) {
                    MonochromeSegmentedControl(
                        options: [("schedule", L("定时触发", "Schedule")), ("event", L("事件 / Webhook", "Event / Webhook"))],
                        selection: $form.triggerKind
                    )

                    if form.triggerKind == "schedule" {
                        scheduleControls
                    } else {
                        eventControls
                    }

                    if form.sessionBound == true || !form.preRunCommand.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                        Divider().overlay(LeverTheme.hairline)

                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 6) {
                                Image(systemName: "terminal")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text(L("前置检查脚本（可选）", "Pre-run Check Script (Optional)"))
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                            }
                            Text(L("返回 exit 2 时跳过本轮（零 Token 消耗）；留空则每次直接唤醒 Agent。", "Exit 2 skips the run with zero token cost; leave empty to invoke the Agent every time."))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            TextField(
                                L("例如：curl -sf ... | jq -e ...", "e.g. curl -sf ... | jq -e ..."),
                                text: $form.preRunCommand,
                                axis: .vertical
                            )
                            .font(.system(size: 12.5, design: .monospaced))
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .lineLimit(2...5)
                            .padding(9)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                    }
                }
            }
        }
    }

    private var scheduleControls: some View {
        VStack(alignment: .leading, spacing: 14) {
            // Frequency 3x2 Grid
            LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 7), count: 3), spacing: 7) {
                ForEach(AutomationFrequency.allCases) { freq in
                    let active = form.frequency == freq
                    Button {
                        Haptics.light()
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.88)) {
                            form.frequency = freq
                        }
                    } label: {
                        Text(freq.label)
                            .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                            .frame(maxWidth: .infinity)
                            .frame(height: 32)
                            .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }

            switch form.frequency {
            case .weekly:
                VStack(alignment: .leading, spacing: 7) {
                    Text(L("运行星期（可多选）", "Run on (multi-select)"))
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    let dayLabels = [
                        (1, L("一", "Mo")), (2, L("二", "Tu")), (3, L("三", "We")),
                        (4, L("四", "Th")), (5, L("五", "Fr")), (6, L("六", "Sa")), (0, L("日", "Su")),
                    ]
                    HStack(spacing: 6) {
                        ForEach(dayLabels, id: \.0) { day, short in
                            let selected = form.weekdays.contains(day)
                            Button {
                                Haptics.light()
                                if selected {
                                    if form.weekdays.count > 1 { form.weekdays.remove(day) }
                                } else {
                                    form.weekdays.insert(day)
                                }
                            } label: {
                                Text(short)
                                    .font(.system(size: AppLocalization.shared.isChinese ? 13.5 : 12, weight: selected ? .semibold : .medium))
                                    .foregroundStyle(selected ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 36)
                                    .background(selected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Circle())
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

            case .monthly:
                VStack(alignment: .leading, spacing: 7) {
                    HStack {
                        Text(L("每月 \(form.dayOfMonth) 日运行", "Run on day \(form.dayOfMonth) monthly"))
                            .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        Text(L("无该日期的月份自动跳过", "Months without this day are skipped"))
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }

                    LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 5), count: 7), spacing: 5) {
                        ForEach(1...31, id: \.self) { dom in
                            let active = form.dayOfMonth == dom
                            Button {
                                Haptics.light()
                                form.dayOfMonth = dom
                            } label: {
                                Text("\(dom)")
                                    .font(.system(size: 12.5, weight: active ? .semibold : .regular).monospacedDigit())
                                    .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 31)
                                    .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

            case .interval:
                VStack(alignment: .leading, spacing: 9) {
                    Text(L("常用运行间隔", "Common Intervals"))
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    let presets: [(Int, String)] = [
                        (15, L("15分", "15m")), (30, L("30分", "30m")), (60, L("1小时", "1h")), (120, L("2小时", "2h")),
                        (240, L("4小时", "4h")), (360, L("6小时", "6h")), (720, L("12小时", "12h")), (1440, L("24小时", "24h")),
                    ]
                    LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 6), count: 4), spacing: 6) {
                        ForEach(presets, id: \.0) { mins, label in
                            let active = form.intervalMinutes == mins
                            Button {
                                Haptics.light()
                                form.intervalMinutes = mins
                            } label: {
                                Text(label)
                                    .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                    .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 31)
                                    .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    Stepper(
                        form.intervalMinutes % 60 == 0
                            ? (form.intervalMinutes == 60
                                ? L("当前：每 1 小时", "Current: Every 1 hour")
                                : L("当前：每 \(form.intervalMinutes / 60) 小时", "Current: Every \(form.intervalMinutes / 60) hours"))
                            : L("当前：每 \(form.intervalMinutes) 分钟", "Current: Every \(form.intervalMinutes) min"),
                        value: $form.intervalMinutes,
                        in: 1...(24 * 60),
                        step: form.intervalMinutes < 10 ? 1 : (form.intervalMinutes < 60 ? 5 : 30)
                    )
                    .font(.system(size: 13, weight: .medium).monospacedDigit())

                    Toggle(isOn: $form.afterFinish) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("上一轮完成后再开始计时", "Count interval after previous run finishes"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("适合耗时不稳定的盯盘巡检，避免重叠触发", "Avoids overlapping checks when runs vary in duration"))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)
                }

            case .once:
                DatePicker(L("执行日期", "Date"), selection: $form.date, displayedComponents: .date)
                    .font(.system(size: 14, weight: .medium))
                    .environment(\.locale, AppLocalization.shared.locale)

            case .daily, .weekdays:
                EmptyView()
            }

            if form.frequency != .interval {
                Divider().overlay(LeverTheme.hairline)

                HStack {
                    DatePicker(L("运行时间", "Time"), selection: $form.time, displayedComponents: .hourAndMinute)
                        .font(.system(size: 14, weight: .medium))
                        .environment(\.locale, AppLocalization.shared.locale)
                }

                Button {
                    Haptics.light()
                    showingTimezonePicker = true
                } label: {
                    HStack {
                        Text(L("时区", "Time Zone"))
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        Text(form.timezone)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
    }

    private var eventControls: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                Text(L("事件来源", "Event Source"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Spacer()
                Menu {
                    Button {
                        form.sourceKey = "webhook"
                    } label: {
                        HStack {
                            Text(L("自定义 Webhook", "Custom Webhook"))
                            if form.sourceKey == "webhook" { Image(systemName: "checkmark") }
                        }
                    }
                    ForEach(eventTypes, id: \.contribution.id) { item in
                        let key = "\(item.pluginId)/\(item.contribution.id)"
                        Button {
                            form.sourceKey = key
                        } label: {
                            HStack {
                                Text(item.label)
                                if form.sourceKey == key { Image(systemName: "checkmark") }
                            }
                        }
                    }
                } label: {
                    HStack(spacing: 5) {
                        Text(selectedEventSource?.label ?? L("自定义 Webhook", "Custom Webhook"))
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Image(systemName: "chevron.up.chevron.down")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 11)
                    .padding(.vertical, 6)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }
            }

            if let source = selectedEventSource {
                ForEach(source.contribution.fields, id: \.id) { field in
                    VStack(alignment: .leading, spacing: 4) {
                        Text(field.label + (field.required == true ? " *" : ""))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        let fieldBinding = Binding<String>(
                            get: { form.sourceFields[field.id] ?? field.default ?? "" },
                            set: { form.sourceFields[field.id] = $0 }
                        )

                        if field.kind == "secret" {
                            SecureField(
                                form.hasSavedSecret(for: field.id) ? L("已保存密钥（留空保持不变）", "Secret saved (leave blank to keep)") : (field.placeholder ?? L("输入密钥", "Enter secret")),
                                text: fieldBinding
                            )
                            .font(.system(size: 14))
                            .padding(10)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        } else {
                            TextField(field.placeholder ?? field.label, text: fieldBinding)
                                .font(.system(size: 14))
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                                .padding(10)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                    }
                }
            } else {
                Text(L("保存后自动生成专属 HTTP POST 地址与 Bearer Token，外部系统推送即可触发。", "Generates a dedicated HTTP POST URL and Bearer Token on save for external triggers."))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            Divider().overlay(LeverTheme.hairline)

            VStack(alignment: .leading, spacing: 7) {
                HStack {
                    Text(L("每轮合并事件数", "Events per Run"))
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer()
                    Text(form.batchSize == 1 ? L("1 条", "1 event") : L("\(form.batchSize) 条", "\(form.batchSize) events"))
                        .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkPrimary)
                }

                HStack(spacing: 6) {
                    ForEach([1, 5, 10, 20], id: \.self) { count in
                        miniPill(count == 1 ? L("逐条运行 (1)", "One by one (1)") : L("\(count) 条", "\(count)"), active: form.batchSize == count) {
                            form.batchSize = count
                        }
                    }
                }
            }
        }
    }

    // MARK: 4. Output, Delivery & Notify Policy

    private var outputSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            WorkbenchSectionHeader(title: L("产出与通知策略", "Delivery & Notifications"))

            // Delivery Mode 2x2 Visual Cards
            let deliveryOptions: [(id: String, icon: String, title: String, desc: String)] = [
                ("deliver", "paperplane.fill", L("直接交付", "Direct Delivery"), L("执行修改或直接输出结论", "Apply changes or output results")),
                ("audit", "magnifyingglass", L("审计汇报", "Audit Report"), L("巡检状态或代码并汇总报告", "Inspect status or code and report")),
                ("propose", "lightbulb.fill", L("提议工作项", "Propose Tasks"), L("发现问题并生成待确认事项", "Surface issues as unconfirmed tasks")),
                ("curate", "tray.full.fill", L("整理工作", "Curate Works"), L("归纳维护已有看板与笔记", "Organize existing board & notes")),
            ]

            LazyVGrid(columns: [GridItem(.flexible(), spacing: 8), GridItem(.flexible(), spacing: 8)], spacing: 8) {
                ForEach(deliveryOptions, id: \.id) { opt in
                    let active = form.deliveryMode == opt.id
                    Button {
                        Haptics.light()
                        form.deliveryMode = opt.id
                        if opt.id == "propose" { form.workItem = true }
                    } label: {
                        VStack(alignment: .leading, spacing: 5) {
                            HStack(spacing: 6) {
                                Image(systemName: opt.icon)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                Text(opt.title)
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer()
                                if active {
                                    Image(systemName: "checkmark.circle.fill")
                                        .font(.system(size: 14))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                }
                            }
                            Text(opt.desc)
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(2)
                                .multilineTextAlignment(.leading)
                        }
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(
                            RoundedRectangle(cornerRadius: 13, style: .continuous)
                                .fill(LeverTheme.surface)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 13, style: .continuous)
                                        .strokeBorder(active ? LeverTheme.inkPrimary : LeverTheme.hairline, lineWidth: active ? 1.2 : 0.5)
                                )
                        )
                    }
                    .buttonStyle(.plain)
                }
            }

            // Notify Policy Stacked Visual Rows
            let notifyOptions: [(id: String, icon: String, title: String, desc: String)] = [
                ("always", "tray.and.arrow.down.fill", L("始终进收件箱", "Always Show in Inbox"), L("每次运行结果都展示在产物收件箱", "Show every completed run in Outputs")),
                ("actionable", "sparkles", L("仅重要产物", "Actionable Only"), L("有产出、提案或需审批时展示；无异常保持安静", "Show outputs, proposals, or approvals; stay quiet otherwise")),
                ("silent", "bell.slash.fill", L("静默守护 · 仅异常提醒", "Silent · Errors Only"), L("成功完全不打扰、不标未读；仅失败或待确认时冒泡提醒", "Stay silent on success; only surface failures or approvals")),
            ]

            WorkbenchCard(padding: 0) {
                VStack(spacing: 0) {
                    ForEach(Array(notifyOptions.enumerated()), id: \.element.id) { idx, opt in
                        let active = form.notifyPolicy == opt.id
                        Button {
                            Haptics.light()
                            form.notifyPolicy = opt.id
                        } label: {
                            HStack(alignment: .top, spacing: 11) {
                                Image(systemName: opt.icon)
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    .frame(width: 20)
                                    .padding(.top, 2)

                                VStack(alignment: .leading, spacing: 2.5) {
                                    Text(opt.title)
                                        .font(.system(size: 14, weight: active ? .semibold : .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(opt.desc)
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .fixedSize(horizontal: false, vertical: true)
                                }

                                Spacer(minLength: 6)

                                Image(systemName: active ? "checkmark.circle.fill" : "circle")
                                    .font(.system(size: 16.5))
                                    .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.hairlineStrong)
                                    .padding(.top, 2)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 11)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if idx < notifyOptions.count - 1 {
                            Divider().overlay(LeverTheme.hairline).padding(.leading, 45)
                        }
                    }
                }
            }

            // Session Destination & Board WorkItem Switch
            WorkbenchCard(padding: 13) {
                VStack(alignment: .leading, spacing: 12) {
                    if form.destinationMode != "session" {
                        VStack(alignment: .leading, spacing: 6) {
                            Text(L("会话投递方式", "Session Destination"))
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)

                            MonochromeSegmentedControl(
                                options: [
                                    ("topic", L("每轮新建话题", "New Topic")),
                                    ("chat", L("续接同一对话", "Same Chat")),
                                    ("newChat", L("每次新建对话", "New Chat")),
                                ],
                                selection: Binding(
                                    get: { form.destinationMode },
                                    set: { next in
                                        form.destinationMode = next
                                        if !form.memoryTouched {
                                            form.memoryEnabled = (next == "topic" || next == "newChat")
                                        }
                                    }
                                )
                            )

                            Text(destinationModeDescription)
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }

                    if form.isChannelSession {
                        if form.destinationMode != "session" {
                            Divider().overlay(LeverTheme.hairline)
                        }
                        Toggle(isOn: $form.deliverToChannel) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(L("同步推送到原渠道", "Deliver Alerts to Channel"))
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("默认仅留在 Lever 通知；开启后，仅在触发提醒或异常时回复原渠道，静默巡检不外发", "Stay in Lever by default; when enabled, only alerted or failed runs reply back to the channel"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .tint(LeverTheme.switchTint)
                    }

                    if form.supportsMemory {
                        Divider().overlay(LeverTheme.hairline)

                        Toggle(isOn: Binding(
                            get: { form.memoryEnabled },
                            set: { next in
                                form.memoryTouched = true
                                form.memoryEnabled = next
                            }
                        )) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(L("跨轮记忆（MEMORY.md）", "Cross-Run Memory (MEMORY.md)"))
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("每次触发自动注入，避免重复汇报或遗忘已否决结论", "Injected on every run to remember prior outcomes and rejections"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .tint(LeverTheme.switchTint)
                    }

                    if form.destinationMode != "session" || form.isChannelSession || form.supportsMemory {
                        Divider().overlay(LeverTheme.hairline)
                    }

                    Toggle(isOn: $form.workItem) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("每次运行加入工作看板", "Add Each Run to Board"))
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("开启后可在「工作」看板统一跟踪运行交付状态", "Track each run's status on the Works board"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)
                }
            }
        }
    }

    private var destinationModeDescription: String {
        switch form.destinationMode {
        case "chat": L("每次运行在同一主对话中接续上下文，适合持续跟进同一状态。", "Continues context in the same Chat each run; best for ongoing tracking.")
        case "newChat": L("每次触发都创建一个全新的独立对话，完全隔离上下文。", "Starts a fresh standalone Chat on every run with isolated context.")
        default: L("在专属对话下每轮开启独立话题，推荐用于大多数定时巡检与汇报。", "Creates a new Topic in a dedicated Chat per run; recommended for most schedules.")
        }
    }
}

// MARK: - Searchable Timezone Picker Sheet

private struct SearchableTimezoneSheet: View {
    @Binding var selectedTimezone: String
    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private static let pinnedZones: [String] = {
        var list = [
            TimeZone.current.identifier,
            "Asia/Shanghai", "Asia/Tokyo", "Asia/Singapore", "Asia/Hong_Kong",
            "UTC", "Europe/London", "Europe/Berlin",
            "America/Los_Angeles", "America/New_York",
        ]
        var seen = Set<String>()
        return list.filter { seen.insert($0).inserted }
    }()

    private var filteredZones: [String] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if q.isEmpty { return Self.pinnedZones }
        return TimeZone.knownTimeZoneIdentifiers.filter { $0.lowercased().contains(q) }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    LiquidGlassSearchField(placeholder: L("搜索时区（如 Asia/Shanghai、UTC）…", "Search time zones (e.g. America/New_York, UTC)…"), text: $query)

                    WorkbenchCard(padding: 0) {
                        LazyVStack(spacing: 0) {
                            ForEach(Array(filteredZones.enumerated()), id: \.element) { idx, tz in
                                Button {
                                    Haptics.light()
                                    selectedTimezone = tz
                                    dismiss()
                                } label: {
                                    HStack {
                                        Text(tz)
                                            .font(.system(size: 14, weight: selectedTimezone == tz ? .semibold : .regular))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        Spacer()
                                        if let abbr = TimeZone(identifier: tz)?.abbreviation() {
                                            Text(abbr)
                                                .font(.system(size: 12, design: .monospaced))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        if selectedTimezone == tz {
                                            Image(systemName: "checkmark")
                                                .font(.system(size: 13, weight: .semibold))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                        }
                                    }
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 11)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)

                                if idx < filteredZones.count - 1 {
                                    Divider().overlay(LeverTheme.hairline).padding(.leading, 14)
                                }
                            }
                        }
                    }
                }
                .padding(16)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("选择时区", "Select Time Zone"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}
