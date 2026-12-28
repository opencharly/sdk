module github.com/opencharly/sdk

go 1.27.5

require (
	cuelabs.dev/go/oci/ociregistry v0.0.0-20261026160121-545c0455168d
	cuelang.org/go v0.18.0
	github.com/alecthomas/kong v1.17.0
	github.com/containerd/containerd/v2 v2.4.1
	github.com/expr-lang/expr v1.17.8
	github.com/fsnotify/fsnotify v1.10.1
	github.com/google/renameio/v2 v2.0.2
	github.com/google/uuid v1.6.0
	github.com/openai/openai-go/v3 v3.61.0
	github.com/opencharly/spec v0.2026362.1129
	github.com/opencontainers/go-digest v1.0.1-0.20261015205711-63db54280247
	github.com/opencontainers/image-spec v1.1.1
	github.com/pelletier/go-toml/v2 v2.4.3
	github.com/robfig/cron/v3 v3.0.1
	github.com/tidwall/gjson v1.19.0
	go.yaml.in/yaml/v4 v4.0.0
	golang.org/x/sys v0.51.0
	golang.org/x/term v0.49.0
	google.golang.org/grpc v1.86.0
)

require (
	github.com/cockroachdb/apd/v3 v3.2.4-0.20261022180432-e9c7a71a8579 // indirect
	github.com/containerd/errdefs v1.0.0 // indirect
	github.com/containerd/log v0.2.0 // indirect
	github.com/emicklei/proto v1.14.3 // indirect
	github.com/goccy/go-yaml v1.19.3-0.20260407131736-edee2f91616c // indirect
	github.com/mitchellh/go-wordwrap v1.0.1 // indirect
	github.com/protocolbuffers/txtpbfmt v0.0.0-20261204212908-c14cacc311d3 // indirect
	github.com/rogpeppe/go-internal v1.16.1-0.20261005065351-38c169d642f5 // indirect
	github.com/sirupsen/logrus v1.10.2 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.38.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261208174415-ec42e8b014cb // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace github.com/opencharly/spec => ../spec-1016
