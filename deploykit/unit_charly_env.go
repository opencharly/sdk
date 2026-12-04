package deploykit

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/opencharly/sdk/storekit"
	"github.com/opencharly/spec/spec"
)

// encryptedStoragePathEnv is the variable the runtime resolver reads first for the encrypted
// volume store (spec/hostenv ResolveEncryptedStoragePath).
const encryptedStoragePathEnv = "CHARLY_ENCRYPTED_STORAGE_PATH"

// UnitCharlyEnv is the environment a unit's encrypted-mount ExecStartPre runs `charly config
// mount` with, so the mount resolves the deployment exactly as the deploy that writes the unit
// does. systemd runs the line under the user manager, whose environment is not the deploying
// process's: without these values the mount reads another document and another store.
//
// It carries only what `charly config mount` resolves (D-STORE-1):
//   - CHARLY_CONFIG_HOME — the configuration root (settings, the credential backend);
//   - CHARLY_DEPLOY_CONFIG — the deploy document, when the deploy uses one other than the
//     configuration root's (a check bed's per-bed overlay, carried on ctx's RunEnv);
//   - CHARLY_ENCRYPTED_STORAGE_PATH — the encrypted volume store, as the deploy resolves it
//     (encryptedStoragePath, the runtime's EncryptedStoragePath).
func UnitCharlyEnv(ctx context.Context, encryptedStoragePath string) ([]string, error) {
	root, err := storekit.Dir(storekit.RootConfig)
	if err != nil {
		return nil, fmt.Errorf("resolving the configuration root: %w", err)
	}
	env := []string{"CHARLY_CONFIG_HOME=" + root}
	doc, err := spec.DefaultDeployConfigPath(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolving the deploy document: %w", err)
	}
	if doc != filepath.Join(root, "charly.yml") {
		env = append(env, spec.DeployConfigEnv+"="+doc)
	}
	if encryptedStoragePath != "" {
		env = append(env, encryptedStoragePathEnv+"="+encryptedStoragePath)
	}
	return env, nil
}
