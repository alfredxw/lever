// Package plugin defines the package boundary. Contribution contracts grow here
// as the host implements them; unknown fields are ignored for forward compatibility.
package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"lever/internal/model"
	"lever/internal/provider"
	"lever/internal/workspace"
)

const ManifestFile = "lever-plugin.json"
const PersonalChannelDriver = "personal-stdio-v1"
const BotChannelStdioDriver = "bot-stdio-v1"
const EventSourcePollDriver = "poll-stdio-v1"
const TaskSourceStdioDriver = "task-stdio-v1"

var identifier = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)

func Read(directory string) (model.PluginManifest, string, error) {
	return readDirectory(directory, false)
}

// ReadPackage keeps logical entry points in a managed manifest. A preview's
// temporary location must never become part of a provider's session identity.
func ReadPackage(directory string) (model.PluginManifest, string, error) {
	return readDirectory(directory, true)
}

func readDirectory(directory string, managed bool) (model.PluginManifest, string, error) {
	var manifest model.PluginManifest
	directory, err := workspace.Canonical(directory)
	if err != nil {
		return manifest, "", err
	}
	file, err := os.Open(filepath.Join(directory, ManifestFile))
	if err != nil {
		return manifest, "", err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return manifest, "", err
	}
	if stat.Size() > 256<<10 {
		return manifest, "", errors.New("Plugin manifest exceeds 256 KiB")
	}
	decoder := json.NewDecoder(io.LimitReader(file, 256<<10))
	if err = decoder.Decode(&manifest); err != nil {
		return manifest, "", err
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return manifest, "", errors.New("A plugin must contain exactly one manifest object")
	}
	if err = Validate(manifest); err != nil {
		return manifest, "", err
	}
	for _, channel := range manifest.Contributes.Channels {
		if _, err := PackageExecutable(directory, channel.Command); err != nil {
			return manifest, "", err
		}
		if channel.Icon != "" {
			if isFile, err := ValidateViewIcon(channel.Icon); err != nil {
				return manifest, "", err
			} else if isFile {
				if _, err := ReadViewIconSVG(directory, channel.Icon); err != nil {
					return manifest, "", err
				}
			}
		}
		if channel.SetupGuide != "" {
			if _, err := ReadChannelSetupGuide(directory, channel.SetupGuide); err != nil {
				return manifest, "", err
			}
		}
	}
	for _, source := range manifest.Contributes.EventSources {
		if _, err := PackageExecutable(directory, source.Command); err != nil {
			return manifest, "", err
		}
	}
	for _, source := range manifest.Contributes.ResourceSources {
		if _, err := PackageExecutable(directory, source.Command); err != nil {
			return manifest, "", err
		}
		if source.Skill != "" {
			if _, err := PackageSkillDir(directory, source.Skill); err != nil {
				return manifest, "", err
			}
		}
	}
	for _, source := range manifest.Contributes.TaskSources {
		if _, err := PackageExecutable(directory, source.Command); err != nil {
			return manifest, "", err
		}
	}
	for _, forge := range manifest.Contributes.GitForges {
		if _, err := PackageExecutable(directory, forge.Command); err != nil {
			return manifest, "", err
		}
	}
	for _, view := range manifest.Contributes.Views {
		if _, _, err := ViewStaticRoot(directory, view.Entry); err != nil {
			return manifest, "", err
		}
		if view.Backend != nil {
			if _, err := PackageExecutable(directory, view.Backend.Command); err != nil {
				return manifest, "", err
			}
		}
		if isFile, _ := ValidateViewIcon(view.Icon); isFile {
			if _, err := ReadViewIconSVG(directory, view.Icon); err != nil {
				return manifest, "", err
			}
		}
	}
	for i := range manifest.Contributes.Providers {
		item := &manifest.Contributes.Providers[i]
		if RelativeCommand(item.Command) {
			if managed {
				if _, err := PackageExecutable(directory, item.Command); err != nil {
					return manifest, "", err
				}
				continue
			}
			if !filepath.IsLocal(item.Command) {
				return manifest, "", errors.New("Provider executable must stay inside the plugin directory")
			}
			path, err := filepath.EvalSymlinks(filepath.Join(directory, item.Command))
			if err != nil {
				return manifest, "", err
			}
			if !workspace.Contains(directory, path) {
				return manifest, "", errors.New("Provider executable points outside the plugin directory")
			}
			item.Command = path
		}
	}
	return manifest, directory, nil
}

