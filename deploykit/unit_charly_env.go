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

// UnitCharlyEnv is the environment a unit runs `charly` with — `config mount` before the start,
// `config fill` after it — so each resolves the deployment exactly as the deploy that writes the
// unit does. systemd runs the line under the user manager, whose environment is not the deploying
// process's: without these values the mount reads another document and another store.
//
// It carries only what those two resolve (D-STORE-1):
//   - CHARLY_CONFIG_HOME — the configuration root (settings, the credential backend);
//   - CHARLY_DEPLOY_CONFIG — the deploy document, when the deploy uses one other than the
//     configuration root's (a check bed's per-bed overlay, carried on ctx's RunEnv);
//   - CHARLY_ENCRYPTED_STORAGE_PATH — the encrypted volume store, as the deploy resolves it
//     (encryptedStoragePath, the runtime's EncryptedStoragePath);
//   - CHARLY_DATA_HOME and CHARLY_RUNTIME_DIR — the roots a `mount:` volume's cipher and plaintext
//     directories live under (D-VOL-3), which the unit's Volume= line already names;
//   - CHARLY_STATE_HOME — the state root, which holds the fill plan and the volume locks;
//   - CHARLY_PROJECT_DIR — the project directory (projectDir, empty when the deploy has none): a
//     deployment's `mount:` map is authored there, so without it the mount sees only the per-host
//     record and mounts no project-declared encrypted volume.
func UnitCharlyEnv(ctx context.Context, encryptedStoragePath, projectDir string) ([]string, error) {
	root, err := storekit.Dir(storekit.RootConfig)
	if err != nil {
		return nil, fmt.Errorf("resolving the configuration root: %w", err)
	}
	dataHome, err := storekit.Dir(storekit.RootData)
	if err != nil {
		return nil, fmt.Errorf("resolving the data root: %w", err)
	}
	runtimeDir, err := storekit.Dir(storekit.RootRuntime)
	if err != nil {
		return nil, fmt.Errorf("resolving the runtime root: %w", err)
	}
	stateHome, err := storekit.Dir(storekit.RootState)
	if err != nil {
		return nil, fmt.Errorf("resolving the state root: %w", err)
	}
	env := []string{"CHARLY_CONFIG_HOME=" + root, "CHARLY_DATA_HOME=" + dataHome, "CHARLY_RUNTIME_DIR=" + runtimeDir, "CHARLY_STATE_HOME=" + stateHome}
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
	if projectDir != "" {
		env = append(env, spec.ProjectDirEnv+"="+projectDir)
	}
	return env, nil
}
