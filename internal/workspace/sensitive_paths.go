package workspace

import (
	"path/filepath"
	"strings"
)

var sensitiveCredentialDirs = map[string]bool{
	".ssh":    true,
	".gnupg":  true,
	".aws":    true,
	".kube":   true,
	".azure":  true,
	".gcloud": true,
}

var sensitiveCredentialFiles = map[string]bool{
	"id_rsa":                               true,
	"id_dsa":                               true,
	"id_ecdsa":                             true,
	"id_ed25519":                           true,
	"id_ecdsa_sk":                          true,
	"id_ed25519_sk":                        true,
	"authorized_keys":                      true,
	".netrc":                               true,
	".npmrc":                               true,
	".pypirc":                              true,
	".pgpass":                              true,
	".git-credentials":                     true,
	".vault-token":                         true,
	"credentials.json":                     true,
	"application_default_credentials.json": true,
}

var sensitiveKeyExts = map[string]bool{
	".key":  true,
	".pem":  true,
	".p12":  true,
	".p8":   true,
	".pfx":  true,
	".jks":  true,
	".kdbx": true,
}

var allowedEnvTemplateNames = map[string]bool{
	".env.example":  true,
	".env.sample":   true,
	".env.template": true,
	".env.dist":     true,
}

var sensitiveWriteFiles = map[string]bool{
	".bashrc":          true,
	".bash_profile":    true,
	".bash_login":      true,
	".zshrc":           true,
	".zshenv":          true,
	".zprofile":        true,
	".zlogin":          true,
	".profile":         true,
	".gitconfig":       true,
	".ssh":             true,
	"authorized_keys":  true,
	".npmrc":           true,
	".netrc":           true,
	".pypirc":          true,
	"credentials":      true,
	"credentials.json": true,
}

var sensitiveWriteDirs = map[string]bool{
	"launchagents":  true,
	"launchdaemons": true,
	"autostart":     true,
	"startup":       true,
	"systemd":       true,
	"powershell":    true,
	"crontab":       true,
	"cron.d":        true,
}

// IsSensitiveCredentialDir reports whether a single path segment names a
// well-known credential store directory (SSH, GPG, cloud CLI configs).
func IsSensitiveCredentialDir(name string) bool {
	return sensitiveCredentialDirs[strings.ToLower(name)]
}

// IsSensitiveCredentialFile reports whether a filename names a private key,
// auth token, or credential config file.
func IsSensitiveCredentialFile(name string) bool {
	lower := strings.ToLower(name)
	return sensitiveCredentialFiles[lower] || sensitiveKeyExts[filepath.Ext(lower)]
}

// IsSensitiveEnvFile reports whether a filename is a dotenv file containing
// runtime secrets, while allowing common checked-in template names such as
// .env.example or .env.sample.
func IsSensitiveEnvFile(name string) bool {
	lower := strings.ToLower(name)
	if lower == ".env" {
		return true
	}
	if strings.HasPrefix(lower, ".env.") {
		return !allowedEnvTemplateNames[lower]
	}
	return false
}

// IsSensitiveWriteFile reports whether a filename is a shell startup or
// credential config file that must not be overwritten remotely.
func IsSensitiveWriteFile(name string) bool {
	return sensitiveWriteFiles[strings.ToLower(name)]
}

// IsSensitiveWriteDir reports whether a path segment names an OS persistence
// or startup hook directory that must not be written remotely.
func IsSensitiveWriteDir(name string) bool {
	return sensitiveWriteDirs[strings.ToLower(name)]
}

// IsSensitivePeerPath reports whether a relative forward-slash path points to
// a credential directory, private key, or secret dotenv file that should never
// be surfaced in remote workspace watch notifications.
func IsSensitivePeerPath(relPath string) bool {
	clean := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	if clean == "" || clean == "." {
		return false
	}
	parts := strings.Split(clean, "/")
	for _, seg := range parts {
		if IsSensitiveCredentialDir(seg) {
			return true
		}
	}
	base := parts[len(parts)-1]
	return IsSensitiveCredentialFile(base) || IsSensitiveEnvFile(base)
}
