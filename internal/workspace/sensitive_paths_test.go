package workspace

import "testing"

func TestSensitivePathHelpers(t *testing.T) {
	for _, dir := range []string{".ssh", ".AWS", ".kube", ".gcloud", ".gnupg", ".azure"} {
		if !IsSensitiveCredentialDir(dir) {
			t.Errorf("expected sensitive credential dir: %s", dir)
		}
	}
	if IsSensitiveCredentialDir("src") {
		t.Error("did not expect src to be sensitive credential dir")
	}

	for _, file := range []string{"id_ed25519", "server.pem", "cert.KEY", ".npmrc", "credentials.json"} {
		if !IsSensitiveCredentialFile(file) {
			t.Errorf("expected sensitive credential file: %s", file)
		}
	}
	if IsSensitiveCredentialFile("README.md") {
		t.Error("did not expect README.md to be sensitive credential file")
	}

	for _, secretEnv := range []string{".env", ".ENV", ".env.local", ".env.production"} {
		if !IsSensitiveEnvFile(secretEnv) {
			t.Errorf("expected sensitive env file: %s", secretEnv)
		}
	}
	for _, templateEnv := range []string{".env.example", ".env.sample", ".env.template", ".env.dist", ".ENV.EXAMPLE"} {
		if IsSensitiveEnvFile(templateEnv) {
			t.Errorf("expected non-secret env template to be allowed: %s", templateEnv)
		}
	}

	for _, wf := range []string{".zshrc", ".bashrc", ".gitconfig", "authorized_keys"} {
		if !IsSensitiveWriteFile(wf) {
			t.Errorf("expected sensitive write file: %s", wf)
		}
	}
	for _, wd := range []string{"LaunchAgents", "systemd", "crontab"} {
		if !IsSensitiveWriteDir(wd) {
			t.Errorf("expected sensitive write dir: %s", wd)
		}
	}
}
