package kit

// vm_ssh_port.go — a VM's guest sshd is an endpoint like any other (DESIGN D-CAP-8): `ssh` on
// guest port 22. Its host side is the deployment's `ssh` publication, whose port core chooses
// (D-PUB-3).

import "github.com/opencharly/spec/spec"

// VmSshEndpoint is the endpoint a VM's guest sshd provides.
var VmSshEndpoint = spec.Endpoint{Port: 22, Transport: "tcp"}
