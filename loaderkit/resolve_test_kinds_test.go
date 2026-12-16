package loaderkit

import "encoding/json"

// fedoraSourceKinds is the source and os a test box starts from: fedora-image names the os
// node fedora (dnf → rpm, family fedora, version 43).
func fedoraSourceKinds() map[string]map[string]json.RawMessage {
	return map[string]map[string]json.RawMessage{
		"source": {"fedora-image": json.RawMessage(`{"description":"Fedora base image","oci":"quay.io/fedora/fedora:43","os":"fedora"}`)},
		"os":     {"fedora": json.RawMessage(`{"description":"Fedora Linux 43","family":"fedora","version":"43","package_manager":"dnf","init":{"container":"supervisord","system":"systemd"}}`)},
	}
}
