import SwiftUI

// MARK: - Distraction-Free System Instructions Editor

struct FullScreenInstructionsEditorView: View {
    @Environment(\.dismiss) private var dismiss
    let agentName: String
    @Binding var instructions: String
    var readOnly: Bool = false

    @FocusState private var isFocused: Bool

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if readOnly {
                    ScrollView {
                        Text(instructions.isEmpty ? L("未配置系统提示词", "No system prompt configured") : instructions)
                            .font(.system(size: 14))
                            .foregroundStyle(instructions.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .textSelection(.enabled)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(18)
                    }
                } else {
                    ZStack(alignment: .topLeading) {
                        TextEditor(text: $instructions)
                            .focused($isFocused)
                            .font(.system(size: 15))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .scrollContentBackground(.hidden)
                            .padding(.horizontal, 14)
                            .padding(.vertical, 10)

                        if instructions.isEmpty {
                            Text(L("定义该 Agent 的职责、编码规范、工作习惯与边界约束…", "Define this Agent's role, coding conventions, workflow, and constraints…"))
                                .font(.system(size: 15))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.horizontal, 19)
                                .padding(.vertical, 18)
                                .allowsHitTesting(false)
                        }
                    }
                }

                Divider().overlay(LeverTheme.hairline)
                HStack {
                    Text(L("\(instructions.count) 字符", "\(instructions.count) \(instructions.count == 1 ? "char" : "chars")"))
                        .font(.system(size: 12, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                    if !readOnly && !instructions.isEmpty {
                        Button(L("清空", "Clear")) {
                            Haptics.light()
                            instructions = ""
                        }
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    }
                }
                .padding(.horizontal, 18)
                .padding(.vertical, 10)
                .background(LeverTheme.surface)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(agentName.isEmpty ? L("系统提示词", "System Prompt") : L("\(agentName) · 提示词", "\(agentName) · Prompt"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .onAppear {
                if !readOnly {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
                        isFocused = true
                    }
                }
            }
        }
        .presentationDetents([.large])
    }
}

// MARK: - Searchable Agent Skills Picker

struct AgentSkillsPickerView: View {
    @Environment(\.dismiss) private var dismiss
    let store: LeverStore
    let deviceId: String
    let agentId: String?

    @Binding var selectedSkillIds: Set<String>
    @Binding var disabledSkillNames: Set<String>
    @Binding var hasModifiedSkills: Bool

    @State private var allSkills: [AdminSkillChoice] = []
    @State private var isLoading = true
    @State private var loadError: String?
    @State private var searchQuery = ""

    private var filteredSkills: [AdminSkillChoice] {
        let q = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return allSkills }
        return allSkills.filter {
            $0.displayTitle.lowercased().contains(q)
                || $0.name.lowercased().contains(q)
                || $0.description.lowercased().contains(q)
                || ($0.source?.lowercased().contains(q) == true)
        }
    }

    private var autoLoadedSkills: [AdminSkillChoice] {
        filteredSkills.filter { $0.autoLoaded == true }
    }

    private var attachableSkills: [AdminSkillChoice] {
        filteredSkills.filter { $0.autoLoaded != true }
    }

