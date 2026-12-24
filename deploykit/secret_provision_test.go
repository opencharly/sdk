package deploykit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProvisionPodmanSecrets_AnUnstorableSecretIsAnError pins D-SEC-1: a secret the engine cannot
// store ends the call with an error that names the secret, and neither the error nor what the call
// prints holds its value.
func TestProvisionPodmanSecrets_AnUnstorableSecretIsAnError(t *testing.T) {
	const value = "made-up-value-4711"
	dir := t.TempDir()
	script := "#!/bin/sh\n[ \"$2\" = create ] && { cat > /dev/null; exit 125; }\nexit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "podman"), []byte(script), 0o755); err != nil { //nolint:gosec // test fixture
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	cred := CredentialAccess{Resolve: func(_, _, _, _ string) (string, string) { return value, "store" }}
	secrets := []CollectedSecret{{Name: "charly-web-api", SecretName: "api", Env: "API_KEY"}}

	for _, engine := range []string{"podman", "docker"} {
		t.Run(engine, func(t *testing.T) {
			var stored []CollectedSecret
			var err error
			printed := capturedStderr(t, func() {
				stored, err = ProvisionPodmanSecrets(engine, "web", "", secrets, false, "", cred)
			})
			if err == nil || !strings.Contains(err.Error(), "charly-web-api") {
				t.Fatalf("err = %v, want one that names charly-web-api", err)
			}
			if len(stored) != 0 {
				t.Errorf("stored = %v, want none", stored)
			}
			if strings.Contains(err.Error()+printed, value) {
				t.Errorf("the value is shown: %v\n%s", err, printed)
			}
		})
	}
}

// TestProvisionPodmanSecrets_NoSecretNeedsNoStore pins that a deployment without a secret works on
// every engine.
func TestProvisionPodmanSecrets_NoSecretNeedsNoStore(t *testing.T) {
	for _, engine := range []string{"podman", "docker"} {
		if stored, err := ProvisionPodmanSecrets(engine, "web", "", nil, false, "", CredentialAccess{}); err != nil || len(stored) != 0 {
			t.Errorf("%s: stored = %v, err = %v, want none and no error", engine, stored, err)
		}
	}
}

// TestEnvVarNameToPodmanSecretSlug relocated from charly/validate_test.go (Cutover B unit
// 6b — EnvVarNameToPodmanSecretSlug itself moved here alongside CollectCandySecretAccepts,
// its sole caller).
func TestEnvVarNameToPodmanSecretSlug(t *testing.T) {
	cases := map[string]string{
		"OPENROUTER_API_KEY":   "openrouter-api-key",
		"IMMICH_API_KEY":       "immich-api-key",
		"WEBUI_ADMIN_PASSWORD": "webui-admin-password",
		"TS_AUTHKEY":           "ts-authkey",
		"X":                    "x",
	}
	for in, want := range cases {
		if got := EnvVarNameToPodmanSecretSlug(in); got != want {
			t.Errorf("EnvVarNameToPodmanSecretSlug(%q) = %q, want %q", in, got, want)
		}
	}
}
