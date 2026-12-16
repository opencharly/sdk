package deploykit

import "encoding/json"

// fedoraSourceKinds returns the source and os nodes a test box starts from: fedora-image carries
// the OCI reference quay.io/fedora/fedora:43 and names the os node fedora (family fedora, version
// 43, package manager dnf, which installs rpm).
func fedoraSourceKinds() map[string]map[string]json.RawMessage {
	return map[string]map[string]json.RawMessage{
		"source": {"fedora-image": json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`)},
		"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
	}
}