func RelativeCommand(command string) bool {
	return !filepath.IsAbs(command) && strings.ContainsAny(command, `/\`)
}

func PackageExecutable(directory, command string) (string, error) {
	if directory == "" || !filepath.IsLocal(command) {
		return "", errors.New("Select an executable inside the plugin package")
	}
	path, err := filepath.EvalSymlinks(filepath.Join(directory, command))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || !workspace.Contains(directory, path) {
		return "", errors.New("The executable must be a file inside the plugin package")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		return "", errors.New("The plugin entry point is not executable")
	}
	return path, nil
}

func PackageSkillDir(directory, skill string) (string, error) {
	if directory == "" || !filepath.IsLocal(skill) {
		return "", errors.New("Select a skill directory inside the plugin package")
	}
	dirPath, err := filepath.EvalSymlinks(filepath.Join(directory, skill))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dirPath)
	if err != nil || !info.IsDir() || !workspace.Contains(directory, dirPath) {
		return "", errors.New("The skill path must be a directory inside the plugin package")
	}
	entryPath, err := filepath.EvalSymlinks(filepath.Join(dirPath, model.SkillEntry))
	if err != nil {
		return "", err
	}
	entryInfo, err := os.Stat(entryPath)
	if err != nil || !entryInfo.Mode().IsRegular() || !workspace.Contains(dirPath, entryPath) {
		return "", errors.New("The skill directory must contain SKILL.md inside the plugin package")
	}
	return dirPath, nil
}

func Validate(manifest model.PluginManifest) error {
	if manifest.ManifestVersion != 1 {
		return errors.New("Unsupported plugin manifest version")
	}
	if !identifier.MatchString(manifest.ID) || strings.HasPrefix(manifest.ID, "lever.") {
		return errors.New("Use a unique plugin ID outside the reserved lever. namespace")
	}
	if strings.TrimSpace(manifest.Name) == "" || len(manifest.Name) > 100 || manifest.Version == "" || len(manifest.Version) > 100 {
		return errors.New("Plugin name and version are required (up to 100 characters)")
	}
	if len(manifest.Description) > 1000 {
		return errors.New("Plugin description can be up to 1000 characters")
	}
	channels := manifest.Contributes.Channels
	providers := manifest.Contributes.Providers
	eventSources := manifest.Contributes.EventSources
	resourceSources := manifest.Contributes.ResourceSources
	taskSources := manifest.Contributes.TaskSources
	gitForges := manifest.Contributes.GitForges
	views := manifest.Contributes.Views
	if len(channels) > 1 {
		return errors.New("Declare at most one channel contribution")
	}
	if len(channels) == 1 {
		ch := channels[0]
		if (ch.Driver != PersonalChannelDriver && ch.Driver != BotChannelStdioDriver) ||
			!identifier.MatchString(ch.ID) || strings.TrimSpace(ch.Name) == "" || len(ch.Name) > 100 ||
			strings.TrimSpace(ch.Command) == "" || !filepath.IsLocal(ch.Command) {
			return errors.New("Channels require driver personal-stdio-v1 or bot-stdio-v1, valid ID, name, and package-relative command")
		}
		if ch.Icon != "" {
			if _, err := ValidateViewIcon(ch.Icon); err != nil {
				return err
			}
		}
		if ch.SetupGuide != "" && !filepath.IsLocal(ch.SetupGuide) {
			return errors.New("Channel setupGuide must stay inside the plugin package")
		}
		if ch.Capabilities != nil && (ch.Capabilities.MaxMessageChars < 0 || ch.Capabilities.MaxMessageChars > 65536) {
			return errors.New("Channel maxMessageChars must be between 0 and 65536")
		}
		if len(ch.Fields) > 16 {
			return errors.New("Channels can declare up to 16 credential fields")
		}
		seenFields := map[string]bool{}
		for _, field := range ch.Fields {
			if !identifier.MatchString(field.ID) || seenFields[field.ID] || strings.TrimSpace(field.Label) == "" || len(field.Label) > 100 {
				return errors.New("Channel fields require unique IDs and labels")
			}
			seenFields[field.ID] = true
			if field.Kind != "text" && field.Kind != "secret" {
				return fmt.Errorf("Unsupported channel field kind: %s", field.Kind)
			}
			if field.Kind == "secret" && field.Default != "" {
				return errors.New("Secret channel fields cannot define a default value")
			}
			if len(field.Default) > 512 || strings.ContainsAny(field.Default, "\x00\r\n") {
				return fmt.Errorf("Invalid default value for channel field %s", field.ID)
			}
			if len(field.Placeholder) > 200 || strings.ContainsAny(field.Placeholder, "\x00\r\n") {
				return fmt.Errorf("Invalid placeholder for channel field %s", field.ID)
			}
		}
	}
	if (len(channels) == 0 && len(providers) == 0 && len(eventSources) == 0 && len(resourceSources) == 0 && len(taskSources) == 0 && len(gitForges) == 0 && len(views) == 0) ||
		len(providers) > 32 || len(eventSources) > 32 || len(resourceSources) > 32 || len(taskSources) > 32 || len(gitForges) > MaxGitForgeContributions || len(views) > 16 {
		return errors.New("Declare 1–32 providers, event sources, resource sources, or task sources, 1–16 views or git forges, or one local personal channel")
	}
	seenProviders := map[string]bool{}
	for _, item := range providers {
		if !identifier.MatchString(item.ID) || seenProviders[item.ID] || strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 {
			return errors.New("Provider contributions require unique IDs and names")
		}
		seenProviders[item.ID] = true
		known := false
		for _, kind := range provider.Types() {
			known = known || kind.ID == item.Driver
		}
		if !known {
			return fmt.Errorf("Unsupported provider driver: %s", item.Driver)
		}
		if item.Driver == "acp" && strings.TrimSpace(item.Command) == "" {
			return errors.New("ACP provider contributions require an executable")
		}
	}
	seenSources := map[string]bool{}
	for _, item := range eventSources {
		if !identifier.MatchString(item.ID) || seenSources[item.ID] || strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 {
			return errors.New("Event source contributions require unique IDs and names")
		}
		seenSources[item.ID] = true
		if item.Driver != EventSourcePollDriver {
			return fmt.Errorf("Unsupported event source driver: %s", item.Driver)
		}
		if strings.TrimSpace(item.Command) == "" || !filepath.IsLocal(item.Command) {
			return errors.New("Event source contributions require a package-relative command")
		}
		if len(item.Fields) > 32 {
			return errors.New("Event sources can declare up to 32 fields")
		}
		seenFields := map[string]bool{}
		for _, field := range item.Fields {
			if !identifier.MatchString(field.ID) || seenFields[field.ID] || strings.TrimSpace(field.Label) == "" || len(field.Label) > 100 {
				return errors.New("Event source fields require unique IDs and labels")
			}
			seenFields[field.ID] = true
			if field.Kind != "text" && field.Kind != "secret" {
				return fmt.Errorf("Unsupported event source field kind: %s", field.Kind)
			}
			if field.Kind == "secret" && field.Default != "" {
				return errors.New("Secret event source fields cannot define a default value")
			}
			if len(field.Default) > 512 || strings.ContainsAny(field.Default, "\x00\r\n") {
				return fmt.Errorf("Invalid default value for event source field %s", field.ID)
			}
			if len(field.Placeholder) > 200 || strings.ContainsAny(field.Placeholder, "\x00\r\n") {
				return fmt.Errorf("Invalid placeholder for event source field %s", field.ID)
			}
		}
	}
	seenResourceSources := map[string]bool{}
	for _, item := range resourceSources {
		if !identifier.MatchString(item.ID) || seenResourceSources[item.ID] || strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 {
			return errors.New("Resource source contributions require unique IDs and names")
		}
		seenResourceSources[item.ID] = true
		if len(item.Description) > 500 || strings.ContainsAny(item.Description, "\x00\r\n") {
			return errors.New("Resource source descriptions can be up to 500 single-line characters")
		}
		if len(item.GroupLabel) > 60 || strings.ContainsAny(item.GroupLabel, "\x00\r\n") {
			return errors.New("Resource source group labels can be up to 60 single-line characters")
		}
		if item.Driver != ResourceSourceStdioDriver {
			return fmt.Errorf("Unsupported resource source driver: %s", item.Driver)
		}
		if strings.TrimSpace(item.Command) == "" || !filepath.IsLocal(item.Command) {
			return errors.New("Resource source contributions require a package-relative command")
		}
		if item.Skill != "" && !filepath.IsLocal(item.Skill) {
			return errors.New("Resource source skill path must stay inside the plugin package")
		}
	}
	seenTaskSources := map[string]bool{}
	for _, item := range taskSources {
		if !identifier.MatchString(item.ID) || seenTaskSources[item.ID] || strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 {
			return errors.New("Task source contributions require unique IDs and names")
		}
		seenTaskSources[item.ID] = true
		if item.Driver != TaskSourceStdioDriver {
			return fmt.Errorf("Unsupported task source driver: %s", item.Driver)
		}
		if strings.TrimSpace(item.Command) == "" || !filepath.IsLocal(item.Command) {
			return errors.New("Task source contributions require a package-relative command")
		}
	}
	seenGitForges := map[string]bool{}
	for _, item := range gitForges {
		if !identifier.MatchString(item.ID) || seenGitForges[item.ID] || strings.TrimSpace(item.Name) == "" || len(item.Name) > 100 || strings.ContainsAny(item.Name, "\x00\r\n") {
			return errors.New("Git forge contributions require unique IDs and names")
		}
		seenGitForges[item.ID] = true
		if item.Driver != GitForgeStdioDriver {
			return fmt.Errorf("Unsupported git forge driver: %s", item.Driver)
		}
		if strings.TrimSpace(item.Command) == "" || !filepath.IsLocal(item.Command) {
			return errors.New("Git forge contributions require a package-relative command")
		}
		if item.Kind != "" && item.Kind != GitForgeKindGitLab && item.Kind != GitForgeKindGitHub {
			return fmt.Errorf("Unsupported git forge kind: %s", item.Kind)
		}
		if len(item.Hosts) == 0 || len(item.Hosts) > MaxGitForgeHosts {
			return fmt.Errorf("Git forges must declare 1–%d hosts", MaxGitForgeHosts)
		}
		seenHosts := map[string]bool{}
		for _, hostPattern := range item.Hosts {
			if err := ValidateGitForgeHostPattern(hostPattern); err != nil {
				return err
			}
			key := strings.ToLower(hostPattern)
			if seenHosts[key] {
				return fmt.Errorf("Duplicate git forge host: %s", hostPattern)
			}
			seenHosts[key] = true
		}
	}
	seenViews := map[string]bool{}
	for _, item := range views {
		if !identifier.MatchString(item.ID) || seenViews[item.ID] || strings.TrimSpace(item.Title) == "" || len(item.Title) > 60 {
			return errors.New("View contributions require unique IDs and titles (up to 60 characters)")
		}
		seenViews[item.ID] = true
		if item.Surface != ViewSurfacePrimary && item.Surface != ViewSurfaceWorkspaceTab {
			return fmt.Errorf("Unsupported view surface: %s", item.Surface)
		}
		if _, err := ValidateViewIcon(item.Icon); err != nil {
			return err
		}
		ext := strings.ToLower(filepath.Ext(item.Entry))
		if strings.TrimSpace(item.Entry) == "" || !filepath.IsLocal(item.Entry) || (ext != ".html" && ext != ".htm") {
			return errors.New("View contributions require a package-relative HTML entry file")
		}
		if item.Backend != nil {
			if item.Backend.Driver != ViewBackendActionDriver {
				return fmt.Errorf("Unsupported view backend driver: %s", item.Backend.Driver)
			}
			if strings.TrimSpace(item.Backend.Command) == "" || !filepath.IsLocal(item.Backend.Command) {
				return errors.New("View backends require a package-relative executable command")
			}
			if item.Backend.TimeoutSeconds < 0 || item.Backend.TimeoutSeconds > MaxViewActionTimeoutSeconds {
				return fmt.Errorf("View backend timeoutSeconds must be between 0 and %d", MaxViewActionTimeoutSeconds)
			}
		}
		if len(item.Permissions) > 16 {
			return errors.New("Views can declare up to 16 permissions")
		}
		seenPerms := map[string]bool{}
		for _, perm := range item.Permissions {
			if !IsAllowedViewPermission(perm) {
				return fmt.Errorf("Unsupported view permission: %s", perm)
			}
			if seenPerms[perm] {
				return fmt.Errorf("Duplicate view permission: %s", perm)
			}
			seenPerms[perm] = true
		}
		if len(item.ConnectOrigins) > 32 {
			return errors.New("Views can declare up to 32 connect origins")
		}
		seenOrigins := map[string]bool{}
		for _, origin := range item.ConnectOrigins {
			if err := ValidateConnectOrigin(origin); err != nil {
				return err
			}
			if seenOrigins[origin] {
				return fmt.Errorf("Duplicate view connect origin: %s", origin)
			}
			seenOrigins[origin] = true
		}
	}
	return nil
}