    var body: some View {
        NavigationStack {
            Group {
                if isLoading {
                    VStack(spacing: 10) {
                        ProgressView()
                        Text(L("正在加载可用技能…", "Loading available skills…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if allSkills.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "puzzlepiece.extension")
                            .font(.system(size: 26))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(loadError ?? L("桌面端暂无已安装的可用技能", "No installed skills found on Desktop"))
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 28)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    ScrollView {
                        VStack(alignment: .leading, spacing: 18) {
                            searchBar

                            if !autoLoadedSkills.isEmpty {
                                skillSection(title: L("目录自动发现", "Auto-Discovered"), items: autoLoadedSkills, isAutoGroup: true)
                            }

                            if !attachableSkills.isEmpty {
                                skillSection(title: L("已安装技能", "Installed Skills"), items: attachableSkills, isAutoGroup: false)
                            }
                        }
                        .padding(.horizontal, 18)
                        .padding(.top, 12)
                        .padding(.bottom, 32)
                    }
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("技能配置", "Skills"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .task {
                await loadSkills()
            }
        }
        .presentationDetents([.fraction(0.78), .large])
        .presentationDragIndicator(.visible)
    }

    private var searchBar: some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
            TextField(L("搜索技能名称或用途", "Search skills by name or description"), text: $searchQuery)
                .font(.system(size: 14))
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            if !searchQuery.isEmpty {
                Button {
                    searchQuery = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 38)
        .background(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(LeverTheme.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
        )
    }

    private func skillSection(title: String, items: [AdminSkillChoice], isAutoGroup: Bool) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 4)

            VStack(spacing: 0) {
                ForEach(Array(items.enumerated()), id: \.element.id) { idx, skill in
                    let isEnabled: Bool = {
                        if isAutoGroup {
                            return !disabledSkillNames.contains { $0.caseInsensitiveCompare(skill.name) == .orderedSame }
                        }
                        return selectedSkillIds.contains(skill.selectionKey) && !disabledSkillNames.contains { $0.caseInsensitiveCompare(skill.name) == .orderedSame }
                    }()

                    HStack(alignment: .center, spacing: 12) {
                        VStack(alignment: .leading, spacing: 3) {
                            HStack(spacing: 6) {
                                Text(skill.displayTitle)
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                if let src = skill.localizedSourceLabel, !src.isEmpty {
                                    Text(src)
                                        .font(.system(size: 10, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 1.5)
                                        .background(Capsule().fill(LeverTheme.surfaceInset))
                                }
                                if skill.disableModelInvocation == true {
                                    Text(L("仅手动", "Manual"))
                                        .font(.system(size: 10, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 1.5)
                                        .background(Capsule().fill(LeverTheme.surfaceInset))
                                }
                            }
                            if !skill.description.isEmpty {
                                Text(skill.description)
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(2)
                            }
                        }
                        Spacer(minLength: 8)
                        Toggle("", isOn: Binding(
                            get: { isEnabled },
                            set: { on in
                                Haptics.light()
                                hasModifiedSkills = true
                                if isAutoGroup {
                                    if on {
                                        disabledSkillNames = Set(disabledSkillNames.filter { $0.caseInsensitiveCompare(skill.name) != .orderedSame })
                                    } else {
                                        disabledSkillNames.insert(skill.name)
                                    }
                                } else {
                                    if on {
                                        selectedSkillIds.insert(skill.selectionKey)
                                        disabledSkillNames = Set(disabledSkillNames.filter { $0.caseInsensitiveCompare(skill.name) != .orderedSame })
                                    } else {
                                        selectedSkillIds.remove(skill.selectionKey)
                                    }
                                }
                            }
                        ))
                        .labelsHidden()
                        .tint(LeverTheme.switchTint)
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 11)

                    if idx < items.count - 1 {
                        Divider()
                            .overlay(LeverTheme.hairline)
                            .padding(.leading, 14)
                    }
                }
            }
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(LeverTheme.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
            )
        }
    }

    @MainActor
    private func loadSkills() async {
        isLoading = true
        loadError = nil
        defer { isLoading = false }
        do {
            let list = try await store.fetchAdminSkills(deviceId: deviceId, agentId: agentId)
            allSkills = list
            if !hasModifiedSkills {
                selectedSkillIds = Set(list.filter { $0.selected == true && $0.autoLoaded != true }.map(\.selectionKey))
                disabledSkillNames = Set(list.filter { $0.disabled == true }.map(\.name))
            }
        } catch {
            loadError = error.localizedDescription
        }
    }
}

// MARK: - Selected Collaborators & Confirmation Rule Picker

struct CollaboratorPickerView: View {
    @Environment(\.dismiss) private var dismiss
    let store: LeverStore
    let deviceId: String
    let currentAgentId: String?
    let allowRemoteDelegation: Bool
    @Binding var rules: [DelegationRuleSpec]

    @State private var searchQuery = ""

    private struct Candidate: Identifiable {
        let deviceId: String?
        let deviceName: String?
        let agentId: String
        let name: String
        let subtitle: String
        let avatar: String?
        let avatarSpec: AvatarSpec?
        let acceptsDelegation: Bool
        let online: Bool

        var id: String { "\(deviceId ?? ""):\(agentId)" }
        var effectiveAvatarDeviceId: String? { deviceId }
    }

    private var localCandidates: [Candidate] {
        let q = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let records = store.mergedIndex(for: deviceId)
        return records.compactMap { rec -> Candidate? in
            guard rec.kind == "agent", rec.id != currentAgentId else { return nil }
            let name = (rec.title?.isEmpty == false) ? rec.title! : rec.id
            let sub = rec.description ?? rec.model ?? ""
            if !q.isEmpty && !name.lowercased().contains(q) && !sub.lowercased().contains(q) {
                return nil
            }
            return Candidate(
                deviceId: nil,
                deviceName: nil,
                agentId: rec.id,
                name: name,
                subtitle: sub,
                avatar: rec.avatar,
                avatarSpec: rec.avatarSpec,
                acceptsDelegation: rec.canAcceptDelegations,
                online: true
            )
        }
    }

    private var remoteCandidates: [Candidate] {
        guard allowRemoteDelegation else { return [] }
        let q = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        var out: [Candidate] = []
        var seen = Set<String>()

        for target in store.remoteTargetsByDevice[deviceId] ?? [] where target.deviceId != deviceId {
            let key = "\(target.deviceId):\(target.agentId)"
            guard seen.insert(key).inserted else { continue }
            let hostAgent = store.agentRecord(deviceId: target.deviceId, agentId: target.agentId)
            let sub = [target.deviceName, target.description ?? target.model ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
            if !q.isEmpty && !target.name.lowercased().contains(q) && !sub.lowercased().contains(q) {
                continue
            }
            out.append(Candidate(
                deviceId: target.deviceId,
                deviceName: target.deviceName,
                agentId: target.agentId,
                name: target.name,
                subtitle: sub,
                avatar: hostAgent?.avatar ?? target.avatar,
                avatarSpec: hostAgent?.avatarSpec,
                acceptsDelegation: true,
                online: target.online
            ))
        }

        for host in store.hostDevices where host.id != deviceId && !host.revoked {
            for rec in store.mergedIndex(for: host.id) where rec.kind == "agent" {
                let key = "\(host.id):\(rec.id)"
                guard seen.insert(key).inserted else { continue }
                let name = (rec.title?.isEmpty == false) ? rec.title! : rec.id
                let sub = [host.name, rec.description ?? rec.model ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
                if !q.isEmpty && !name.lowercased().contains(q) && !sub.lowercased().contains(q) {
                    continue
                }
                out.append(Candidate(
                    deviceId: host.id,
                    deviceName: host.name,
                    agentId: rec.id,
                    name: name,
                    subtitle: sub,
                    avatar: rec.avatar,
                    avatarSpec: rec.avatarSpec,
                    acceptsDelegation: rec.canAcceptDelegations,
                    online: host.online
                ))
            }
        }
        return out
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    HStack(spacing: 8) {
                        Image(systemName: "magnifyingglass")
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        TextField(L("搜索协作 Agent", "Search collaborator Agents"), text: $searchQuery)
                            .font(.system(size: 14))
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                    }
                    .padding(.horizontal, 12)
                    .frame(height: 38)
                    .background(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(LeverTheme.surface)
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                    )

                    if !localCandidates.isEmpty {
                        candidateGroup(title: L("当前设备", "This Device"), items: localCandidates)
                    }

                    if !remoteCandidates.isEmpty {
                        candidateGroup(title: L("其他设备", "Other Devices"), items: remoteCandidates)
                    }

                    if localCandidates.isEmpty && remoteCandidates.isEmpty {
                        Text(L("暂无可选的协作 Agent", "No collaborator Agents available"))
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(maxWidth: .infinity, alignment: .center)
                            .padding(.vertical, 32)
                    }
                }
                .padding(.horizontal, 18)
                .padding(.top, 12)
                .padding(.bottom, 32)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("指定协作者", "Collaborators"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .task {
                if allowRemoteDelegation {
                    await store.refreshRemoteDelegationTargets(deviceId: deviceId, agentId: currentAgentId)
                }
            }
        }
        .presentationDetents([.fraction(0.76), .large])
        .presentationDragIndicator(.visible)
    }

    private func candidateGroup(title: String, items: [Candidate]) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 4)

            VStack(spacing: 0) {
                ForEach(Array(items.enumerated()), id: \.element.id) { idx, item in
                    let ruleIdx = rules.firstIndex {
                        ($0.deviceId ?? "") == (item.deviceId ?? "") && $0.agentId == item.agentId
                    }
                    let isSelected = ruleIdx != nil
                    let requiresConfirm = ruleIdx.map { rules[$0].confirm } ?? false

                    HStack(spacing: 10) {
                        Button {
                            guard item.acceptsDelegation || isSelected else { return }
                            Haptics.light()
                            if let rIdx = ruleIdx {
                                rules.remove(at: rIdx)
                            } else {
                                rules.append(DelegationRuleSpec(
                                    deviceId: item.deviceId,
                                    agentId: item.agentId,
                                    confirm: false
                                ))
                            }
                        } label: {
                            HStack(spacing: 10) {
                                Image(systemName: isSelected ? "checkmark.circle.fill" : "circle")
                                    .font(.system(size: 18))
                                    .foregroundStyle(isSelected ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)

                                AgentAvatarView(
                                    name: item.name,
                                    avatar: item.avatar,
                                    avatarSpec: item.avatarSpec,
                                    deviceId: item.effectiveAvatarDeviceId ?? deviceId,
                                    store: store,
                                    seed: item.agentId,
                                    size: 32
                                )

                                VStack(alignment: .leading, spacing: 2) {
                                    HStack(spacing: 6) {
                                        Text(item.name)
                                            .font(.system(size: 14, weight: .medium))
                                            .foregroundStyle(item.acceptsDelegation ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                        if !item.acceptsDelegation {
                                            Text(L("不接受委派", "Delegations Off"))
                                                .font(.system(size: 10, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .padding(.horizontal, 5)
                                                .padding(.vertical, 1.5)
                                                .background(Capsule().fill(LeverTheme.surfaceInset))
                                        }
                                    }
                                    if !item.subtitle.isEmpty {
                                        Text(item.subtitle)
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .lineLimit(1)
                                    }
                                }
                                Spacer(minLength: 4)
                            }
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if let rIdx = ruleIdx {
                            Button {
                                Haptics.light()
                                rules[rIdx].confirm.toggle()
                            } label: {
                                Text(requiresConfirm ? L("每次确认", "Ask Each Time") : L("直接委派", "Direct"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(requiresConfirm ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 5)
                                    .background(
                                        Capsule()
                                            .fill(requiresConfirm ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset)
                                    )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 10)

                    if idx < items.count - 1 {
                        Divider()
                            .overlay(LeverTheme.hairline)
                            .padding(.leading, 44)
                    }
                }
            }
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(LeverTheme.surface)
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
            )
        }
    }
}
